package workspace

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/mudssky/agent-repos/internal/i18n"
)

const (
	resultStatusSucceeded = "succeeded"
	resultStatusFailed    = "failed"
	resultStatusSkipped   = "skipped"
	resultStatusBlocked   = "blocked"
	resultStatusPlanned   = "planned"
	resultStatusNotRun    = "not_run"
	actionSyncName        = "sync"
	actionPullName        = "pull"
	opFastForward         = "fast-forward"
	opPush                = "push"
)

// RepoResult records the outcome of one mutating operation on a repository.
type RepoResult struct {
	Path       string `json:"path"`
	Operation  string `json:"operation"`
	Status     string `json:"status"` // succeeded, failed, skipped, not_run
	BeforeHead string `json:"beforeHead,omitempty"`
	AfterHead  string `json:"afterHead,omitempty"`
	Commit     string `json:"commit,omitempty"`
	Error      string `json:"error,omitempty"`
}

// StateDrift records a mismatch detected by --expect-state before executing a write command.
type StateDrift struct {
	Path     string `json:"path"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
	Reason   string `json:"reason"`
}

// AttentionItem describes a repository that could not be synced automatically under
// --skip-blocked, paired with actionable options and a recommended resolution for humans and agents.
type AttentionItem struct {
	Path         string   `json:"path"`
	Category     string   `json:"category"` // conflicts, diverged, local_changes, branch_or_upstream, missing, fetch_failed, ff_failed
	Reason       string   `json:"reason"`
	Ahead        int      `json:"ahead,omitempty"`
	Behind       int      `json:"behind,omitempty"`
	Changes      int      `json:"changes,omitempty"`
	Staged       bool     `json:"staged,omitempty"`
	Conflicts    int      `json:"conflicts,omitempty"`
	OverlapFiles []string `json:"overlapFiles,omitempty"`
	Action       string   `json:"action"` // ask_user, ignore_unless_requested, retry_or_report
	Options      []string `json:"options,omitempty"`
	Recommended  string   `json:"recommended,omitempty"`
}

// SyncSummary summarizes counts for pull or sync execution or preview.
type SyncSummary struct {
	Updated              int `json:"updated"`
	Pushed               int `json:"pushed,omitempty"`
	Planned              int `json:"planned,omitempty"`
	PlannedPush          int `json:"plannedPush,omitempty"`
	UpToDate             int `json:"upToDate"`
	Blocked              int `json:"blocked"`
	Missing              int `json:"missing"`
	Failed               int `json:"failed"`
	Skipped              int `json:"skipped"`
	ExcludedRuntime      int `json:"excludedRuntime,omitempty"`
	ExcludedDeferred     int `json:"excludedDeferred,omitempty"`
	ExcludedSyncExplicit int `json:"excludedSyncExplicit,omitempty"`
}

// ExecutionReport is the structured per-repo receipt for sync, commit, and push commands.
type ExecutionReport struct {
	Action        string              `json:"action"`
	DryRun        bool                `json:"dryRun,omitempty"`
	Success       bool                `json:"success"`
	Error         string              `json:"error,omitempty"`
	Drift         []StateDrift        `json:"drift,omitempty"`
	Summary       *SyncSummary        `json:"summary,omitempty"`
	Results       []RepoResult        `json:"results"`
	Attention     []AttentionItem     `json:"attention,omitempty"`
	NextSteps     []string            `json:"nextSteps,omitempty"`
	SkippedNested []SkippedNestedInfo `json:"skippedNested,omitempty"`
	Repositories  []Repository        `json:"repositories,omitempty"`
}

// ReportedError marks an error whose structured JSON report has already been written to stdout.
type ReportedError struct {
	Err error
}

func (e ReportedError) Error() string { return e.Err.Error() }
func (e ReportedError) Unwrap() error { return e.Err }

// IsReportedError reports whether err is already wrapped as a ReportedError.
func IsReportedError(err error) bool {
	var re ReportedError
	return errors.As(err, &re)
}

// RepoFingerprint computes a deterministic state fingerprint for a single repository.
func RepoFingerprint(r Repository) string {
	h := sha256.New()
	fmt.Fprintf(h, "v1\x00%s\x00%s\x00%t\x00%s\x00%s\x00%s\x00%d\x00%d\x00%s\x00%d\x00%t\x00%s",
		r.Path, r.Kind, r.Missing, r.Branch, r.Head, r.Upstream,
		r.Ahead, r.Behind, r.Operation, r.Conflicts, r.PointerChanged, r.index)
	return "rfp1:" + hex.EncodeToString(h.Sum(nil))[:16]
}

// WorkspaceFingerprint computes an aggregate state fingerprint across repos.
func WorkspaceFingerprint(repos []Repository) string {
	h := sha256.New()
	h.Write([]byte("v1\x00"))
	for _, r := range repos {
		fmt.Fprintf(h, "%s=%s\x00", r.Path, RepoFingerprint(r))
	}
	return "fp1:" + hex.EncodeToString(h.Sum(nil))[:16]
}

// RepoFingerprintMap returns a map from repository path to its RepoFingerprint.
func RepoFingerprintMap(repos []Repository) map[string]string {
	m := make(map[string]string, len(repos))
	for _, r := range repos {
		m[r.Path] = RepoFingerprint(r)
	}
	return m
}

// VerifyExpectedState validates --expect-state tokens against the current repository slice.
func VerifyExpectedState(repos []Repository, expected []string) ([]StateDrift, error) {
	if len(expected) == 0 {
		return nil, nil
	}
	byPath := RepoFingerprintMap(repos)
	wholeActual := WorkspaceFingerprint(repos)
	var drifts []StateDrift
	for _, raw := range expected {
		token := strings.TrimSpace(raw)
		if token == "" {
			continue
		}
		if strings.HasPrefix(token, "fp1:") {
			if token != wholeActual {
				drifts = append(drifts, StateDrift{
					Path:     "*",
					Expected: token,
					Actual:   wholeActual,
					Reason:   "workspace state changed since plan",
				})
			}
			continue
		}
		p, want, ok := strings.Cut(token, "=")
		if !ok || p == "" || !strings.HasPrefix(want, "rfp1:") {
			return nil, fmt.Errorf("invalid --expect-state %q: expected fp1:<hash> or <path>=rfp1:<hash>", raw)
		}
		norm := NormalizeSelector(p)
		actual, exists := byPath[norm]
		if !exists {
			drifts = append(drifts, StateDrift{
				Path:     norm,
				Expected: want,
				Actual:   "",
				Reason:   "repository not in selected scope",
			})
			continue
		}
		if actual != want {
			drifts = append(drifts, StateDrift{
				Path:     norm,
				Expected: want,
				Actual:   actual,
				Reason:   "repository head, branch, or staged index changed since plan",
			})
		}
	}
	if len(drifts) > 0 {
		var paths []string
		for _, d := range drifts {
			paths = append(paths, d.Path)
		}
		return drifts, fmt.Errorf("state drift detected in %s; re-run plan before executing", strings.Join(paths, ", "))
	}
	return nil, nil
}

// ShortSHA truncates a Git SHA to 7 characters.
func ShortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// RenderExecutionReport formats report as JSON or concise human-readable lines using default folding options.
func RenderExecutionReport(l i18n.Language, out io.Writer, report ExecutionReport, asJSON bool) error {
	return RenderExecutionReportWithOptions(l, out, report, asJSON, ListRenderOptions{})
}

// RenderExecutionReportWithOptions formats report as JSON or prioritized human-readable lines,
// folding uncloned/missing and not_run repositories at the bottom according to opts.
func RenderExecutionReportWithOptions(l i18n.Language, out io.Writer, report ExecutionReport, asJSON bool, opts ListRenderOptions) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	if len(report.Drift) > 0 {
		fmt.Fprintln(out, l.T("report.drift_header"))
		for _, d := range report.Drift {
			fmt.Fprintf(out, "  ! %s  %s\n", d.Path, d.Reason)
		}
	}
	renderExecutionResults(l, out, report.Action, report.Results, opts)
	renderExecutionSummaryAndAttention(l, out, report, opts)
	return nil
}

func renderExecutionResults(l i18n.Language, out io.Writer, action string, results []RepoResult, opts ListRenderOptions) {
	if len(results) == 0 {
		return
	}
	var failed, active, notRun []RepoResult
	for _, res := range results {
		switch res.Status {
		case resultStatusSkipped, resultStatusBlocked:
			continue
		case resultStatusFailed:
			failed = append(failed, res)
		case resultStatusNotRun:
			notRun = append(notRun, res)
		default:
			active = append(active, res)
		}
	}
	if strings.HasPrefix(action, actionSyncName) || strings.HasPrefix(action, actionPullName) {
		slices.SortStableFunc(active, func(a, b RepoResult) int {
			if c := cmp.Compare(a.Path, b.Path); c != 0 {
				return c
			}
			return cmp.Compare(a.Operation, b.Operation)
		})
		slices.SortStableFunc(notRun, func(a, b RepoResult) int {
			return cmp.Compare(a.Path, b.Path)
		})
	}
	if !opts.StreamedResults {
		for _, res := range failed {
			printRepoResultLine(out, res)
		}
		for _, res := range active {
			printRepoResultLine(out, res)
		}
	}
	if len(notRun) > 0 {
		if opts.Verbose || opts.ShowAll {
			for _, res := range notRun {
				printRepoResultLine(out, res)
			}
		} else {
			fmt.Fprintf(out, l.T("report.not_run_folded"), len(notRun))
		}
	}
}

func printRepoResultLine(out io.Writer, res RepoResult) {
	mark := "•"
	switch res.Status {
	case resultStatusSucceeded:
		mark = "✓"
	case resultStatusPlanned:
		mark = "→"
	case resultStatusFailed:
		mark = "✗"
	case resultStatusNotRun:
		mark = "-"
	}
	detail := res.Status
	if res.Commit != "" {
		detail += " " + ShortSHA(res.Commit)
	} else if res.AfterHead != "" && res.AfterHead != res.BeforeHead {
		detail += " " + ShortSHA(res.BeforeHead) + "->" + ShortSHA(res.AfterHead)
	}
	if res.Error != "" {
		detail += ": " + res.Error
	}
	fmt.Fprintf(out, "  %s %-20s %-12s %s\n", mark, res.Path, res.Operation, detail)
}

func renderSnapshotDiffNotice(l i18n.Language, out io.Writer, repos []Repository) {
	var pins []string
	for _, r := range repos {
		if r.PointerChanged {
			pins = append(pins, r.Path)
		}
	}
	if len(pins) > 0 {
		fmt.Fprintf(out, l.T("report.snapshot_differs"), strings.Join(pins, ", "))
	}
}

func formatAttentionSummary(l i18n.Language, item AttentionItem) string {
	switch item.Category {
	case AttentionConflicts:
		if item.Conflicts > 0 {
			return l.Tf("report.attention.conflicts", item.Conflicts)
		}
		return l.Reason(item.Reason)
	case AttentionDiverged:
		if item.Ahead > 0 || item.Behind > 0 {
			return l.Tf("report.attention.diverged", item.Ahead, item.Behind)
		}
		return l.Reason(item.Reason)
	case AttentionLocalChanges:
		var base string
		switch {
		case strings.HasPrefix(item.Reason, "finish "):
			base = l.Reason(item.Reason)
		case len(item.OverlapFiles) > 0:
			base = l.Tf("report.attention.local_changes_overlap", formatOverlapSample(item.OverlapFiles))
		case item.Changes > 0:
			base = l.Tf("report.attention.local_changes", item.Changes)
		case item.Staged:
			base = l.T("report.attention.staged_only")
		default:
			base = l.Reason(reasonLocalChanges)
		}
		if item.Ahead > 0 || item.Behind > 0 {
			return fmt.Sprintf("%s (↑%d ↓%d)", base, item.Ahead, item.Behind)
		}
		return base
	case AttentionFetchFailed:
		return l.Tf("report.attention.fetch_failed", item.Reason)
	case AttentionFFFailed:
		return l.Tf("report.attention.ff_failed", item.Reason)
	case AttentionPushFailed:
		return l.Tf("report.attention.push_failed", item.Reason)
	default:
		return l.Reason(item.Reason)
	}
}

func formatAttentionHint(l i18n.Language, item AttentionItem) string {
	switch item.Category {
	case AttentionConflicts:
		return l.Tf("report.hint.conflicts", item.Path)
	case AttentionDiverged:
		return l.Tf("report.hint.diverged", item.Path)
	case AttentionLocalChanges:
		return l.Tf("report.hint.local_changes", item.Path)
	case AttentionBranchOrUpstream:
		return l.Tf("report.hint.branch_or_upstream", item.Path)
	default:
		return l.Tf("report.hint.failed", item.Path)
	}
}

func renderSyncSummaryLine(l i18n.Language, out io.Writer, report ExecutionReport) {
	if report.Summary == nil {
		return
	}
	s := report.Summary
	isBidir := report.Action == actionSyncName
	if report.DryRun {
		if isBidir || s.PlannedPush > 0 {
			fmt.Fprintf(out, l.T("report.dry_run_bidir_summary"),
				s.Planned, s.PlannedPush, s.UpToDate, s.Blocked, s.Missing, s.Skipped)
			return
		}
		fmt.Fprintf(out, l.T("report.dry_run_summary"),
			s.Planned, s.UpToDate, s.Blocked, s.Missing, s.Skipped)
		return
	}
	if report.Action == actionPullName {
		fmt.Fprintf(out, l.T("report.pull_summary"),
			s.Updated, s.UpToDate, s.Blocked, s.Missing, s.Failed, s.Skipped)
		return
	}
	if report.Action == PhasePush {
		fmt.Fprintf(out, l.T("report.push_summary"),
			s.Pushed, s.UpToDate, s.Blocked, s.Failed, s.Skipped)
		return
	}
	if isBidir || report.Action == "push --sync-first" || s.Pushed > 0 {
		fmt.Fprintf(out, l.T("report.sync_bidir_summary"),
			s.Updated, s.Pushed, s.UpToDate, s.Blocked, s.Missing, s.Failed, s.Skipped)
		return
	}
	fmt.Fprintf(out, l.T("report.sync_summary"),
		s.Updated, s.UpToDate, s.Blocked, s.Missing, s.Failed, s.Skipped)
}

func renderActionableAttention(l i18n.Language, out io.Writer, actionable []AttentionItem, opts ListRenderOptions) {
	if len(actionable) == 0 {
		return
	}
	pathWidth := 20
	for _, item := range actionable {
		if n := len(item.Path); n > pathWidth && n <= 36 {
			pathWidth = n
		}
	}
	fmt.Fprintf(out, "\n%s\n", l.T("report.needs_attention"))
	for _, item := range actionable {
		fmt.Fprintf(out, "  ! %-*s  %s\n", pathWidth, item.Path, formatAttentionSummary(l, item))
		if opts.Verbose || opts.ShowAll {
			fmt.Fprintf(out, "      %s: %s\n", l.T("report.recommended_prefix"), formatAttentionHint(l, item))
		}
	}
}

func renderFoldedSyncFooters(l i18n.Language, out io.Writer, summary *SyncSummary, missingPaths []string, hasActionable bool, opts ListRenderOptions) {
	hasMissing := len(missingPaths) > 0 && !opts.ShouldHideMissing()
	hasExcluded := summary != nil && (summary.ExcludedRuntime > 0 || summary.ExcludedDeferred > 0 || summary.ExcludedSyncExplicit > 0)
	if (hasMissing || hasExcluded) && hasActionable {
		fmt.Fprintln(out)
	}
	RenderFoldedMissing(l, out, missingPaths, opts)
	if summary == nil {
		return
	}
	if summary.ExcludedRuntime > 0 {
		fmt.Fprintf(out, l.T("list.folded_runtime"), summary.ExcludedRuntime)
	}
	if summary.ExcludedDeferred > 0 {
		fmt.Fprintf(out, l.T("list.folded_deferred"), summary.ExcludedDeferred)
	}
	if summary.ExcludedSyncExplicit > 0 {
		fmt.Fprintf(out, l.T("list.folded_sync_explicit"), summary.ExcludedSyncExplicit)
	}
}

func renderExecutionSummaryAndAttention(l i18n.Language, out io.Writer, report ExecutionReport, opts ListRenderOptions) {
	renderSyncSummaryLine(l, out, report)
	renderSnapshotDiffNotice(l, out, report.Repositories)

	var actionable []AttentionItem
	var missingPaths []string
	for _, item := range report.Attention {
		if item.Category == AttentionMissing {
			missingPaths = append(missingPaths, item.Path)
			continue
		}
		actionable = append(actionable, item)
	}
	renderActionableAttention(l, out, actionable, opts)
	renderFoldedSyncFooters(l, out, report.Summary, missingPaths, len(actionable) > 0, opts)
	if len(actionable) > 0 && !opts.Verbose && !opts.ShowAll {
		fmt.Fprint(out, l.T("report.blocked_tip"))
	}
}
