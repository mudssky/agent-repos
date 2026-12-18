package workspace

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/manifest"
)

// DetachedModule reports whether r is a branch-tracking submodule currently in detached HEAD state.
func (r Repository) DetachedModule() bool {
	return r.Kind == "submodule" && r.Branch == "(detached)" && r.Target != ""
}

// Blocker returns a canonical English reason why r cannot be fast-forward synced, or empty if ready.
func (r Repository) Blocker() string {
	switch {
	case r.IsScanDeferred():
		return "scan deferred (scan: explicit)"
	case r.HasInspectProblem():
		if r.InspectError != "" {
			return r.InspectError
		}
		return "scan " + r.InspectStatus
	case r.HasLinkProblem():
		if r.LinkError != "" {
			return r.LinkError
		}
		return "linked repository is " + r.LinkStatus + "; run 'agent-repos links apply'"
	case r.IsLazyUncloned():
		return ""
	case r.Missing && r.IsDirLink():
		return "linked directory path not found"
	case r.Missing && r.Kind == "linked":
		return "linked repository path not found"
	case r.IsDirLink():
		return ""
	case r.Missing:
		return "missing checkout; run init"
	case r.Conflicts > 0:
		return "unresolved conflicts"
	case r.Operation != "":
		return "finish " + r.Operation + " first"
	case r.Staged || r.Changes > 0:
		return "local changes"
	case r.Target == ".":
		return "cannot inherit a detached parent branch"
	case r.DetachedModule() || (r.Kind == "submodule" && r.Target == ""):
		return ""
	case r.Branch == "" || r.Branch == "(detached)":
		return "detached HEAD; switch to a tracking branch"
	case r.Target != "" && r.Target != r.Branch:
		return "expected branch " + r.Target
	case r.Upstream != "origin/"+r.Branch:
		return "expected origin tracking branch"
	case r.Ahead > 0 && r.Behind > 0:
		return "diverged history"
	}
	return ""
}

// Inspect both the detached checkout and the intended branch. An unpublished
// commit on either one must not be lost when resuming branch-based development.
func (r Repository) planContext(ctx context.Context) (string, error) {
	branch := r.Branch
	if r.DetachedModule() {
		branch = r.Target
	}
	upstream := "refs/remotes/origin/" + branch
	ref := "refs/heads/" + branch + ":" + upstream
	if _, err := gitx.GitContext(ctx, r.Dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", ref); err != nil {
		return "", err
	}
	target, err := gitx.GitContext(ctx, r.Dir, "rev-parse", "--verify", upstream+"^{commit}")
	if err != nil {
		return "", err
	}
	if r.DetachedModule() {
		if _, err := gitx.GitContext(ctx, r.Dir, "merge-base", "--is-ancestor", r.Head, target); err != nil {
			return "", errors.New("detached HEAD has unpublished or unrelated commits")
		}
		local := "refs/heads/" + branch
		current, err := gitx.GitContext(ctx, r.Dir, "for-each-ref", "--format=%(refname)", "--count=1", local)
		if err != nil {
			return "", err
		}
		if current == local {
			if _, err := gitx.GitContext(ctx, r.Dir, "merge-base", "--is-ancestor", local, target); err != nil {
				return "", errors.New("configured branch has unpublished commits")
			}
			tracking, err := gitx.GitContext(ctx, r.Dir, "for-each-ref", "--format=%(upstream)", "--count=1", local)
			if err != nil || tracking != upstream {
				return "", errors.New("configured branch must track origin/" + branch)
			}
		}
		return target, nil
	}
	base, err := gitx.GitContext(ctx, r.Dir, "merge-base", r.Head, target)
	switch {
	case err != nil:
		return "", errors.New("unrelated history")
	case base == target:
		return "", nil // Already current or ahead.
	case base != r.Head:
		return "", errors.New("diverged history")
	}
	return target, nil
}

// SyncRepos preflights and fast-forwards all selected repositories, children first.
func SyncRepos(repos []Repository) error {
	_, err := SyncReposWithReport(repos)
	return err
}

// SyncReposWithReport performs SyncRepos using default network concurrency and returns an ExecutionReport.
func SyncReposWithReport(repos []Repository) (ExecutionReport, error) {
	return SyncReposWithOptions(context.Background(), repos, gitx.DefaultNetworkConcurrency())
}

