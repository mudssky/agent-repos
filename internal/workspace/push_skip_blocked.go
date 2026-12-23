package workspace

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mudssky/agent-repos/internal/gitx"
)

// PushOptions configures standalone `agent-repos push` execution with preflight fetch checks,
// dirty-worktree support for already-committed history, and skip-blocked or strict behavior.
type PushOptions struct {
	NetLimit  int
	SyncFirst bool
	Strict    bool
	DryRun    bool
	AllRepos  []Repository
	Observer  BatchObserver
}

// pushHardBlocker returns a structural blocker preventing an ahead repository from being pushed.
// Uncommitted worktree or staged edits are intentionally NOT blockers for pushing commits.
func (r Repository) pushHardBlocker() string {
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
	case r.Conflicts > 0:
		return "unresolved conflicts"
	case r.Operation != "":
		return "finish " + r.Operation + " first"
	case r.Branch == "" || r.Branch == branchDetached:
		return "detached HEAD; switch to a tracking branch"
	case r.Target != "" && r.Target != r.Branch:
		return "expected branch " + r.Target
	case r.Upstream != "origin/"+r.Branch:
		return "expected origin tracking branch"
	case r.Behind > 0:
		return reasonDivergedHistory
	}
	return ""
}

// PushReposWithOptions preflights ahead repositories via remote fetch and pushes eligible
// commits children-first. Unrelated repositories with no ahead commits are skipped without
// blocking healthy pushes; in default (non-strict) mode, blocked ahead repositories are
// reported in Attention while healthy repositories still push cleanly.
func PushReposWithOptions(ctx context.Context, repos []Repository, opts PushOptions) (ExecutionReport, error) {
	if opts.NetLimit <= 0 {
		opts.NetLimit = gitx.DefaultNetworkConcurrency()
	}
	action := PhasePush
	if opts.SyncFirst {
		action = "push --sync-first"
	}
	report := ExecutionReport{
		Action:  action,
		DryRun:  opts.DryRun,
		Success: true,
		Summary: &SyncSummary{},
		Results: []RepoResult{},
	}

	var attention []AttentionItem
	var execErrs []error
	if opts.SyncFirst && !opts.DryRun {
		var syncErr error
		attention, execErrs, syncErr = runPushSyncFirst(ctx, repos, opts, &report, attention, execErrs)
		if syncErr != nil {
			report.Success = false
			report.Error = syncErr.Error()
			return report, syncErr
		}
	}

	candidates, attention, skippedResults, strictErrs := partitionPushRepos(repos, opts.Strict, report.Summary, attention)
	if opts.DryRun {
		return finalizePushDryRun(ctx, repos, candidates, attention, skippedResults, opts, report), nil
	}
	if opts.Strict && len(strictErrs) > 0 {
		return finalizeStrictPushFailure(repos, opts, report, attention, skippedResults, strictErrs)
	}

	plans, fetchErrs := preflightSkipBlockedTargets(ctx, repos, candidates, opts.NetLimit, opts.Observer)
	pushQueue, attention, execErrs := collectPushQueue(repos, candidates, plans, fetchErrs, opts.Strict, &report, attention, execErrs)
	if opts.Strict && len(execErrs) > 0 {
		return finalizeStrictPushFailure(repos, opts, report, attention, skippedResults, execErrs)
	}

	if len(pushQueue) == 0 && opts.Strict && len(attention) == 0 && report.Summary.Updated == 0 {
		err := errors.New("no commits ahead of upstream")
		report.Success = false
		report.Error = err.Error()
		report.Results = append(report.Results, skippedResults...)
		return report, err
	}

	if opts.Strict {
		if err := runStrictPushQueue(ctx, pushQueue, opts.Observer, &report); err != nil {
			execErrs = append(execErrs, err)
		} else {
			report.Summary.Pushed += len(pushQueue)
		}
	} else {
		attention, execErrs = executeSkipBlockedPushes(ctx, pushQueue, opts.Observer, &report, attention, execErrs)
	}

	report.Results = append(report.Results, skippedResults...)
	sortAttentionItems(attention)
	report.Attention = attention
	unselected := countUnselectedScope(opts.AllRepos, repos)
	report.Summary.ExcludedRuntime = unselected.runtime
	report.Summary.ExcludedDeferred = unselected.deferred
	report.Summary.ExcludedSyncExplicit = unselected.syncExplicit
	report.NextSteps = buildSyncNextSteps(attention, unselected)
	if err := errors.Join(execErrs...); err != nil {
		report.Success = false
		report.Error = err.Error()
		return report, err
	}
	return report, nil
}

