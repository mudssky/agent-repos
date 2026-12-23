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
	return r.Kind == kindSubmodule && r.Branch == branchDetached && r.Target != ""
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
		return reasonLocalChanges
	case r.Target == ".":
		return "cannot inherit a detached parent branch"
	case r.DetachedModule() || (r.Kind == kindSubmodule && r.Target == ""):
		return ""
	case r.Branch == "" || r.Branch == "(detached)":
		return "detached HEAD; switch to a tracking branch"
	case r.Target != "" && r.Target != r.Branch:
		return "expected branch " + r.Target
	case r.Upstream != "origin/"+r.Branch:
		return "expected origin tracking branch"
	case r.Ahead > 0 && r.Behind > 0:
		return reasonDivergedHistory
	}
	return ""
}

type syncPlanResult struct {
	ffTarget     string
	pushEligible bool
}

// canDirtyRepoPush reports whether a repository with uncommitted worktree edits can still
// safely fetch-check and push its already-committed ahead history during bidirectional sync.
func canDirtyRepoPush(r Repository) bool {
	return !r.Missing && !r.IsDirLink() && r.Conflicts == 0 && r.Operation == "" &&
		(r.Staged || r.Changes > 0) && r.Ahead > 0 && r.CanPush()
}

func withNetworkTimeout(parent context.Context) (context.Context, context.CancelFunc) {
	if _, hasDeadline := parent.Deadline(); hasDeadline {
		return parent, func() {}
	}
	return context.WithTimeout(parent, DefaultNetworkOpTimeout)
}

func (r Repository) planSyncContext(ctx context.Context, allowDirtyFF bool) (syncPlanResult, error) {
	netCtx, cancel := withNetworkTimeout(ctx)
	defer cancel()
	branch := r.Branch
	if r.DetachedModule() {
		branch = r.Target
	}
	upstream := "refs/remotes/origin/" + branch
	ref := "refs/heads/" + branch + ":" + upstream
	if _, err := gitx.GitContext(netCtx, r.Dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", ref); err != nil {
		return syncPlanResult{}, err
	}
	target, err := gitx.GitContext(netCtx, r.Dir, "rev-parse", "--verify", upstream+"^{commit}")
	if err != nil {
		return syncPlanResult{}, err
	}
	if r.DetachedModule() {
		return r.planDetachedModuleContext(ctx, branch, upstream, target)
	}
	base, err := gitx.GitContext(ctx, r.Dir, "merge-base", r.Head, target)
	switch {
	case err != nil:
		return syncPlanResult{}, errors.New("unrelated history")
	case base == target:
		if r.Head != target {
			return syncPlanResult{pushEligible: true}, nil
		}
		return syncPlanResult{}, nil // Already current.
	case base != r.Head:
		ahead, behind := aheadBehindCount(ctx, r.Dir, r.Head, target)
		return syncPlanResult{}, &divergedHistoryError{Ahead: ahead, Behind: behind}
	case r.hasLocalChanges():
		if !allowDirtyFF {
			return syncPlanResult{}, errors.New(reasonLocalChanges)
		}
		overlaps, err := checkDirtyFastForwardOverlap(ctx, r, target)
		if err != nil {
			return syncPlanResult{}, err
		}
		if len(overlaps) > 0 {
			_, behind := aheadBehindCount(ctx, r.Dir, r.Head, target)
			return syncPlanResult{}, &localChangesOverlapError{Files: overlaps, Behind: behind}
		}
		return syncPlanResult{ffTarget: target}, nil
	default:
		return syncPlanResult{ffTarget: target}, nil
	}
}

func (r Repository) planDetachedModuleContext(ctx context.Context, branch, upstream, target string) (syncPlanResult, error) {
	if _, err := gitx.GitContext(ctx, r.Dir, "merge-base", "--is-ancestor", r.Head, target); err != nil {
		return syncPlanResult{}, errors.New("detached HEAD has unpublished or unrelated commits")
	}
	local := "refs/heads/" + branch
	current, err := gitx.GitContext(ctx, r.Dir, "for-each-ref", "--format=%(refname)", "--count=1", local)
	if err != nil {
		return syncPlanResult{}, err
	}
	if current == local {
		if _, err := gitx.GitContext(ctx, r.Dir, "merge-base", "--is-ancestor", local, target); err != nil {
			return syncPlanResult{}, errors.New("configured branch has unpublished commits")
		}
		tracking, err := gitx.GitContext(ctx, r.Dir, "for-each-ref", "--format=%(upstream)", "--count=1", local)
		if err != nil || tracking != upstream {
			return syncPlanResult{}, errors.New("configured branch must track origin/" + branch)
		}
	}
	return syncPlanResult{ffTarget: target}, nil
}