// SyncReposWithOptions preflights all selected repositories in parallel, then fast-forwards
// serially children-first to the exact fetched commit SHAs.
func SyncReposWithOptions(ctx context.Context, repos []Repository, netLimit int) (ExecutionReport, error) {
	report := ExecutionReport{Action: "sync", Results: []RepoResult{}}
	targets := map[string]string{}
	failedPreflight := map[string]string{}
	skipped := map[string]bool{}
	planErrs := make([]error, len(repos))

	var planIndices []int
	for i, r := range repos {
		if r.IsLazyUncloned() || r.IsDirLink() {
			skipped[r.Path] = true
			continue
		}
		if why := r.Blocker(); why != "" {
			failedPreflight[r.Path] = why
			planErrs[i] = fmt.Errorf("%s: %s", r.Path, why)
			continue
		}
		// Without a configured branch, a submodule follows the parent's pin.
		if r.Kind == "submodule" && r.Target == "" {
			skipped[r.Path] = true
			continue
		}
		planIndices = append(planIndices, i)
	}

	fetchedTargets, fetchErrs := gitx.RunBounded(ctx, len(planIndices), netLimit, func(ctx context.Context, k int) (string, error) {
		return repos[planIndices[k]].planContext(ctx)
	})
	for k, idx := range planIndices {
		r := repos[idx]
		if fetchErrs[k] != nil {
			failedPreflight[r.Path] = fetchErrs[k].Error()
			planErrs[idx] = fmt.Errorf("%s: %w", r.Path, fetchErrs[k])
			continue
		}
		if fetchedTargets[k] != "" {
			targets[r.Path] = fetchedTargets[k]
		} else {
			skipped[r.Path] = true
		}
	}

	var problems []error
	for _, err := range planErrs {
		if err != nil {
			problems = append(problems, err)
		}
	}
	if err := errors.Join(problems...); err != nil {
		for _, r := range slices.Backward(repos) {
			if why, ok := failedPreflight[r.Path]; ok {
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: "fast-forward", Status: "failed", BeforeHead: r.Head, Error: why,
				})
			} else if skipped[r.Path] {
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: "fast-forward", Status: "skipped", BeforeHead: r.Head, AfterHead: r.Head,
				})
			} else {
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: "fast-forward", Status: "not_run", BeforeHead: r.Head,
				})
			}
		}
		report.Error = err.Error()
		return report, err
	}

	// Build children-first execution queue so remaining targets can be marked not_run on partial failure.
	var queue []Repository
	for _, r := range slices.Backward(repos) {
		if _, ok := targets[r.Path]; ok {
			queue = append(queue, r)
		} else {
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: "fast-forward", Status: "skipped", BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}

	// Children first, so a parent update cannot redirect a later child operation.
	for qi, r := range queue {
		target := targets[r.Path]
		var stepErr error
		now := Repository{Dir: r.Dir, Path: r.Path, Kind: r.Kind, URL: r.URL, Target: r.Target}
		if err := now.Inspect(); err != nil {
			stepErr = err
		} else if now.Head != r.Head || now.Branch != r.Branch || now.Blocker() != "" {
			stepErr = fmt.Errorf("%s changed during sync; inspect status", r.Path)
		} else if r.DetachedModule() {
			ref := "refs/remotes/origin/" + r.Target
			tip, err := gitx.Git(r.Dir, "rev-parse", ref)
			if err != nil || tip != target {
				stepErr = fmt.Errorf("%s: origin moved; retry sync", r.Path)
			} else {
				args := []string{"checkout", "--no-recurse-submodules", "--no-overwrite-ignore", "--no-guess"}
				_, err = gitx.Git(r.Dir, "show-ref", "--verify", "--quiet", "refs/heads/"+r.Target)
				switch {
				case gitx.NoMatch(err):
					args = append(args, "--track", "-b", r.Target, ref)
				case err != nil:
					stepErr = err
				default:
					args = append(args, r.Target, "--")
				}
				if stepErr == nil {
					if _, err := gitx.Git(r.Dir, args...); err != nil {
						stepErr = err
					} else if branch, err := gitx.Git(r.Dir, "branch", "--show-current"); err != nil || branch != r.Target {
						stepErr = fmt.Errorf("%s: expected branch %s after checkout", r.Path, r.Target)
					}
				}
			}
		}
		if stepErr == nil {
			if _, err := gitx.Git(r.Dir, "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", target); err != nil {
				stepErr = err
			}
		}
		if stepErr != nil {
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: "fast-forward", Status: "failed", BeforeHead: r.Head, Error: stepErr.Error(),
			})
			for _, rem := range queue[qi+1:] {
				report.Results = append(report.Results, RepoResult{
					Path: rem.Path, Operation: "fast-forward", Status: "not_run", BeforeHead: rem.Head,
				})
			}
			report.Error = stepErr.Error()
			return report, stepErr
		}
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: "fast-forward", Status: "succeeded", BeforeHead: r.Head, AfterHead: target,
		})
	}
	report.Success = true
	return report, nil
}

