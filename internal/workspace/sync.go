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

// SyncOptions configures strict fast-forward syncing.
type SyncOptions struct {
	NetLimit      int
	FailOnMissing bool // When true (sync.missing=fail), uncloned checkouts fail strict preflight instead of being skipped.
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
	return SyncReposWithConfig(ctx, repos, SyncOptions{NetLimit: netLimit})
}

type strictSyncPreflight struct {
	targets         map[string]string
	failedPreflight map[string]string
	failedCategory  map[string]string
	skipped         map[string]bool
	missingRepos    []Repository
	err             error
}

func runStrictSyncPreflight(ctx context.Context, repos []Repository, opts SyncOptions) strictSyncPreflight {
	netLimit := opts.NetLimit
	if netLimit <= 0 {
		netLimit = gitx.DefaultNetworkConcurrency()
	}
	res := strictSyncPreflight{
		targets:         map[string]string{},
		failedPreflight: map[string]string{},
		failedCategory:  map[string]string{},
		skipped:         map[string]bool{},
	}
	planErrs := make([]error, len(repos))
	var planIndices []int
	for i, r := range repos {
		if r.IsLazyUncloned() || r.IsDirLink() {
			res.skipped[r.Path] = true
			continue
		}
		if r.Missing && r.Kind != kindLinked && !opts.FailOnMissing {
			res.skipped[r.Path] = true
			res.missingRepos = append(res.missingRepos, r)
			continue
		}
		if why := r.Blocker(); why != "" {
			res.failedPreflight[r.Path] = why
			res.failedCategory[r.Path] = buildBlockedAttention(r, why).Category
			planErrs[i] = fmt.Errorf("%s: %s", r.Path, why)
			continue
		}
		// Without a configured branch, a submodule follows the parent's pin.
		if r.Kind == "submodule" && r.Target == "" {
			res.skipped[r.Path] = true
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
			item, _ := classifyPreflightError(r, fetchErrs[k])
			res.failedPreflight[r.Path] = fetchErrs[k].Error()
			res.failedCategory[r.Path] = item.Category
			planErrs[idx] = fmt.Errorf("%s: %w", r.Path, fetchErrs[k])
			continue
		}
		if fetchedTargets[k] != "" {
			res.targets[r.Path] = fetchedTargets[k]
		} else {
			res.skipped[r.Path] = true
		}
	}
	res.err = joinSortedPreflightErrors(repos, planErrs, res.failedCategory)
	return res
}

// SyncReposWithConfig preflights all selected repositories in parallel using opts, then fast-forwards
// serially children-first to the exact fetched commit SHAs. By default, uncloned missing checkouts
// are skipped and summarized at the bottom unless opts.FailOnMissing is true.
func SyncReposWithConfig(ctx context.Context, repos []Repository, opts SyncOptions) (ExecutionReport, error) {
	report := ExecutionReport{Action: actionSyncName, Results: []RepoResult{}}
	pre := runStrictSyncPreflight(ctx, repos, opts)

	appendMissingAttention := func() {
		for _, mr := range pre.missingRepos {
			report.Attention = append(report.Attention, buildBlockedAttention(mr, "missing checkout; run init"))
		}
		sortAttentionItems(report.Attention)
	}

	if pre.err != nil {
		report.Results = buildStrictPreflightResults(repos, pre.failedPreflight, pre.failedCategory, pre.skipped)
		appendMissingAttention()
		report.Error = pre.err.Error()
		return report, pre.err
	}

	// Build children-first execution queue so remaining targets can be marked not_run on partial failure.
	var queue []Repository
	for _, r := range slices.Backward(repos) {
		if _, ok := pre.targets[r.Path]; ok {
			queue = append(queue, r)
		} else {
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}

	// Children first, so a parent update cannot redirect a later child operation.
	for qi, r := range queue {
		target := pre.targets[r.Path]
		stepErr := applySingleFastForward(ctx, r, target)
		if stepErr != nil {
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusFailed, BeforeHead: r.Head, Error: stepErr.Error(),
			})
			for _, rem := range queue[qi+1:] {
				report.Results = append(report.Results, RepoResult{
					Path: rem.Path, Operation: opFastForward, Status: resultStatusNotRun, BeforeHead: rem.Head,
				})
			}
			appendMissingAttention()
			report.Error = stepErr.Error()
			return report, stepErr
		}
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: opFastForward, Status: resultStatusSucceeded, BeforeHead: r.Head, AfterHead: target,
		})
	}
	appendMissingAttention()
	report.Success = true
	return report, nil
}

func joinSortedPreflightErrors(repos []Repository, planErrs []error, failedCategory map[string]string) error {
	type indexedErr struct {
		path string
		cat  string
		err  error
	}
	var list []indexedErr
	for i, err := range planErrs {
		if err != nil {
			list = append(list, indexedErr{path: repos[i].Path, cat: failedCategory[repos[i].Path], err: err})
		}
	}
	if len(list) == 0 {
		return nil
	}
	slices.SortStableFunc(list, func(a, b indexedErr) int {
		if c := attentionPriority(a.cat) - attentionPriority(b.cat); c != 0 {
			return c
		}
		if a.path < b.path {
			return -1
		}
		if a.path > b.path {
			return 1
		}
		return 0
	})
	problems := make([]error, len(list))
	for i, item := range list {
		problems[i] = item.err
	}
	return errors.Join(problems...)
}

func buildStrictPreflightResults(repos []Repository, failedPreflight, failedCategory map[string]string, skipped map[string]bool) []RepoResult {
	var failed, notRun, skippedList []RepoResult
	for _, r := range repos {
		if why, ok := failedPreflight[r.Path]; ok {
			failed = append(failed, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusFailed, BeforeHead: r.Head, Error: why,
			})
		} else if skipped[r.Path] {
			skippedList = append(skippedList, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
		} else {
			notRun = append(notRun, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusNotRun, BeforeHead: r.Head,
			})
		}
	}
	slices.SortStableFunc(failed, func(a, b RepoResult) int {
		if c := attentionPriority(failedCategory[a.Path]) - attentionPriority(failedCategory[b.Path]); c != 0 {
			return c
		}
		if a.Path < b.Path {
			return -1
		}
		if a.Path > b.Path {
			return 1
		}
		return 0
	})
	out := make([]RepoResult, 0, len(failed)+len(notRun)+len(skippedList))
	out = append(out, failed...)
	out = append(out, notRun...)
	out = append(out, skippedList...)
	return out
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
