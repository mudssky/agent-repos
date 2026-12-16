package ops

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/diag"
	"github.com/mudssky/agent-repos/internal/runstate"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	resumeSkipReason = "resumed (already succeeded)"
	retrySkipReason  = "not failed in previous run"
)

type preparedResume struct {
	resumedFrom string
	carried     map[string]runstate.RepoState
}

func formatSignatureHint(kind, script string, cmd []string) string {
	if kind == "run" && script != "" {
		if len(cmd) > 0 {
			return fmt.Sprintf("run %s -- %s", script, workspace.FormatCLI(cmd))
		}
		return "run " + script
	}
	return "exec -- " + workspace.FormatCLI(cmd)
}

func evaluateResumeTask(
	ctx context.Context,
	task RepoExecTask,
	prevByPath map[string]runstate.RepoState,
	retryOnly bool,
	noVerifyDirty bool,
) (RepoExecTask, *runstate.RepoState) {
	if task.SkipReason != "" || task.Repo.Missing || len(task.Command) == 0 {
		return task, nil
	}
	prevRepo, found := prevByPath[task.Repo.Path]
	if retryOnly {
		if !found || !runstate.NeedsRetry(prevRepo.Status) {
			task.SkipReason = retrySkipReason
			if found && prevRepo.Status == runstate.StatusSucceeded {
				return task, &prevRepo
			}
		}
		return task, nil
	}
	if !found || prevRepo.Status != runstate.StatusSucceeded {
		return task, nil
	}
	if !noVerifyDirty {
		curHead, curDirty := runstate.RepoFingerprint(ctx, task.Repo.Dir)
		if curDirty == "" || curHead != prevRepo.Head || curDirty != prevRepo.DirtyDigest {
			diag.Logger().Debug("resume_reexecute_changed",
				slog.String("repo", task.Repo.Path),
				slog.String("prev_head", prevRepo.Head),
				slog.String("cur_head", curHead),
			)
			return task, nil
		}
	}
	task.SkipReason = resumeSkipReason
	return task, &prevRepo
}

func prepareResumeTasks(ctx context.Context, tasks []RepoExecTask, opts ExecOptions, kind, sig string) ([]RepoExecTask, preparedResume, error) {
	if opts.ResumeRef != "" && opts.RetryFailedRef != "" {
		return nil, preparedResume{}, errors.New("--resume and --retry-failed cannot be combined")
	}
	ref := opts.ResumeRef
	retryOnly := false
	if opts.RetryFailedRef != "" {
		ref = opts.RetryFailedRef
		retryOnly = true
	}
	if ref == "" {
		return tasks, preparedResume{}, nil
	}

	runsDir, err := runstate.RunsDir()
	if err != nil {
		return nil, preparedResume{}, fmt.Errorf("resolve state dir: %w", err)
	}
	prev, err := runstate.LoadRun(runsDir, ref, opts.WorkspaceRoot)
	if err != nil {
		return nil, preparedResume{}, err
	}
	if prev.Signature != "" && prev.Signature != sig {
		return nil, preparedResume{}, fmt.Errorf(
			"cannot resume run %s: command mismatch (previous: %q, current: %q)",
			prev.RunID,
			formatSignatureHint(prev.Kind, prev.Script, prev.Command),
			formatSignatureHint(kind, opts.Script, opts.Command),
		)
	}

	prevByPath := make(map[string]runstate.RepoState, len(prev.Repos))
	for _, rs := range prev.Repos {
		prevByPath[rs.Path] = rs
	}

	out := make([]RepoExecTask, len(tasks))
	carried := make(map[string]runstate.RepoState)
	for i, task := range tasks {
		updated, keepPrev := evaluateResumeTask(ctx, task, prevByPath, retryOnly, opts.NoVerifyDirty)
		out[i] = updated
		if keepPrev != nil {
			carried[task.Repo.Path] = *keepPrev
		}
	}

	return out, preparedResume{
		resumedFrom: prev.RunID,
		carried:     carried,
	}, nil
}

func startRunRecorder(tasks []RepoExecTask, opts ExecOptions, kind, sig string, limit int, prep preparedResume) *runstate.Recorder {
	if !opts.Record {
		return nil
	}
	runsDir, err := runstate.RunsDir()
	if err != nil {
		diag.Logger().Warn("run_state_dir_unavailable", slog.String("error", err.Error()))
		return nil
	}
	repoStates := make([]runstate.RepoState, len(tasks))
	for i, task := range tasks {
		if prevRepo, ok := prep.carried[task.Repo.Path]; ok {
			// Preserve prior succeeded state and fingerprint so chained --resume stays accurate.
			repoStates[i] = prevRepo
			continue
		}
		rs := runstate.RepoState{
			Path:    task.Repo.Path,
			Dir:     task.Repo.Dir,
			Command: append([]string(nil), task.Command...),
			Status:  runstate.StatusPending,
		}
		switch {
		case task.SkipReason != "":
			rs.Status = runstate.StatusSkipped
			rs.SkipReason = task.SkipReason
		case task.Repo.Missing:
			rs.Status = runstate.StatusSkipped
			rs.SkipReason = hookReasonMissing
		case len(task.Command) == 0 || strings.TrimSpace(task.Command[0]) == "":
			rs.Status = runstate.StatusSkipped
			rs.SkipReason = "no command configured"
		}
		repoStates[i] = rs
	}
	rec, err := runstate.NewRecorder(runsDir, runstate.RunState{
		Kind:        kind,
		Workspace:   opts.WorkspaceRoot,
		Script:      opts.Script,
		Command:     append([]string(nil), opts.Command...),
		Signature:   sig,
		AllowExit:   append([]int(nil), opts.AllowExit...),
		Concurrency: limit,
		ResumedFrom: prep.resumedFrom,
		Repos:       repoStates,
	})
	if err != nil {
		diag.Logger().Warn("run_state_init_failed", slog.String("error", err.Error()))
		return nil
	}
	return rec
}

func formatRepoLogHeader(repoPath string, cmd []string, started time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# repo: %s\n", repoPath)
	fmt.Fprintf(&b, "# command: %s\n", workspace.FormatCLI(diag.SanitizeArgs(cmd)))
	fmt.Fprintf(&b, "# started: %s\n\n", started.UTC().Format(time.RFC3339))
	return b.String()
}

func formatRepoLogFooter(res ExecResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n# status: %s\n", res.Status)
	fmt.Fprintf(&b, "# exit_code: %d\n", res.ExitCode)
	fmt.Fprintf(&b, "# duration_ms: %d\n", res.DurationMs)
	if res.Error != "" {
		fmt.Fprintf(&b, "# error: %s\n", res.Error)
	}
	return b.String()
}

func countRunnableTasks(tasks []RepoExecTask) int {
	n := 0
	for _, t := range tasks {
		if t.SkipReason == "" && !t.Repo.Missing && len(t.Command) > 0 && strings.TrimSpace(t.Command[0]) != "" {
			n++
		}
	}
	return n
}

func execProgressLabel(opts ExecOptions) string {
	if opts.Script != "" {
		return "run " + opts.Script
	}
	if len(opts.Command) > 0 {
		return workspace.FormatCLI(diag.SanitizeArgs(opts.Command))
	}
	return ""
}