// SyncOptions configures strict pull or bidirectional sync behavior.
type SyncOptions struct {
	Action        string // "sync" (default) or "pull"
	NetLimit      int
	FailOnMissing bool          // When true (sync.missing=fail), uncloned checkouts fail strict preflight instead of being skipped.
	Push          bool          // When true, push ahead commits children-first after fast-forwarding behind repos.
	AllowDirtyFF  bool          // When true, allow fast-forwarding dirty worktrees when incoming files do not overlap local edits.
	Observer      BatchObserver // Optional real-time progress observer for fetch/fast-forward/push stages.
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
	pushTargets     map[string]bool
	failedPreflight map[string]string
	failedCategory  map[string]string
	skipped         map[string]bool
	missingRepos    []Repository
	err             error
}

type preflightCandidate struct {
	index        int
	allowDirtyFF bool
}

func runStrictSyncPreflight(ctx context.Context, repos []Repository, opts SyncOptions) strictSyncPreflight {
	netLimit := opts.NetLimit
	if netLimit <= 0 {
		netLimit = gitx.DefaultNetworkConcurrency()
	}
	res := strictSyncPreflight{
		targets:         map[string]string{},
		pushTargets:     map[string]bool{},
		failedPreflight: map[string]string{},
		failedCategory:  map[string]string{},
		skipped:         map[string]bool{},
	}
	planErrs := make([]error, len(repos))
	var planCands []preflightCandidate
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
		if !opts.AllowDirtyFF && opts.Push && canDirtyRepoPush(r) {
			planCands = append(planCands, preflightCandidate{index: i, allowDirtyFF: false})
			continue
		}
		why := r.Blocker()
		if opts.AllowDirtyFF {
			why = r.syncHardBlocker()
		}
		if why != "" {
			res.failedPreflight[r.Path] = why
			res.failedCategory[r.Path] = buildBlockedAttention(r, why).Category
			planErrs[i] = fmt.Errorf("%s: %s", r.Path, why)
			continue
		}
		// Without a configured branch, a submodule follows the parent's pin.
		if r.Kind == kindSubmodule && r.Target == "" {
			res.skipped[r.Path] = true
			continue
		}
		planCands = append(planCands, preflightCandidate{index: i, allowDirtyFF: opts.AllowDirtyFF})
	}
	if len(planCands) > 0 {
		EmitBatchEvent(opts.Observer, BatchEvent{Kind: BatchEventPhase, Phase: PhaseFetch, Total: len(planCands)})
	}
	fetched, fetchErrs := gitx.RunBounded(ctx, len(planCands), netLimit, func(ctx context.Context, k int) (syncPlanResult, error) {
		c := planCands[k]
		r := repos[c.index]
		started := time.Now()
		EmitBatchEvent(opts.Observer, BatchEvent{Kind: BatchEventItemStart, Phase: PhaseFetch, Total: len(planCands), RepoPath: r.Path, Operation: PhaseFetch})
		planRes, err := r.planSyncContext(ctx, c.allowDirtyFF)
		ev := BatchEvent{
			Kind:      BatchEventItemDone,
			Phase:     PhaseFetch,
			Total:     len(planCands),
			RepoPath:  r.Path,
			Operation: opFastForward,
			Status:    resultStatusSkipped,
			Duration:  time.Since(started),
		}
		if err != nil {
			ev.Status = resultStatusFailed
			ev.Detail = err.Error()
			ev.Highlight = true
		}
		EmitBatchEvent(opts.Observer, ev)
		return planRes, err
	})
	for k, c := range planCands {
		r := repos[c.index]
		if fetchErrs[k] != nil {
			item, _ := classifyPreflightError(r, fetchErrs[k])
			res.failedPreflight[r.Path] = fetchErrs[k].Error()
			res.failedCategory[r.Path] = item.Category
			planErrs[c.index] = fmt.Errorf("%s: %w", r.Path, fetchErrs[k])
			continue
		}
		switch {
		case fetched[k].ffTarget != "":
			res.targets[r.Path] = fetched[k].ffTarget
		case opts.Push && fetched[k].pushEligible && r.canPushBranch():
			res.pushTargets[r.Path] = true
		default:
			res.skipped[r.Path] = true
		}
	}
	res.err = joinSortedPreflightErrors(repos, planErrs, res.failedCategory)
	return res
}

