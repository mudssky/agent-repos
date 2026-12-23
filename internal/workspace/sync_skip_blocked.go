package workspace

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
)

const (
	// AttentionConflicts marks repositories with unresolved Git merge/rebase conflicts.
	AttentionConflicts = "conflicts"
	// AttentionDiverged marks repositories whose local branch diverged from origin.
	AttentionDiverged = "diverged"
	// AttentionLocalChanges marks repositories with uncommitted edits, staged files, or an in-progress Git op.
	AttentionLocalChanges = "local_changes"
	// AttentionBranchOrUpstream marks repositories on a detached HEAD, non-default branch, or non-origin upstream.
	AttentionBranchOrUpstream = "branch_or_upstream"
	// AttentionMissing marks declared repositories that are not cloned locally.
	AttentionMissing = "missing"
	// AttentionFetchFailed marks repositories whose remote fetch failed during sync.
	AttentionFetchFailed = "fetch_failed"
	// AttentionFFFailed marks repositories whose fast-forward execution failed.
	AttentionFFFailed = "ff_failed"
	// AttentionPushFailed marks repositories whose push execution failed during bidirectional sync.
	AttentionPushFailed = "push_failed"

	actionAskUser               = "ask_user"
	actionIgnoreUnlessRequested = "ignore_unless_requested"
	actionRetryOrReport         = "retry_or_report"
)

// SyncSkipBlockedOptions configures best-effort pull or bidirectional sync that skips blocked
// repositories and returns structured options + recommended actions for humans and agents.
type SyncSkipBlockedOptions struct {
	Action        string // "sync" (default) or "pull"
	NetLimit      int
	BehindOnly    bool
	DryRun        bool
	FailOnMissing bool          // When true (sync.missing=fail), uncloned repositories fail the sync report.
	Push          bool          // When true, push ahead commits children-first after fast-forwarding behind repos.
	AllRepos      []Repository  // Full workspace repository list for runtime/deferred next-step hints
	Observer      BatchObserver // Optional real-time progress observer for fetch/fast-forward/push stages.
}

// SyncSkipBlockedWithOptions fast-forwards every clean, tracking repository in repos
// (children first), optionally pushes eligible ahead repositories (including repositories with
// uncommitted worktree edits when opts.Push is true), skips blocked repositories without aborting
// healthy ones, and populates structured Attention items plus NextSteps.
func SyncSkipBlockedWithOptions(ctx context.Context, repos []Repository, opts SyncSkipBlockedOptions) (ExecutionReport, error) {
	if opts.NetLimit <= 0 {
		opts.NetLimit = gitx.DefaultNetworkConcurrency()
	}
	action := opts.Action
	if action == "" {
		action = actionSyncName
	}
	report := ExecutionReport{
		Action:  action,
		DryRun:  opts.DryRun,
		Success: true,
		Summary: &SyncSummary{},
		Results: []RepoResult{},
	}

	candidates, attention, skippedResults, missingErrs := partitionSkipBlockedRepos(repos, opts.BehindOnly, opts.FailOnMissing, report.Summary)
	if opts.DryRun {
		return finalizeSkipBlockedDryRun(ctx, repos, candidates, attention, skippedResults, opts, report), nil
	}

	plans, fetchErrs := preflightSkipBlockedTargets(ctx, repos, candidates, opts.NetLimit, opts.Observer)
	execErrs := append([]error(nil), missingErrs...)
	ffQueue, pushQueue, attention, execErrs := collectSkipBlockedQueues(repos, candidates, plans, fetchErrs, opts, &report, attention, execErrs)
	attention, execErrs = executeSkipBlockedFastForwards(ctx, ffQueue, opts.Observer, &report, attention, execErrs)
	attention, execErrs = executeSkipBlockedPushes(ctx, pushQueue, opts.Observer, &report, attention, execErrs)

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

func collectSkipBlockedQueues(
	repos []Repository,
	candidates []preflightCandidate,
	plans []syncPlanResult,
	fetchErrs []error,
	opts SyncSkipBlockedOptions,
	report *ExecutionReport,
	attention []AttentionItem,
	execErrs []error,
) (ffQueue, pushQueue []Repository, nextAttention []AttentionItem, nextErrs []error) {
	for k, c := range candidates {
		r := repos[c.index]
		if fetchErrs[k] != nil {
			item, isFatal := classifyPreflightError(r, fetchErrs[k])
			attention = append(attention, item)
			if isFatal {
				report.Summary.Failed++
				execErrs = append(execErrs, fmt.Errorf("%s: %w", r.Path, fetchErrs[k]))
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: opFastForward, Status: resultStatusFailed, BeforeHead: r.Head, Error: fetchErrs[k].Error(),
				})
			} else {
				report.Summary.Blocked++
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: opFastForward, Status: resultStatusBlocked, BeforeHead: r.Head, Error: item.Reason,
				})
			}
			continue
		}
		switch {
		case plans[k].ffTarget != "":
			r.targetSHA = plans[k].ffTarget
			ffQueue = append(ffQueue, r)
		case opts.Push && !opts.BehindOnly && plans[k].pushEligible && r.canPushBranch():
			pushQueue = append(pushQueue, r)
		default:
			report.Summary.UpToDate++
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
		}
	}
	// Execute children-first so parent updates/pushes never outpace nested children.
	slices.Reverse(ffQueue)
	slices.Reverse(pushQueue)
	return ffQueue, pushQueue, attention, execErrs
}