func runPushSyncFirst(
	ctx context.Context,
	repos []Repository,
	opts PushOptions,
	report *ExecutionReport,
	attention []AttentionItem,
	execErrs []error,
) ([]AttentionItem, []error, error) {
	if opts.Strict {
		syncRep, err := SyncBehindWithObserver(ctx, repos, opts.NetLimit, opts.Observer)
		for _, res := range syncRep.Results {
			if res.Status != resultStatusSkipped {
				report.Results = append(report.Results, res)
				if res.Status == resultStatusSucceeded {
					report.Summary.Updated++
				}
			}
		}
		if err != nil {
			return attention, execErrs, err
		}
		return attention, execErrs, nil
	}
	syncRep, syncErr := SyncSkipBlockedWithOptions(ctx, repos, SyncSkipBlockedOptions{
		Action:     actionSyncName,
		NetLimit:   opts.NetLimit,
		BehindOnly: true,
		AllRepos:   opts.AllRepos,
		Observer:   opts.Observer,
	})
	for _, res := range syncRep.Results {
		if res.Status != resultStatusSkipped {
			report.Results = append(report.Results, res)
		}
	}
	if syncRep.Summary != nil {
		report.Summary.Updated += syncRep.Summary.Updated
		report.Summary.Blocked += syncRep.Summary.Blocked
		report.Summary.Failed += syncRep.Summary.Failed
	}
	attention = append(attention, syncRep.Attention...)
	if syncErr != nil {
		execErrs = append(execErrs, syncErr)
	}
	return attention, execErrs, nil
}