// SyncReposWithConfig preflights all selected repositories in parallel using opts, then fast-forwards
// serially children-first to the exact fetched commit SHAs and optionally pushes ahead commits
// children-first when opts.Push is true.
func SyncReposWithConfig(ctx context.Context, repos []Repository, opts SyncOptions) (ExecutionReport, error) {
	action := opts.Action
	if action == "" {
		action = actionSyncName
	}
	report := ExecutionReport{Action: action, Results: []RepoResult{}}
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

	ffQueue, pushQueue := buildStrictSyncQueues(repos, pre, &report)
	if err := runStrictFastForwardQueue(ctx, ffQueue, pushQueue, pre.targets, opts.AllowDirtyFF, opts.Observer, &report); err != nil {
		appendMissingAttention()
		report.Error = err.Error()
		return report, err
	}
	if err := runStrictPushQueue(ctx, pushQueue, opts.Observer, &report); err != nil {
		appendMissingAttention()
		report.Error = err.Error()
		return report, err
	}
	appendMissingAttention()
	report.Success = true
	return report, nil
}

func buildStrictSyncQueues(repos []Repository, pre strictSyncPreflight, report *ExecutionReport) (ffQueue, pushQueue []Repository) {
	for _, r := range slices.Backward(repos) {
		if _, ok := pre.targets[r.Path]; ok {
			ffQueue = append(ffQueue, r)
		} else if pre.pushTargets[r.Path] {
			pushQueue = append(pushQueue, r)
		} else {
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	return ffQueue, pushQueue
}

func runStrictFastForwardQueue(ctx context.Context, ffQueue, pushQueue []Repository, targets map[string]string, allowDirtyFF bool, obs BatchObserver, report *ExecutionReport) error {
	if len(ffQueue) > 0 {
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventPhase, Phase: PhaseFastForward, Total: len(ffQueue)})
	}
	// Children first, so a parent update cannot redirect a later child operation.
	for qi, r := range ffQueue {
		target := targets[r.Path]
		started := time.Now()
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventItemStart, Phase: PhaseFastForward, Total: len(ffQueue), RepoPath: r.Path, Operation: opFastForward})
		if stepErr := applySingleFastForward(ctx, r, target, allowDirtyFF); stepErr != nil {
			EmitBatchEvent(obs, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhaseFastForward, Total: len(ffQueue),
				RepoPath: r.Path, Operation: opFastForward, Status: resultStatusFailed, Detail: stepErr.Error(),
				Duration: time.Since(started), Highlight: true,
			})
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusFailed, BeforeHead: r.Head, Error: stepErr.Error(),
			})
			for _, rem := range ffQueue[qi+1:] {
				report.Results = append(report.Results, RepoResult{
					Path: rem.Path, Operation: opFastForward, Status: resultStatusNotRun, BeforeHead: rem.Head,
				})
			}
			for _, rem := range pushQueue {
				report.Results = append(report.Results, RepoResult{
					Path: rem.Path, Operation: opPush, Status: resultStatusNotRun, BeforeHead: rem.Head,
				})
			}
			return stepErr
		}
		EmitBatchEvent(obs, BatchEvent{
			Kind: BatchEventItemDone, Phase: PhaseFastForward, Total: len(ffQueue),
			RepoPath: r.Path, Operation: opFastForward, Status: resultStatusSucceeded,
			Detail: ShortSHA(r.Head) + "->" + ShortSHA(target), Duration: time.Since(started), Highlight: true,
		})
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: opFastForward, Status: resultStatusSucceeded, BeforeHead: r.Head, AfterHead: target,
		})
	}
	return nil
}

func runStrictPushQueue(ctx context.Context, pushQueue []Repository, obs BatchObserver, report *ExecutionReport) error {
	if len(pushQueue) > 0 {
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventPhase, Phase: PhasePush, Total: len(pushQueue)})
	}
	for qi, r := range pushQueue {
		started := time.Now()
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventItemStart, Phase: PhasePush, Total: len(pushQueue), RepoPath: r.Path, Operation: opPush})
		if stepErr := applySinglePush(ctx, r); stepErr != nil {
			EmitBatchEvent(obs, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhasePush, Total: len(pushQueue),
				RepoPath: r.Path, Operation: opPush, Status: resultStatusFailed, Detail: stepErr.Error(),
				Duration: time.Since(started), Highlight: true,
			})
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opPush, Status: resultStatusFailed, BeforeHead: r.Head, Error: stepErr.Error(),
			})
			for _, rem := range pushQueue[qi+1:] {
				report.Results = append(report.Results, RepoResult{
					Path: rem.Path, Operation: opPush, Status: resultStatusNotRun, BeforeHead: rem.Head,
				})
			}
			return stepErr
		}
		EmitBatchEvent(obs, BatchEvent{
			Kind: BatchEventItemDone, Phase: PhasePush, Total: len(pushQueue),
			RepoPath: r.Path, Operation: opPush, Status: resultStatusSucceeded, Duration: time.Since(started), Highlight: true,
		})
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: opPush, Status: resultStatusSucceeded, BeforeHead: r.Head, AfterHead: r.Head,
		})
	}
	return nil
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