func executeSkipBlockedFastForwards(
	ctx context.Context,
	queue []Repository,
	obs BatchObserver,
	report *ExecutionReport,
	attention []AttentionItem,
	execErrs []error,
) ([]AttentionItem, []error) {
	if len(queue) > 0 {
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventPhase, Phase: PhaseFastForward, Total: len(queue)})
	}
	for _, r := range queue {
		started := time.Now()
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventItemStart, Phase: PhaseFastForward, Total: len(queue), RepoPath: r.Path, Operation: opFastForward})
		if stepErr := applySingleFastForward(ctx, r, r.targetSHA, true); stepErr != nil {
			if isWorktreeOverwriteError(stepErr) {
				item, _ := classifyPreflightError(r, stepErr)
				if item.Category != AttentionLocalChanges {
					item = buildBlockedAttention(r, reasonLocalChanges)
				}
				EmitBatchEvent(obs, BatchEvent{
					Kind: BatchEventItemDone, Phase: PhaseFastForward, Total: len(queue),
					RepoPath: r.Path, Operation: opFastForward, Status: resultStatusBlocked, Detail: item.Reason,
					Duration: time.Since(started),
				})
				report.Summary.Blocked++
				attention = append(attention, item)
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: opFastForward, Status: resultStatusBlocked, BeforeHead: r.Head, Error: item.Reason,
				})
				continue
			}
			EmitBatchEvent(obs, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhaseFastForward, Total: len(queue),
				RepoPath: r.Path, Operation: opFastForward, Status: resultStatusFailed, Detail: stepErr.Error(),
				Duration: time.Since(started), Highlight: true,
			})
			report.Summary.Failed++
			execErrs = append(execErrs, fmt.Errorf("%s: %w", r.Path, stepErr))
			attention = append(attention, buildFFFailedAttention(r, stepErr))
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusFailed, BeforeHead: r.Head, Error: stepErr.Error(),
			})
			continue
		}
		EmitBatchEvent(obs, BatchEvent{
			Kind: BatchEventItemDone, Phase: PhaseFastForward, Total: len(queue),
			RepoPath: r.Path, Operation: opFastForward, Status: resultStatusSucceeded,
			Detail: ShortSHA(r.Head) + "->" + ShortSHA(r.targetSHA), Duration: time.Since(started), Highlight: true,
		})
		report.Summary.Updated++
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: opFastForward, Status: resultStatusSucceeded, BeforeHead: r.Head, AfterHead: r.targetSHA,
		})
	}
	return attention, execErrs
}

