package ops

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/runstate"
	"github.com/mudssky/agent-repos/internal/workspace"
)

// RunSummary is a compact overview entry for `agent-repos logs`.
type RunSummary struct {
	RunID       string `json:"runId"`
	Kind        string `json:"kind"`
	Workspace   string `json:"workspace"`
	Command     string `json:"command"`
	StartedAt   string `json:"startedAt"`
	Resumable   bool   `json:"resumable"`
	Succeeded   int    `json:"succeeded"`
	Failed      int    `json:"failed"`
	Incomplete  int    `json:"incomplete"`
	Skipped     int    `json:"skipped"`
	ResumedFrom string `json:"resumedFrom,omitempty"`
}

// RepoLogEntry pairs a repository's checkpoint metadata with its persisted log content.
type RepoLogEntry struct {
	Path       string `json:"path"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exitCode"`
	DurationMs int64  `json:"durationMs,omitempty"`
	LogFile    string `json:"logFile,omitempty"`
	Error      string `json:"error,omitempty"`
	Content    string `json:"content,omitempty"`
}

// RunLogsDetail is the JSON structure for `agent-repos logs <run-id|last> [repo] [--failed]`.
type RunLogsDetail struct {
	RunID       string         `json:"runId"`
	Kind        string         `json:"kind"`
	Workspace   string         `json:"workspace"`
	Command     string         `json:"command"`
	StartedAt   string         `json:"startedAt"`
	Resumable   bool           `json:"resumable"`
	ResumedFrom string         `json:"resumedFrom,omitempty"`
	Repos       []RepoLogEntry `json:"repos"`
}

// SummarizeRun converts a RunState into a compact RunSummary.
func SummarizeRun(st runstate.RunState) RunSummary {
	s := RunSummary{
		RunID:       st.RunID,
		Kind:        st.Kind,
		Workspace:   st.Workspace,
		Command:     formatRunCommandLabel(st),
		StartedAt:   st.StartedAt.Local().Format("2006-01-02 15:04:05"),
		Resumable:   runstate.IsResumable(st),
		ResumedFrom: st.ResumedFrom,
	}
	for _, r := range st.Repos {
		switch r.Status {
		case runstate.StatusSucceeded:
			s.Succeeded++
		case runstate.StatusSkipped:
			s.Skipped++
		case runstate.StatusFailed, runstate.StatusTimedOut:
			s.Failed++
		case runstate.StatusPending, runstate.StatusRunning, runstate.StatusCanceled:
			s.Incomplete++
		}
	}
	return s
}

func formatRunCommandLabel(st runstate.RunState) string {
	if st.Kind == "run" && st.Script != "" {
		if len(st.Command) > 0 {
			return fmt.Sprintf("run %s -- %s", st.Script, workspace.FormatCLI(st.Command))
		}
		return "run " + st.Script
	}
	if len(st.Command) > 0 {
		return "exec -- " + workspace.FormatCLI(st.Command)
	}
	return st.Kind
}

// RenderRunsList renders historical run summaries as a table or JSON array.
func RenderRunsList(l i18n.Language, out io.Writer, runs []runstate.RunState, limit int, asJSON bool) error {
	if limit > 0 && len(runs) > limit {
		runs = runs[:limit]
	}
	summaries := make([]RunSummary, 0, len(runs))
	for _, st := range runs {
		summaries = append(summaries, SummarizeRun(st))
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(summaries)
	}
	if len(summaries) == 0 {
		fmt.Fprintln(out, l.T("logs.empty"))
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, l.T("logs.list_header"))
	for _, s := range summaries {
		status := l.T("logs.state_done")
		if s.Resumable {
			status = l.T("logs.state_resumable")
		}
		counts := fmt.Sprintf("ok:%d fail:%d skip:%d", s.Succeeded, s.Failed+s.Incomplete, s.Skipped)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.RunID, s.StartedAt, status, counts, s.Command)
	}
	return tw.Flush()
}

// BuildRunLogsDetail filters a RunState by optional repo path or failed-only flag and optionally loads log contents.
func BuildRunLogsDetail(st runstate.RunState, repoPath string, failedOnly bool, includeContent bool) (RunLogsDetail, error) {
	detail := RunLogsDetail{
		RunID:       st.RunID,
		Kind:        st.Kind,
		Workspace:   st.Workspace,
		Command:     formatRunCommandLabel(st),
		StartedAt:   st.StartedAt.Local().Format("2006-01-02 15:04:05"),
		Resumable:   runstate.IsResumable(st),
		ResumedFrom: st.ResumedFrom,
		Repos:       []RepoLogEntry{},
	}
	wantRepo := filepath.ToSlash(strings.TrimSpace(repoPath))
	for _, r := range st.Repos {
		if wantRepo != "" && r.Path != wantRepo {
			continue
		}
		if failedOnly && !runstate.NeedsRetry(r.Status) {
			continue
		}
		entry := RepoLogEntry{
			Path:       r.Path,
			Status:     r.Status,
			ExitCode:   r.ExitCode,
			DurationMs: r.DurationMs,
			LogFile:    r.LogFile,
			Error:      r.Error,
		}
		if includeContent && r.LogFile != "" {
			if data, err := os.ReadFile(filepath.Clean(r.LogFile)); err == nil {
				entry.Content = string(data)
			}
		}
		detail.Repos = append(detail.Repos, entry)
	}
	if wantRepo != "" && len(detail.Repos) == 0 {
		return detail, fmt.Errorf("repository %q not found in run %s", wantRepo, st.RunID)
	}
	return detail, nil
}

func renderRepoLogContents(out io.Writer, repos []RepoLogEntry) {
	for i, r := range repos {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintf(out, "==> %s (%s, exit %d, %dms)\n", r.Path, r.Status, r.ExitCode, r.DurationMs)
		if r.LogFile != "" {
			fmt.Fprintf(out, "log: %s\n", r.LogFile)
		}
		switch {
		case r.Content != "":
			fmt.Fprint(out, r.Content)
			if !strings.HasSuffix(r.Content, "\n") {
				fmt.Fprintln(out)
			}
		case r.Error != "":
			fmt.Fprintln(out, r.Error)
		}
	}
}

// RenderRunLogsDetail renders a run's repository summary or full persisted log contents.
func RenderRunLogsDetail(l i18n.Language, out io.Writer, detail RunLogsDetail, showContent bool, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(detail)
	}
	if len(detail.Repos) == 0 {
		fmt.Fprintf(out, l.T("logs.no_matching_repos"), detail.RunID)
		return nil
	}
	if showContent {
		renderRepoLogContents(out, detail.Repos)
		return nil
	}
	fmt.Fprintf(out, l.T("logs.run_header"), detail.RunID, detail.StartedAt, detail.Command)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, l.T("logs.detail_header"))
	for _, r := range detail.Repos {
		dur := fmt.Sprintf("%dms", r.DurationMs)
		logCol := r.LogFile
		if logCol == "" {
			logCol = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", r.Path, r.Status, r.ExitCode, dur, logCol)
	}
	return tw.Flush()
}

// RenderPruneResult renders the result of `agent-repos logs prune`.
func RenderPruneResult(l i18n.Language, out io.Writer, res runstate.PruneResult, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	if res.DryRun {
		fmt.Fprintf(out, l.T("logs.prune_dry_run"), res.Removed, res.Kept, formatByteSize(res.FreedBytes))
		return nil
	}
	fmt.Fprintf(out, l.T("logs.prune_done"), res.Removed, res.Kept, formatByteSize(res.FreedBytes))
	return nil
}

func formatByteSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