func restoreSubmodulePin(dir string, c manifest.Child, childDir, pin string) error {
	if !gitx.Exists(filepath.Join(childDir, ".git")) {
		return Initialize(dir, c)
	}
	r := Repository{Dir: childDir, Path: c.Path}
	if err := r.Inspect(); err != nil {
		return err
	}
	if r.Head == pin {
		return nil
	}
	if r.Changes > 0 || r.Conflicts > 0 || r.Staged || r.Operation != "" {
		return fmt.Errorf("%s: refusing to replace local changes", childDir)
	}
	if r.Branch == branchDetached {
		refs, err := gitx.Git(childDir, "for-each-ref", "--contains", r.Head, "--count=1", "refs/heads", "refs/remotes", "refs/tags")
		if err != nil || refs == "" {
			return fmt.Errorf("%s: preserve detached HEAD on a branch before restoring", childDir)
		}
	}
	_, err := gitx.Git(dir, "submodule", "update", "--checkout", "--", c.Path)
	return err
}

// RestorePins recursively restores submodule gitlinks from parent index without pulling branches,
// descending through both submodules and already-checked-out manifest clone parents.
func RestorePins(dir string, depth int) error {
	if depth > 16 {
		return errors.New("submodule recursion limit reached")
	}
	if err := gitx.Checkout(dir); err != nil {
		return err
	}
	m, err := manifest.Load(dir)
	if err != nil {
		return err
	}
	children, err := m.Children(dir)
	if err != nil {
		return err
	}
	for _, c := range children {
		if c.Skip || c.Discovered {
			continue
		}
		childDir := filepath.Join(dir, c.Path)
		if c.Module == "" {
			if !gitx.Exists(filepath.Join(childDir, ".git")) {
				continue
			}
			if err := RestorePins(childDir, depth+1); err != nil {
				return err
			}
			continue
		}
		pin, err := indexPinContext(context.Background(), dir, c)
		if err != nil {
			return err
		}
		if err := restoreSubmodulePin(dir, c, childDir, pin); err != nil {
			return err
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
	return RefreshWithObserver(parent, repos, netLimit, nil)
}

// RefreshWithObserver fetches remote-tracking refs in parallel while emitting real-time batch progress events.
func RefreshWithObserver(parent context.Context, repos []Repository, netLimit int, obs BatchObserver) error {
	ctx, cancel := context.WithTimeout(parent, DefaultNetworkOpTimeout)
	defer cancel()
	var indices []int
	for i, r := range repos {
		if CanRefresh(r) {
			indices = append(indices, i)
		}
	}
	if len(indices) > 0 {
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventPhase, Phase: PhaseRefresh, Total: len(indices)})
	}
	_, errs := gitx.RunBounded(ctx, len(indices), netLimit, func(ctx context.Context, k int) (struct{}, error) {
		r := repos[indices[k]]
		started := time.Now()
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventItemStart, Phase: PhaseRefresh, Total: len(indices), RepoPath: r.Path, Operation: PhaseRefresh})
		ref := "refs/heads/" + r.Branch + ":refs/remotes/origin/" + r.Branch
		if _, err := gitx.GitContext(ctx, r.Dir, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "origin", ref); err != nil {
			EmitBatchEvent(obs, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhaseRefresh, Total: len(indices),
				RepoPath: r.Path, Operation: PhaseRefresh, Status: resultStatusFailed, Detail: err.Error(),
				Duration: time.Since(started), Highlight: true,
			})
			return struct{}{}, fmt.Errorf("%s: %w", r.Path, err)
		}
		EmitBatchEvent(obs, BatchEvent{
			Kind: BatchEventItemDone, Phase: PhaseRefresh, Total: len(indices),
			RepoPath: r.Path, Operation: PhaseRefresh, Status: resultStatusSucceeded, Duration: time.Since(started),
		})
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
	return SyncBehindWithObserver(ctx, repos, netLimit, nil)
}

// SyncBehindWithObserver runs SyncBehind with ctx, explicit concurrency, and optional progress observer.
func SyncBehindWithObserver(ctx context.Context, repos []Repository, netLimit int, obs BatchObserver) (ExecutionReport, error) {
	var behind []Repository
	var skipped []RepoResult
	for _, r := range repos {
		if r.Behind > 0 && (r.Kind != "submodule" || r.Target != "") {
			behind = append(behind, r)
		} else {
			skipped = append(skipped, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	report, err := SyncReposWithConfig(ctx, behind, SyncOptions{NetLimit: netLimit, AllowDirtyFF: true, Observer: obs})
	report.Action = "sync --behind"
	report.Results = append(report.Results, skipped...)
	return report, err
}