func executeSkipBlockedPushes(
	ctx context.Context,
	queue []Repository,
	obs BatchObserver,
	report *ExecutionReport,
	attention []AttentionItem,
	execErrs []error,
) ([]AttentionItem, []error) {
	if len(queue) > 0 {
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventPhase, Phase: PhasePush, Total: len(queue)})
	}
	for _, r := range queue {
		started := time.Now()
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventItemStart, Phase: PhasePush, Total: len(queue), RepoPath: r.Path, Operation: opPush})
		if stepErr := applySinglePush(ctx, r); stepErr != nil {
			EmitBatchEvent(obs, BatchEvent{
				Kind: BatchEventItemDone, Phase: PhasePush, Total: len(queue),
				RepoPath: r.Path, Operation: opPush, Status: resultStatusFailed, Detail: stepErr.Error(),
				Duration: time.Since(started), Highlight: true,
			})
			report.Summary.Failed++
			execErrs = append(execErrs, fmt.Errorf("%s: %w", r.Path, stepErr))
			attention = append(attention, buildPushFailedAttention(r, stepErr))
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opPush, Status: resultStatusFailed, BeforeHead: r.Head, Error: stepErr.Error(),
			})
			continue
		}
		EmitBatchEvent(obs, BatchEvent{
			Kind: BatchEventItemDone, Phase: PhasePush, Total: len(queue),
			RepoPath: r.Path, Operation: opPush, Status: resultStatusSucceeded, Duration: time.Since(started), Highlight: true,
		})
		report.Summary.Pushed++
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: opPush, Status: resultStatusSucceeded, BeforeHead: r.Head, AfterHead: r.Head,
		})
	}
	return attention, execErrs
}