// RestorePins recursively restores direct submodule gitlinks from parent index without pulling branches.
func RestorePins(dir string, depth int) error {
	if depth > 16 {
		return errors.New("submodule recursion limit reached")
	}
	if err := gitx.Checkout(dir); err != nil {
		return err
	}
	children, err := (manifest.Manifest{}).Children(dir)
	if err != nil {
		return err
	}
	for _, c := range children {
		if c.Skip {
			continue
		}
		pin, err := indexPinContext(context.Background(), dir, c)
		if err != nil {
			return err
		}
		childDir := filepath.Join(dir, c.Path)
		if !gitx.Exists(filepath.Join(childDir, ".git")) {
			if err := Initialize(dir, c); err != nil {
				return err
			}
		} else {
			r := Repository{Dir: childDir, Path: c.Path}
			if err := r.Inspect(); err != nil {
				return err
			}
			if r.Head != pin {
				if r.Changes > 0 || r.Conflicts > 0 || r.Staged || r.Operation != "" {
					return fmt.Errorf("%s: refusing to replace local changes", childDir)
				}
				if r.Branch == "(detached)" {
					refs, err := gitx.Git(childDir, "for-each-ref", "--contains", r.Head, "--count=1", "refs/heads", "refs/remotes", "refs/tags")
					if err != nil || refs == "" {
						return fmt.Errorf("%s: preserve detached HEAD on a branch before restoring", childDir)
					}
				}
				if _, err := gitx.Git(dir, "submodule", "update", "--checkout", "--", c.Path); err != nil {
					return err
				}
			}
		}
		if err := RestorePins(childDir, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// CanRefresh reports whether r can safely fetch its same-name origin tracking branch.
func CanRefresh(r Repository) bool {
	return !r.Missing && !r.IsDirLink() && r.Conflicts == 0 && r.Operation == "" && r.Upstream == "origin/"+r.Branch
}

// Refresh fetches remote-tracking refs for repos without moving worktrees.
func Refresh(repos []Repository) error {
	return RefreshWithConcurrency(context.Background(), repos, gitx.DefaultNetworkConcurrency())
}

// RefreshContext fetches remote-tracking refs honoring parent cancellation.
func RefreshContext(parent context.Context, repos []Repository) error {
	return RefreshWithConcurrency(parent, repos, gitx.DefaultNetworkConcurrency())
}

// RefreshWithConcurrency fetches remote-tracking refs in parallel using at most netLimit workers.
func RefreshWithConcurrency(parent context.Context, repos []Repository, netLimit int) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	var indices []int
	for i, r := range repos {
		if CanRefresh(r) {
			indices = append(indices, i)
		}
	}
	_, errs := gitx.RunBounded(ctx, len(indices), netLimit, func(ctx context.Context, k int) (struct{}, error) {
		r := repos[indices[k]]
		ref := "refs/heads/" + r.Branch + ":refs/remotes/origin/" + r.Branch
		if _, err := gitx.GitContext(ctx, r.Dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", ref); err != nil {
			return struct{}{}, fmt.Errorf("%s: %w", r.Path, err)
		}
		return struct{}{}, nil
	})
	return errors.Join(errs...)
}

// SyncBehind fast-forwards only clean tracking branches that are already behind locally.
func SyncBehind(repos []Repository) error {
	_, err := SyncBehindWithReport(repos)
	return err
}

// SyncBehindWithReport runs SyncBehind and returns an ExecutionReport.
func SyncBehindWithReport(repos []Repository) (ExecutionReport, error) {
	return SyncBehindWithOptions(context.Background(), repos, gitx.DefaultNetworkConcurrency())
}

// SyncBehindWithOptions runs SyncBehind with ctx and explicit network concurrency.
func SyncBehindWithOptions(ctx context.Context, repos []Repository, netLimit int) (ExecutionReport, error) {
	var behind []Repository
	var skipped []RepoResult
	for _, r := range repos {
		if r.Behind > 0 && (r.Kind != "submodule" || r.Target != "") {
			behind = append(behind, r)
		} else {
			skipped = append(skipped, RepoResult{
				Path: r.Path, Operation: "fast-forward", Status: "skipped", BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	report, err := SyncReposWithOptions(ctx, behind, netLimit)
	report.Action = "sync --behind"
	report.Results = append(report.Results, skipped...)
	return report, err
}
