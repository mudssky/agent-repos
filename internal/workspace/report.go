package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	opFastForward         = "fast-forward"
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
	Path        string   `json:"path"`
	Category    string   `json:"category"` // conflicts, diverged, local_changes, branch_or_upstream, missing, fetch_failed, ff_failed
	Reason      string   `json:"reason"`
	Ahead       int      `json:"ahead,omitempty"`
	Behind      int      `json:"behind,omitempty"`
	Changes     int      `json:"changes,omitempty"`
	Staged      bool     `json:"staged,omitempty"`
	Conflicts   int      `json:"conflicts,omitempty"`
	Action      string   `json:"action"` // ask_user, ignore_unless_requested, retry_or_report
	Options     []string `json:"options,omitempty"`
	Recommended string   `json:"recommended,omitempty"`
}

// SyncSummary summarizes counts for sync --skip-blocked execution or preview.
type SyncSummary struct {
	Updated  int `json:"updated"`
	Planned  int `json:"planned,omitempty"`
	UpToDate int `json:"upToDate"`
	Blocked  int `json:"blocked"`
	Missing  int `json:"missing"`
	Failed   int `json:"failed"`
	Skipped  int `json:"skipped"`
}

// ExecutionReport is the structured per-repo receipt for sync, commit, and push commands.
type ExecutionReport struct {
	Action       string          `json:"action"`
	DryRun       bool            `json:"dryRun,omitempty"`
	Success      bool            `json:"success"`
	Error        string          `json:"error,omitempty"`
	Drift        []StateDrift    `json:"drift,omitempty"`
	Summary      *SyncSummary    `json:"summary,omitempty"`
	Results      []RepoResult    `json:"results"`
	Attention    []AttentionItem `json:"attention,omitempty"`
	NextSteps    []string        `json:"nextSteps,omitempty"`
	Repositories []Repository    `json:"repositories,omitempty"`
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

// RenderExecutionReport formats report as JSON or concise human-readable lines.
func RenderExecutionReport(l i18n.Language, out io.Writer, report ExecutionReport, asJSON bool) error {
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
	if len(report.Results) > 0 {
		for _, res := range report.Results {
			if res.Status == resultStatusSkipped || res.Status == resultStatusBlocked {
				continue
			}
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
	}
	renderExecutionSummaryAndAttention(out, report)
	return nil
}

func renderExecutionSummaryAndAttention(out io.Writer, report ExecutionReport) {
	if report.Summary != nil {
		s := report.Summary
		if report.DryRun {
			fmt.Fprintf(out, "Dry run summary: %d planned, %d up-to-date, %d blocked, %d missing, %d skipped\n",
				s.Planned, s.UpToDate, s.Blocked, s.Missing, s.Skipped)
		} else {
			fmt.Fprintf(out, "Sync summary: %d updated, %d up-to-date, %d blocked, %d missing, %d failed, %d skipped\n",
				s.Updated, s.UpToDate, s.Blocked, s.Missing, s.Failed, s.Skipped)
		}
	}
	if len(report.Attention) > 0 {
		fmt.Fprintln(out, "\nNeeds attention:")
		var missingPaths []string
		for _, item := range report.Attention {
			if item.Category == AttentionMissing {
				missingPaths = append(missingPaths, item.Path)
				continue
			}
			fmt.Fprintf(out, "  ! [%s] %s — %s\n", item.Category, item.Path, item.Reason)
			if item.Recommended != "" {
				fmt.Fprintf(out, "      recommended: %s\n", item.Recommended)
			}
			for i, opt := range item.Options {
				fmt.Fprintf(out, "      option %d: %s\n", i+1, opt)
			}
		}
		if len(missingPaths) > 0 {
			fmt.Fprintf(out, "  · [missing] %d uncloned repo(s) ignored (run 'agent-repos init <path>' only if requested)\n", len(missingPaths))
		}
	}
	if len(report.NextSteps) > 0 {
		fmt.Fprintln(out, "\nNext steps:")
		for _, step := range report.NextSteps {
			fmt.Fprintf(out, "  - %s\n", step)
		}
	}
}