func partitionSkipBlockedRepos(
	repos []Repository,
	behindOnly, failOnMissing bool,
	summary *SyncSummary,
) (candidates []preflightCandidate, attention []AttentionItem, skipped []RepoResult, missingErrs []error) {
	for i, r := range repos {
		if r.IsLazyUncloned() || r.IsDirLink() || (r.Kind == kindSubmodule && r.Target == "") {
			summary.Skipped++
			skipped = append(skipped, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
			continue
		}
		if why := r.syncHardBlocker(); why != "" {
			if behindOnly && r.Behind == 0 && !r.Missing && r.Conflicts == 0 {
				summary.Skipped++
				skipped = append(skipped, RepoResult{
					Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
				})
				continue
			}
			item := buildBlockedAttention(r, why)
			attention = append(attention, item)
			if item.Category == AttentionMissing {
				summary.Missing++
				if failOnMissing {
					summary.Failed++
					missingErrs = append(missingErrs, fmt.Errorf("%s: %s", r.Path, why))
					skipped = append(skipped, RepoResult{
						Path: r.Path, Operation: opFastForward, Status: resultStatusFailed, BeforeHead: r.Head, Error: why,
					})
				} else {
					skipped = append(skipped, RepoResult{
						Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, Error: why,
					})
				}
				continue
			}
			summary.Blocked++
			skipped = append(skipped, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusBlocked, BeforeHead: r.Head, Error: why,
			})
			continue
		}
		if behindOnly && r.Behind <= 0 {
			summary.UpToDate++
			skipped = append(skipped, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
			continue
		}
		candidates = append(candidates, preflightCandidate{index: i, allowDirtyFF: true})
	}
	return candidates, attention, skipped, missingErrs
}

func finalizeSkipBlockedDryRun(
	ctx context.Context,
	repos []Repository,
	candidates []preflightCandidate,
	attention []AttentionItem,
	skipped []RepoResult,
	opts SyncSkipBlockedOptions,
	report ExecutionReport,
) ExecutionReport {
	for _, c := range slices.Backward(candidates) {
		r := repos[c.index]
		if opts.Push && !opts.BehindOnly && r.Ahead > 0 && r.CanPush() {
			report.Summary.PlannedPush++
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opPush, Status: resultStatusPlanned, BeforeHead: r.Head,
			})
			continue
		}
		if r.Behind > 0 && r.hasLocalChanges() {
			if overlaps, err := checkDirtyFastForwardOverlap(ctx, r, "refs/remotes/origin/"+r.Branch); err == nil && len(overlaps) > 0 {
				overlapErr := &localChangesOverlapError{Files: overlaps, Behind: r.Behind}
				item, _ := classifyPreflightError(r, overlapErr)
				attention = append(attention, item)
				report.Summary.Blocked++
				report.Results = append(report.Results, RepoResult{
					Path: r.Path, Operation: opFastForward, Status: resultStatusBlocked, BeforeHead: r.Head, Error: item.Reason,
				})
				continue
			}
		}
		if opts.BehindOnly && r.Behind <= 0 {
			report.Summary.UpToDate++
			report.Results = append(report.Results, RepoResult{
				Path: r.Path, Operation: opFastForward, Status: resultStatusSkipped, BeforeHead: r.Head, AfterHead: r.Head,
			})
			continue
		}
		report.Summary.Planned++
		report.Results = append(report.Results, RepoResult{
			Path: r.Path, Operation: opFastForward, Status: resultStatusPlanned, BeforeHead: r.Head,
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

func preflightSkipBlockedTargets(ctx context.Context, repos []Repository, candidates []preflightCandidate, netLimit int, obs BatchObserver) ([]syncPlanResult, []error) {
	if len(candidates) > 0 {
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventPhase, Phase: PhaseFetch, Total: len(candidates)})
	}
	return gitx.RunBounded(ctx, len(candidates), netLimit, func(workerCtx context.Context, k int) (syncPlanResult, error) {
		c := candidates[k]
		r := repos[c.index]
		started := time.Now()
		EmitBatchEvent(obs, BatchEvent{Kind: BatchEventItemStart, Phase: PhaseFetch, Total: len(candidates), RepoPath: r.Path, Operation: PhaseFetch})
		planRes, err := r.planSyncContext(workerCtx, c.allowDirtyFF)
		ev := BatchEvent{
			Kind:      BatchEventItemDone,
			Phase:     PhaseFetch,
			Total:     len(candidates),
			RepoPath:  r.Path,
			Operation: opFastForward,
			Status:    resultStatusSkipped,
			Duration:  time.Since(started),
		}
		if err != nil {
			_, isFatal := classifyPreflightError(r, err)
			if isFatal {
				ev.Status = resultStatusFailed
				ev.Detail = err.Error()
				ev.Highlight = true
			} else {
				ev.Status = resultStatusBlocked
				ev.Detail = err.Error()
			}
		}
		EmitBatchEvent(obs, ev)
		return planRes, err
	})
}

func applySinglePush(ctx context.Context, r Repository) error {
	now := Repository{Dir: r.Dir, Path: r.Path, Kind: r.Kind, URL: r.URL, Target: r.Target}
	if err := now.InspectContext(ctx); err != nil {
		return err
	}
	if now.Head != r.Head || now.Branch != r.Branch || now.Upstream != "origin/"+r.Branch || now.Conflicts != 0 || now.Operation != "" || now.Behind > 0 {
		return fmt.Errorf("%s changed during sync; inspect status", r.Path)
	}
	netCtx, cancel := withNetworkTimeout(ctx)
	defer cancel()
	_, err := gitx.GitContext(netCtx, r.Dir, "push", "--no-follow-tags", "--recurse-submodules=check", "origin", r.Head+":refs/heads/"+r.Branch)
	return err
}

func applySingleFastForward(ctx context.Context, r Repository, target string, allowDirtyFF bool) error {
	now := Repository{Dir: r.Dir, Path: r.Path, Kind: r.Kind, URL: r.URL, Target: r.Target}
	if err := now.InspectContext(ctx); err != nil {
		return err
	}
	blocker := now.Blocker()
	if allowDirtyFF {
		blocker = now.syncHardBlocker()
	}
	if now.Head != r.Head || now.Branch != r.Branch || blocker != "" {
		return fmt.Errorf("%s changed during sync; inspect status", r.Path)
	}
	if r.DetachedModule() {
		if err := checkoutDetachedSubmodule(ctx, r, target); err != nil {
			return err
		}
	}
	_, err := gitx.GitContext(ctx, r.Dir, "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", target)
	return err
}

func checkoutDetachedSubmodule(ctx context.Context, r Repository, target string) error {
	ref := "refs/remotes/origin/" + r.Target
	tip, err := gitx.GitReadContext(ctx, r.Dir, "rev-parse", ref)
	if err != nil || tip != target {
		return fmt.Errorf("%s: origin moved; retry sync", r.Path)
	}
	args := []string{"checkout", "--no-recurse-submodules", "--no-overwrite-ignore", "--no-guess"}
	_, err = gitx.GitReadContext(ctx, r.Dir, "show-ref", "--verify", "--quiet", "refs/heads/"+r.Target)
	switch {
	case gitx.NoMatch(err):
		args = append(args, "--track", "-b", r.Target, ref)
	case err != nil:
		return err
	default:
		args = append(args, r.Target, "--")
	}
	if _, err := gitx.GitContext(ctx, r.Dir, args...); err != nil {
		return err
	}
	branch, err := gitx.GitReadContext(ctx, r.Dir, "branch", "--show-current")
	if err != nil || branch != r.Target {
		return fmt.Errorf("%s: expected branch %s after checkout", r.Path, r.Target)
	}
	return nil
}

func classifyPreflightError(r Repository, err error) (AttentionItem, bool) {
	var overlapErr *localChangesOverlapError
	if errors.As(err, &overlapErr) {
		updated := r
		if overlapErr.Behind > 0 {
			updated.Behind = overlapErr.Behind
		}
		item := buildBlockedAttention(updated, overlapErr.Error())
		item.OverlapFiles = append([]string(nil), overlapErr.Files...)
		return item, false
	}
	var divErr *divergedHistoryError
	if errors.As(err, &divErr) {
		updated := r
		if divErr.Ahead > 0 {
			updated.Ahead = divErr.Ahead
		}
		if divErr.Behind > 0 {
			updated.Behind = divErr.Behind
		}
		return buildDivergedAttention(updated, divErr.Error()), false
	}
	msg := err.Error()
	if msg == reasonLocalChanges {
		return buildBlockedAttention(r, msg), false
	}
	if strings.Contains(msg, "diverged") || strings.Contains(msg, "cannot fast-forward") || strings.Contains(msg, "not a fast-forward") {
		return buildDivergedAttention(r, msg), false
	}
	return AttentionItem{
		Path:     r.Path,
		Category: AttentionFetchFailed,
		Reason:   msg,
		Ahead:    r.Ahead,
		Behind:   r.Behind,
		Action:   actionRetryOrReport,
		Options: []string{
			fmt.Sprintf("Retry single repository fetch: git -C %s fetch origin", r.Path),
			"Check network/proxy, SSH key, or remote URL configuration",
		},
		Recommended: fmt.Sprintf("Report fetch error for %s and verify network/credentials before retrying", r.Path),
	}, true
}

func buildFFFailedAttention(r Repository, err error) AttentionItem {
	return AttentionItem{
		Path:     r.Path,
		Category: AttentionFFFailed,
		Reason:   err.Error(),
		Ahead:    r.Ahead,
		Behind:   r.Behind,
		Action:   actionRetryOrReport,
		Options: []string{
			fmt.Sprintf("Inspect repository state: agent-repos status %s --files", r.Path),
			fmt.Sprintf("Retry fast-forward after reviewing changes: agent-repos pull %s", r.Path),
		},
		Recommended: fmt.Sprintf("Inspect %s status before retrying; do not force reset", r.Path),
	}
}

func buildPushFailedAttention(r Repository, err error) AttentionItem {
	return AttentionItem{
		Path:     r.Path,
		Category: AttentionPushFailed,
		Reason:   err.Error(),
		Ahead:    r.Ahead,
		Behind:   r.Behind,
		Action:   actionRetryOrReport,
		Options: []string{
			fmt.Sprintf("Inspect repository state: agent-repos status %s --files", r.Path),
			fmt.Sprintf("Retry push after checking remote/auth: agent-repos push %s", r.Path),
		},
		Recommended: fmt.Sprintf("Inspect %s push error and remote/auth configuration before retrying", r.Path),
	}
}

func buildBlockedAttention(r Repository, reason string) AttentionItem {
	switch {
	case r.Missing:
		return AttentionItem{
			Path:     r.Path,
			Category: AttentionMissing,
			Reason:   reason,
			Action:   actionIgnoreUnlessRequested,
			Options: []string{
				"Keep uncloned (save disk space)",
				fmt.Sprintf("Clone on demand: agent-repos init %s", r.Path),
			},
			Recommended: "Ignore uncloned repositories during sync unless the user explicitly asks to clone them",
		}
	case r.Conflicts > 0:
		return AttentionItem{
			Path:      r.Path,
			Category:  AttentionConflicts,
			Reason:    reason,
			Conflicts: r.Conflicts,
			Changes:   r.Changes,
			Action:    actionAskUser,
			Options: []string{
				fmt.Sprintf("Inspect conflicted files and resolve preserving both sides: agent-repos status %s --files", r.Path),
				fmt.Sprintf("Abort in-progress merge/rebase if started accidentally: git -C %s status", r.Path),
			},
			Recommended: fmt.Sprintf("Inspect and resolve conflicts in %s preserving both sides before syncing or committing", r.Path),
		}
	case r.Operation != "" || r.Staged || r.Changes > 0:
		item := AttentionItem{
			Path:     r.Path,
			Category: AttentionLocalChanges,
			Reason:   formatLocalChangesReason(r, reason),
			Ahead:    r.Ahead,
			Behind:   r.Behind,
			Changes:  r.Changes,
			Staged:   r.Staged,
			Action:   actionAskUser,
			Options: []string{
				fmt.Sprintf("Review diff and commit local work first: git -C %s status -s", r.Path),
				fmt.Sprintf("Temporarily stash local edits, fast-forward sync, then pop stash: git -C %s stash -u", r.Path),
				"Leave untouched and skip syncing this repository for now",
			},
			Recommended: fmt.Sprintf("Review local changes in %s first; commit intentional work or skip for now rather than discarding edits", r.Path),
		}
		if r.Ahead > 0 && r.Behind > 0 {
			item.Category = AttentionDiverged
			item.Options = []string{
				fmt.Sprintf("Review and commit local changes, then rebase onto origin/%s", r.Branch),
				fmt.Sprintf("Review and commit local changes, then merge origin/%s", r.Branch),
				"Keep current working tree untouched and skip for now",
			}
			item.Recommended = fmt.Sprintf("Review local changes in %s first; commit before deciding between rebase or merge (↑%d ↓%d)", r.Path, r.Ahead, r.Behind)
		}
		return item
	case r.Ahead > 0 && r.Behind > 0 || reason == reasonDivergedHistory:
		return buildDivergedAttention(r, reason)
	default:
		return AttentionItem{
			Path:     r.Path,
			Category: AttentionBranchOrUpstream,
			Reason:   reason,
			Ahead:    r.Ahead,
			Behind:   r.Behind,
			Action:   actionAskUser,
			Options: []string{
				fmt.Sprintf("Keep current branch (%s) untouched", r.Branch),
				fmt.Sprintf("Switch back to expected branch or configure origin tracking branch in %s", r.Path),
			},
			Recommended: fmt.Sprintf("Do not switch branches automatically in %s; confirm with the user whether this branch is intentional", r.Path),
		}
	}
}

func buildDivergedAttention(r Repository, reason string) AttentionItem {
	branch := r.Branch
	if branch == "" {
		branch = "main"
	}
	fullReason := reason
	if r.Ahead > 0 || r.Behind > 0 {
		fullReason = fmt.Sprintf("%s (↑%d ↓%d)", reason, r.Ahead, r.Behind)
	}
	return AttentionItem{
		Path:     r.Path,
		Category: AttentionDiverged,
		Reason:   fullReason,
		Ahead:    r.Ahead,
		Behind:   r.Behind,
		Action:   actionAskUser,
		Options: []string{
			fmt.Sprintf("Rebase local commits onto origin/%s (linear history): git -C %s pull --rebase", branch, r.Path),
			fmt.Sprintf("Merge origin/%s into local branch: git -C %s merge origin/%s", branch, r.Path, branch),
			"Leave diverged branch untouched for now",
		},
		Recommended: fmt.Sprintf("Ask user whether to rebase or merge %s (↑%d ↓%d); prefer rebase for unshared personal commits or keep untouched for reference forks", r.Path, r.Ahead, r.Behind),
	}
}

func formatLocalChangesReason(r Repository, reason string) string {
	var parts []string
	parts = append(parts, reason)
	if r.Changes > 0 {
		parts = append(parts, fmt.Sprintf("%d changed", r.Changes))
	}
	if r.Ahead > 0 || r.Behind > 0 {
		parts = append(parts, fmt.Sprintf("↑%d ↓%d", r.Ahead, r.Behind))
	}
	return strings.Join(parts, ", ")
}

func attentionPriority(cat string) int {
	switch cat {
	case AttentionConflicts:
		return 0
	case AttentionFFFailed, AttentionPushFailed:
		return 1
	case AttentionFetchFailed:
		return 2
	case AttentionDiverged:
		return 3
	case AttentionLocalChanges:
		return 4
	case AttentionBranchOrUpstream:
		return 5
	case AttentionMissing:
		return 6
	default:
		return 7
	}
}

func sortAttentionItems(items []AttentionItem) {
	slices.SortStableFunc(items, func(a, b AttentionItem) int {
		if c := cmp.Compare(attentionPriority(a.Category), attentionPriority(b.Category)); c != 0 {
			return c
		}
		return cmp.Compare(a.Path, b.Path)
	})
}

type unselectedScopeCounts struct {
	runtime      int
	deferred     int
	syncExplicit int
}

func countUnselectedScope(allRepos, selectedRepos []Repository) unselectedScopeCounts {
	selectedSet := make(map[string]bool, len(selectedRepos))
	for _, r := range selectedRepos {
		selectedSet[r.Path] = true
	}
	var counts unselectedScopeCounts
	for _, r := range allRepos {
		if selectedSet[r.Path] {
			continue
		}
		switch {
		case r.IsExplicitOnly():
			counts.runtime++
		case r.IsScanDeferred():
			counts.deferred++
		case r.IsSyncExplicit():
			counts.syncExplicit++
		}
	}
	return counts
}

func buildSyncNextSteps(attention []AttentionItem, unselected unselectedScopeCounts) []string {
	var steps []string
	askCount := 0
	missingCount := 0
	for _, item := range attention {
		switch item.Action {
		case actionAskUser:
			askCount++
		case actionIgnoreUnlessRequested:
			missingCount++
		}
	}
	if askCount > 0 {
		steps = append(steps, fmt.Sprintf("Present options and recommended actions to the user for the %d repository(ies) needing manual decision (do not auto-stash, rebase, merge, or switch branches).", askCount))
	}
	if missingCount > 0 {
		steps = append(steps, fmt.Sprintf("Leave %d uncloned repository(ies) untouched unless the user explicitly asks to run 'agent-repos get <path>'.", missingCount))
	}
	if unselected.runtime > 0 {
		steps = append(steps, fmt.Sprintf("%d explicit runtime link repository(ies) were excluded by default; if the user also wants to inspect/sync them, run 'agent-repos status @runtime --json', classify runtime noise (.gitignore) vs real config edits, never read credentials, and ask before syncing.", unselected.runtime))
	}
	if unselected.deferred > 0 {
		steps = append(steps, fmt.Sprintf("%d deferred scan:explicit repository(ies) were skipped; pass '--all' or a specific path only if the user wants to inspect or sync them.", unselected.deferred))
	}
	if unselected.syncExplicit > 0 {
		steps = append(steps, fmt.Sprintf("%d sync:explicit repository(ies) were skipped; pass '--all' or a specific path/group only if the user wants to fetch or sync them.", unselected.syncExplicit))
	}
	return steps
}