func partitionPushRepos(
	repos []Repository,
	strict bool,
	summary *SyncSummary,
	attention []AttentionItem,
) (candidates []preflightCandidate, nextAttention []AttentionItem, skipped []RepoResult, strictErrs []error) {
	nextAttention = attention
	seenAttention := make(map[string]bool, len(attention))
	for _, item := range attention {
		seenAttention[item.Path] = true
	}
	for i, r := range repos {
		if r.IsLazyUncloned() || r.IsDirLink() || r.Missing {
			summary.Skipped++
			skipped = append(skipped, RepoResult{
				Path: r.Path, Operation: opPush, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
			continue
		}
		if r.Ahead <= 0 {
			summary.UpToDate++
			skipped = append(skipped, RepoResult{
				Path: r.Path, Operation: opPush, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
			continue
		}
		if why := r.pushHardBlocker(); why != "" {
			if !seenAttention[r.Path] {
				item := buildBlockedAttention(r, why)
				nextAttention = append(nextAttention, item)
				seenAttention[r.Path] = true
				if strict {
					summary.Failed++
					strictErrs = append(strictErrs, fmt.Errorf("%s: %s", r.Path, why))
					skipped = append(skipped, RepoResult{
						Path: r.Path, Operation: opPush, Status: resultStatusFailed, BeforeHead: r.Head, Error: why,
					})
				} else {
					summary.Blocked++
					skipped = append(skipped, RepoResult{
						Path: r.Path, Operation: opPush, Status: resultStatusBlocked, BeforeHead: r.Head, Error: why,
					})
				}
			}
			continue
		}
		candidates = append(candidates, preflightCandidate{index: i, allowDirtyFF: false})
	}
	return candidates, nextAttention, skipped, strictErrs
}

func finalizePushDryRun(
	ctx context.Context,
	repos []Repository,
	candidates []preflightCandidate,
	attention []AttentionItem,
	skipped []RepoResult,
	opts PushOptions,
	report ExecutionReport,
) ExecutionReport {
	if opts.SyncFirst {
		syncRep, _ := SyncSkipBlockedWithOptions(ctx, repos, SyncSkipBlockedOptions{
			Action:     actionSyncName,
			BehindOnly: true,
			DryRun:     true,
			AllRepos:   opts.AllRepos,
		})
		seen := make(map[string]bool, len(attention))
		for _, item := range attention {
			seen[item.Path] = true
		}
		for _, res := range syncRep.Results {
			if res.Status == resultStatusPlanned {
				report.Summary.Planned++
				report.Results = append(report.Results, res)
			}
		}
		for _, item := range syncRep.Attention {
			if !seen[item.Path] {
				seen[item.Path] = true
				attention = append(attention, item)
				if item.Category != AttentionMissing {
					report.Summary.Blocked++
				}
			}
		}
	}
	for _, c := range slices.Backward(candidates) {
		r := repos[c.index]
		report.Summary.PlannedPush++
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: opPush, Status: resultStatusPlanned, BeforeHead: r.Head,
		})
	}
	report.Results = append(report.Results, skipped...)
	sortAttentionItems(attention)
	report.Attention = attention
	unselected := countUnselectedScope(opts.AllRepos, repos)
	report.Summary.ExcludedRuntime = unselected.runtime
	report.Summary.ExcludedDeferred = unselected.deferred
	report.Summary.ExcludedSyncExplicit = unselected.syncExplicit
	report.NextSteps = buildSyncNextSteps(attention, unselected)
	return report
}

func collectPushQueue(
	repos []Repository,
	candidates []preflightCandidate,
	plans []syncPlanResult,
	fetchErrs []error,
	strict bool,
	report *ExecutionReport,
	attention []AttentionItem,
	execErrs []error,
) (pushQueue []Repository, nextAttention []AttentionItem, nextErrs []error) {
	nextAttention = attention
	nextErrs = execErrs
	for k, c := range candidates {
		r := repos[c.index]
		if fetchErrs[k] != nil {
			item, isFatal := classifyPreflightError(r, fetchErrs[k])
			nextAttention = append(nextAttention, item)
			if isFatal || strict {
				report.Summary.Failed++
				nextErrs = append(nextErrs, fmt.Errorf("%s: %w", r.Path, fetchErrs[k]))
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: opPush, Status: resultStatusFailed, BeforeHead: r.Head, Error: fetchErrs[k].Error(),
				})
			} else {
				report.Summary.Blocked++
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: opPush, Status: resultStatusBlocked, BeforeHead: r.Head, Error: item.Reason,
				})
			}
			continue
		}
		switch {
		case plans[k].pushEligible && r.canPushBranch():
			pushQueue = append(pushQueue, r)
		case plans[k].ffTarget != "":
			reason := "remote is ahead; pull before pushing"
			item := buildDivergedAttention(r, reason)
			nextAttention = append(nextAttention, item)
			if strict {
				report.Summary.Failed++
				nextErrs = append(nextErrs, fmt.Errorf("%s: %s", r.Path, reason))
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: opPush, Status: resultStatusFailed, BeforeHead: r.Head, Error: reason,
				})
			} else {
				report.Summary.Blocked++
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: opPush, Status: resultStatusBlocked, BeforeHead: r.Head, Error: reason,
				})
			}
		default:
			report.Summary.UpToDate++
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opPush, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	slices.Reverse(pushQueue)
	return pushQueue, nextAttention, nextErrs
}

func finalizeStrictPushFailure(
	repos []Repository,
	opts PushOptions,
	report ExecutionReport,
	attention []AttentionItem,
	skippedResults []RepoResult,
	errs []error,
) (ExecutionReport, error) {
	report.Results = append(report.Results, skippedResults...)
	sortAttentionItems(attention)
	report.Attention = attention
	unselected := countUnselectedScope(opts.AllRepos, repos)
	report.Summary.ExcludedRuntime = unselected.runtime
	report.Summary.ExcludedDeferred = unselected.deferred
	report.Summary.ExcludedSyncExplicit = unselected.syncExplicit
	report.NextSteps = buildSyncNextSteps(attention, unselected)
	err := errors.Join(errs...)
	report.Success = false
	report.Error = err.Error()
	return report, err
}
