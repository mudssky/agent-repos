package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

func (r repository) detachedModule() bool {
	return r.Kind == "submodule" && r.Branch == "(detached)" && r.Target != ""
}

func (r repository) blocker() string {
	switch {
	case r.isLazyUncloned():
		return ""
	case r.Missing && r.Kind == "linked":
		return "linked repository path not found"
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
	case r.detachedModule() || (r.Kind == "submodule" && r.Target == ""):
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
func (r repository) plan() (string, error) {
	return r.planContext(context.Background())
}

func (r repository) planContext(ctx context.Context) (string, error) {
	branch := r.Branch
	if r.detachedModule() {
		branch = r.Target
	}
	upstream := "refs/remotes/origin/" + branch
	ref := "refs/heads/" + branch + ":" + upstream
	if _, err := gitContext(ctx, r.dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", ref); err != nil {
		return "", err
	}
	target, err := gitContext(ctx, r.dir, "rev-parse", "--verify", upstream+"^{commit}")
	if err != nil {
		return "", err
	}
	if r.detachedModule() {
		if _, err := gitContext(ctx, r.dir, "merge-base", "--is-ancestor", r.Head, target); err != nil {
			return "", errors.New("detached HEAD has unpublished or unrelated commits")
		}
		local := "refs/heads/" + branch
		current, err := gitContext(ctx, r.dir, "for-each-ref", "--format=%(refname)", "--count=1", local)
		if err != nil {
			return "", err
		}
		if current == local {
			if _, err := gitContext(ctx, r.dir, "merge-base", "--is-ancestor", local, target); err != nil {
				return "", errors.New("configured branch has unpublished commits")
			}
			tracking, err := gitContext(ctx, r.dir, "for-each-ref", "--format=%(upstream)", "--count=1", local)
			if err != nil || tracking != upstream {
				return "", errors.New("configured branch must track origin/" + branch)
			}
		}
		return target, nil
	}
	base, err := gitContext(ctx, r.dir, "merge-base", r.Head, target)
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

// Preflight all selected repositories before moving any branch. Merge the
// exact object inspected, never a ref updated by a background fetch.
func syncRepos(repos []repository) error {
	_, err := syncReposWithReport(repos)
	return err
}

func syncReposWithReport(repos []repository) (executionReport, error) {
	return syncReposWithOptions(context.Background(), repos, defaultNetworkConcurrency())
}

func syncReposWithOptions(ctx context.Context, repos []repository, netLimit int) (executionReport, error) {
	report := executionReport{Action: "sync", Results: []repoResult{}}
	targets := map[string]string{}
	failedPreflight := map[string]string{}
	skipped := map[string]bool{}
	planErrs := make([]error, len(repos))

	var planIndices []int
	for i, r := range repos {
		if r.isLazyUncloned() {
			skipped[r.Path] = true
			continue
		}
		if why := r.blocker(); why != "" {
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

	fetchedTargets, fetchErrs := runBounded(ctx, len(planIndices), netLimit, func(ctx context.Context, k int) (string, error) {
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
		for i := len(repos) - 1; i >= 0; i-- {
			r := repos[i]
			if why, ok := failedPreflight[r.Path]; ok {
				report.Results = append(report.Results, repoResult{
					Path: r.Path, Operation: "fast-forward", Status: "failed", BeforeHead: r.Head, Error: why,
				})
			} else if skipped[r.Path] {
				report.Results = append(report.Results, repoResult{
					Path: r.Path, Operation: "fast-forward", Status: "skipped", BeforeHead: r.Head, AfterHead: r.Head,
				})
			} else {
				report.Results = append(report.Results, repoResult{
					Path: r.Path, Operation: "fast-forward", Status: "not_run", BeforeHead: r.Head,
				})
			}
		}
		report.Error = err.Error()
		return report, err
	}

	// Build children-first execution queue so remaining targets can be marked not_run on partial failure.
	var queue []repository
	for i := len(repos) - 1; i >= 0; i-- {
		r := repos[i]
		if _, ok := targets[r.Path]; ok {
			queue = append(queue, r)
		} else {
			report.Results = append(report.Results, repoResult{
				Path: r.Path, Operation: "fast-forward", Status: "skipped", BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}

	// Children first, so a parent update cannot redirect a later child operation.
	for qi, r := range queue {
		target := targets[r.Path]
		var stepErr error
		now := repository{dir: r.dir, Path: r.Path, Kind: r.Kind, url: r.url, Target: r.Target}
		if err := now.inspect(); err != nil {
			stepErr = err
		} else if now.Head != r.Head || now.Branch != r.Branch || now.blocker() != "" {
			stepErr = fmt.Errorf("%s changed during sync; inspect status", r.Path)
		} else if r.detachedModule() {
			ref := "refs/remotes/origin/" + r.Target
			tip, err := git(r.dir, "rev-parse", ref)
			if err != nil || tip != target {
				stepErr = fmt.Errorf("%s: origin moved; retry sync", r.Path)
			} else {
				args := []string{"checkout", "--no-recurse-submodules", "--no-overwrite-ignore", "--no-guess"}
				_, err = git(r.dir, "show-ref", "--verify", "--quiet", "refs/heads/"+r.Target)
				switch {
				case noMatch(err):
					args = append(args, "--track", "-b", r.Target, ref)
				case err != nil:
					stepErr = err
				default:
					args = append(args, r.Target, "--")
				}
				if stepErr == nil {
					if _, err := git(r.dir, args...); err != nil {
						stepErr = err
					} else if branch, err := git(r.dir, "branch", "--show-current"); err != nil || branch != r.Target {
						stepErr = fmt.Errorf("%s: expected branch %s after checkout", r.Path, r.Target)
					}
				}
			}
		}
		if stepErr == nil {
			if _, err := git(r.dir, "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", target); err != nil {
				stepErr = err
			}
		}
		if stepErr != nil {
			report.Results = append(report.Results, repoResult{
				Path: r.Path, Operation: "fast-forward", Status: "failed", BeforeHead: r.Head, Error: stepErr.Error(),
			})
			for _, rem := range queue[qi+1:] {
				report.Results = append(report.Results, repoResult{
					Path: rem.Path, Operation: "fast-forward", Status: "not_run", BeforeHead: rem.Head,
				})
			}
			report.Error = stepErr.Error()
			return report, stepErr
		}
		report.Results = append(report.Results, repoResult{
			Path: r.Path, Operation: "fast-forward", Status: "succeeded", BeforeHead: r.Head, AfterHead: target,
		})
	}
	report.Success = true
	return report, nil
}

// Restore direct gitlinks first, then inspect the newly checked-out child's
// own configuration. Never traverse a skipped module or a manifest-only clone.
func restorePins(dir string, depth int) error {
	if depth > 16 {
		return errors.New("submodule recursion limit reached")
	}
	if err := checkout(dir); err != nil {
		return err
	}
	children, err := (manifest{}).children(dir)
	if err != nil {
		return err
	}
	for _, c := range children {
		if c.skip {
			continue
		}
		pin, err := indexPin(dir, c)
		if err != nil {
			return err
		}
		childDir := filepath.Join(dir, c.path)
		if !exists(filepath.Join(childDir, ".git")) {
			if err := initialize(dir, c); err != nil {
				return err
			}
		} else {
			r := repository{dir: childDir, Path: c.path}
			if err := r.inspect(); err != nil {
				return err
			}
			if r.Head != pin {
				if r.Changes > 0 || r.Conflicts > 0 || r.Staged || r.Operation != "" {
					return fmt.Errorf("%s: refusing to replace local changes", childDir)
				}
				if r.Branch == "(detached)" {
					refs, err := git(childDir, "for-each-ref", "--contains", r.Head, "--count=1", "refs/heads", "refs/remotes", "refs/tags")
					if err != nil || refs == "" {
						return fmt.Errorf("%s: preserve detached HEAD on a branch before restoring", childDir)
					}
				}
				if _, err := git(dir, "submodule", "update", "--checkout", "--", c.path); err != nil {
					return err
				}
			}
		}
		if err := restorePins(childDir, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func canRefresh(r repository) bool {
	return !r.Missing && r.Conflicts == 0 && r.Operation == "" && r.Upstream == "origin/"+r.Branch
}

// Fetch independent tracking refs without moving worktrees or blocking on a password prompt.
func refresh(repos []repository) error {
	return refreshWithConcurrency(context.Background(), repos, defaultNetworkConcurrency())
}

func refreshContext(parent context.Context, repos []repository) error {
	return refreshWithConcurrency(parent, repos, defaultNetworkConcurrency())
}

func refreshWithConcurrency(parent context.Context, repos []repository, netLimit int) error {
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	var indices []int
	for i, r := range repos {
		if canRefresh(r) {
			indices = append(indices, i)
		}
	}
	_, errs := runBounded(ctx, len(indices), netLimit, func(ctx context.Context, k int) (struct{}, error) {
		r := repos[indices[k]]
		ref := "refs/heads/" + r.Branch + ":refs/remotes/origin/" + r.Branch
		if _, err := gitContext(ctx, r.dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", ref); err != nil {
			return struct{}{}, fmt.Errorf("%s: %w", r.Path, err)
		}
		return struct{}{}, nil
	})
	return errors.Join(errs...)
}

func syncBehind(repos []repository) error {
	_, err := syncBehindWithReport(repos)
	return err
}

func syncBehindWithReport(repos []repository) (executionReport, error) {
	return syncBehindWithOptions(context.Background(), repos, defaultNetworkConcurrency())
}

func syncBehindWithOptions(ctx context.Context, repos []repository, netLimit int) (executionReport, error) {
	var behind []repository
	var skipped []repoResult
	for _, r := range repos {
		if r.Behind > 0 && (r.Kind != "submodule" || r.Target != "") {
			behind = append(behind, r)
		} else {
			skipped = append(skipped, repoResult{
				Path: r.Path, Operation: "fast-forward", Status: "skipped", BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	report, err := syncReposWithOptions(ctx, behind, netLimit)
	report.Action = "sync --behind"
	report.Results = append(report.Results, skipped...)
	return report, err
}
