package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudssky/agent-repos/internal/diag"
	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/runstate"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const (
	// DefaultExecTimeout is the per-repository command timeout when --timeout is omitted.
	DefaultExecTimeout = 5 * time.Minute
	// MaxExecOutputBytes caps captured stdout/stderr per repository in exec reports.
	MaxExecOutputBytes = 64 * 1024
)

// ExecOptions configures concurrent multi-repo command execution.
type ExecOptions struct {
	Command        []string
	WorkspaceRoot  string
	Kind           string // "exec" or "run"
	Script         string
	Concurrency    int
	Timeout        time.Duration
	FailFast       bool
	Stream         bool
	StreamOut      io.Writer
	StreamErr      io.Writer
	AllowExit      []int
	Record         bool
	ResumeRef      string
	RetryFailedRef string
	NoVerifyDirty  bool
	Progress       bool
	ProgressOut    io.Writer
	Retention      runstate.RetentionPolicy
}

// ParseAllowExit parses comma-separated or repeated exit code tokens (e.g. "1" or "0,1")
// into a deduplicated list of non-negative exit codes treated as non-failing in exec.
func ParseAllowExit(raw []string) ([]int, error) {
	var codes []int
	for _, entry := range raw {
		for part := range strings.SplitSeq(entry, ",") {
			s := strings.TrimSpace(part)
			if s == "" {
				continue
			}
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 || n > 255 {
				return nil, fmt.Errorf("--allow-exit: invalid exit code %q (expected 0-255)", s)
			}
			if !slices.Contains(codes, n) {
				codes = append(codes, n)
			}
		}
	}
	return codes, nil
}

// RepoExecTask pairs one repository with a concrete argv command or skip reason.
type RepoExecTask struct {
	Repo       workspace.Repository
	Command    []string
	SkipReason string
}

// ExecResult records the outcome of running a command in one repository.
type ExecResult struct {
	Path       string   `json:"path"`
	Command    []string `json:"command,omitempty"`
	Status     string   `json:"status"` // succeeded, failed, skipped, canceled, timed_out
	ExitCode   int      `json:"exitCode"`
	DurationMs int64    `json:"durationMs"`
	Stdout     string   `json:"stdout,omitempty"`
	Stderr     string   `json:"stderr,omitempty"`
	Truncated  bool     `json:"truncated,omitempty"`
	LogFile    string   `json:"logFile,omitempty"`
	Error      string   `json:"error,omitempty"`
}

// ExecReport aggregates per-repository ExecResults.
type ExecReport struct {
	RunID       string       `json:"runId,omitempty"`
	ResumedFrom string       `json:"resumedFrom,omitempty"`
	Script      string       `json:"script,omitempty"`
	Command     []string     `json:"command,omitempty"`
	Concurrency int          `json:"concurrency"`
	Success     bool         `json:"success"`
	Succeeded   int          `json:"succeeded"`
	Failed      int          `json:"failed"`
	Skipped     int          `json:"skipped"`
	Canceled    int          `json:"canceled"`
	TimedOut    int          `json:"timedOut"`
	DurationMs  int64        `json:"durationMs"`
	Results     []ExecResult `json:"results"`
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	remain := b.limit - b.buf.Len()
	if remain <= 0 {
		b.truncated = true
		return origLen, nil
	}
	if len(p) > remain {
		b.buf.Write(p[:remain])
		b.truncated = true
		return origLen, nil
	}
	b.buf.Write(p)
	return origLen, nil
}

// prefixLineWriter writes complete newline-delimited lines prefixed with "[<path>] "
// under a shared mutex so concurrent repository output never tears mid-line.
type prefixLineWriter struct {
	mu     *sync.Mutex
	out    io.Writer
	prefix string
	line   bytes.Buffer
}

func (w *prefixLineWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		idx := bytes.IndexByte(p, '\n')
		if idx < 0 {
			w.line.Write(p)
			break
		}
		w.line.Write(p[:idx])
		w.emitLine()
		p = p[idx+1:]
	}
	return total, nil
}

func (w *prefixLineWriter) Flush() {
	if w.line.Len() > 0 {
		w.emitLine()
	}
}

func (w *prefixLineWriter) emitLine() {
	text := strings.TrimSuffix(w.line.String(), "\r")
	w.line.Reset()
	w.mu.Lock()
	defer w.mu.Unlock()
	fmt.Fprintf(w.out, "[%s] %s\n", w.prefix, text)
}

// RunExecInRepos executes opts.Command across all selected repositories with bounded concurrency.
func RunExecInRepos(parentCtx context.Context, repos []workspace.Repository, opts ExecOptions) (ExecReport, error) {
	if len(opts.Command) == 0 || strings.TrimSpace(opts.Command[0]) == "" {
		return ExecReport{}, errors.New("expected command after '--', e.g. agent-repos exec [selectors...] -- <command> [args...]")
	}
	tasks := make([]RepoExecTask, len(repos))
	for i, r := range repos {
		task := RepoExecTask{Repo: r, Command: opts.Command}
		if r.IsLazyUncloned() {
			task.SkipReason = "lazy (not cloned)"
		} else if r.Missing {
			task.SkipReason = "missing checkout"
		}
		tasks[i] = task
	}
	return RunExecTasks(parentCtx, tasks, opts)
}

func wireExecCommandStreams(
	cmd *exec.Cmd,
	repoPath string,
	opts ExecOptions,
	streamMu *sync.Mutex,
	logWriter io.Writer,
) (*limitedBuffer, *limitedBuffer, func()) {
	stdout := &limitedBuffer{limit: MaxExecOutputBytes}
	stderr := &limitedBuffer{limit: MaxExecOutputBytes}
	outWriters := []io.Writer{stdout}
	errWriters := []io.Writer{stderr}
	if logWriter != nil {
		outWriters = append(outWriters, logWriter)
		errWriters = append(errWriters, logWriter)
	}
	var flush func()
	if opts.Stream {
		outDest := opts.StreamOut
		if outDest == nil {
			outDest = os.Stdout
		}
		errDest := opts.StreamErr
		if errDest == nil {
			errDest = outDest
		}
		outStream := &prefixLineWriter{mu: streamMu, out: outDest, prefix: repoPath}
		errStream := &prefixLineWriter{mu: streamMu, out: errDest, prefix: repoPath}
		outWriters = append(outWriters, outStream)
		errWriters = append(errWriters, errStream)
		flush = func() {
			outStream.Flush()
			errStream.Flush()
		}
	}
	cmd.Stdout = io.MultiWriter(outWriters...)
	cmd.Stderr = io.MultiWriter(errWriters...)
	return stdout, stderr, flush
}

func executeSingleRepoTask(
	workerCtx context.Context,
	idx int,
	task RepoExecTask,
	opts ExecOptions,
	env []string,
	streamMu *sync.Mutex,
	recorder *runstate.Recorder,
	prog *execProgress,
	cancel context.CancelFunc,
) ExecResult {
	r := task.Repo
	if skipRes, skipped := skippedRepoResult(workerCtx, idx, task, recorder); skipped {
		return skipRes
	}

	prog.StartRepo(r.Path)
	cmdStart := time.Now()
	var logWriter *runstate.SyncLogWriter
	var logFile string
	if recorder != nil {
		beforeHead, beforeDirty := runstate.RepoFingerprint(workerCtx, r.Dir)
		if lw, lp, lerr := recorder.OpenRepoLog(r.Path, formatRepoLogHeader(r.Path, task.Command, cmdStart)); lerr == nil {
			logWriter, logFile = lw, lp
		}
		_ = recorder.MarkRunning(idx, logFile, beforeHead, beforeDirty)
	}

	repoCtx := workerCtx
	var repoCancel context.CancelFunc
	if opts.Timeout > 0 {
		repoCtx, repoCancel = context.WithTimeout(workerCtx, opts.Timeout)
		defer repoCancel()
	}

	cmd := exec.CommandContext(repoCtx, task.Command[0], task.Command[1:]...) //nolint:gosec // executes user-requested command in repository
	cmd.Dir = r.Dir
	cmd.Env = env
	cmd.WaitDelay = time.Second
	var logOut io.Writer
	if logWriter != nil {
		logOut = logWriter
	}
	stdout, stderr, flushStreams := wireExecCommandStreams(cmd, r.Path, opts, streamMu, logOut)
	if flushStreams != nil {
		defer flushStreams()
	}

	err := cmd.Run()
	res := ExecResult{
		Path:       r.Path,
		Command:    append([]string(nil), task.Command...),
		DurationMs: time.Since(cmdStart).Milliseconds(),
		Stdout:     stdout.buf.String(),
		Stderr:     stderr.buf.String(),
		Truncated:  stdout.truncated || stderr.truncated,
		LogFile:    logFile,
	}
	classifyExecResult(workerCtx, repoCtx, opts, err, &res)

	finishRepoRecording(workerCtx, idx, r.Dir, res, logWriter, recorder, prog)
	if res.Status != runstate.StatusSucceeded && opts.FailFast {
		cancel()
	}
	return res
}

func skippedRepoResult(workerCtx context.Context, idx int, task RepoExecTask, recorder *runstate.Recorder) (ExecResult, bool) {
	r := task.Repo
	switch {
	case task.SkipReason != "":
		return ExecResult{Path: r.Path, Status: runstate.StatusSkipped, Error: task.SkipReason}, true
	case r.Missing:
		return ExecResult{Path: r.Path, Status: runstate.StatusSkipped, Error: hookReasonMissing}, true
	case len(task.Command) == 0 || strings.TrimSpace(task.Command[0]) == "":
		return ExecResult{Path: r.Path, Status: runstate.StatusSkipped, Error: "no command configured"}, true
	case workerCtx.Err() != nil:
		res := ExecResult{
			Path:     r.Path,
			Command:  append([]string(nil), task.Command...),
			Status:   runstate.StatusCanceled,
			ExitCode: -1,
			Error:    workerCtx.Err().Error(),
		}
		if recorder != nil {
			_ = recorder.MarkFinished(idx, runstate.RepoFinish{Status: res.Status, ExitCode: res.ExitCode, Error: res.Error})
		}
		return res, true
	default:
		return ExecResult{}, false
	}
}

func finishRepoRecording(
	workerCtx context.Context,
	idx int,
	repoDir string,
	res ExecResult,
	logWriter *runstate.SyncLogWriter,
	recorder *runstate.Recorder,
	prog *execProgress,
) {
	if logWriter != nil {
		_, _ = io.WriteString(logWriter, formatRepoLogFooter(res))
		_ = logWriter.Close()
	}
	if recorder != nil {
		var afterHead, afterDirty string
		if res.Status == runstate.StatusSucceeded {
			afterHead, afterDirty = runstate.RepoFingerprint(context.WithoutCancel(workerCtx), repoDir)
		}
		_ = recorder.MarkFinished(idx, runstate.RepoFinish{
			Status:      res.Status,
			ExitCode:    res.ExitCode,
			DurationMs:  res.DurationMs,
			LogFile:     res.LogFile,
			Error:       res.Error,
			Head:        afterHead,
			DirtyDigest: afterDirty,
		})
	}
	prog.FinishRepo(res.Path, res.Status, res.ExitCode, res.DurationMs)
	diag.Logger().Debug("exec_repo_done",
		slog.String("repo", res.Path),
		slog.String("status", res.Status),
		slog.Int("exit_code", res.ExitCode),
		slog.Int64("duration_ms", res.DurationMs),
		slog.String("log_file", res.LogFile),
	)
}

func classifyExecResult(workerCtx, repoCtx context.Context, opts ExecOptions, err error, res *ExecResult) {
	if err == nil {
		res.Status = runstate.StatusSucceeded
		res.ExitCode = 0
		return
	}
	switch {
	case errors.Is(repoCtx.Err(), context.DeadlineExceeded):
		res.Status = runstate.StatusTimedOut
		res.ExitCode = -1
		res.Error = fmt.Sprintf("command timed out after %s", opts.Timeout)
	case errors.Is(workerCtx.Err(), context.Canceled):
		res.Status = runstate.StatusCanceled
		res.ExitCode = -1
		res.Error = runstate.StatusCanceled
	default:
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			if slices.Contains(opts.AllowExit, res.ExitCode) {
				res.Status = runstate.StatusSucceeded
				return
			}
		} else {
			res.ExitCode = -1
		}
		res.Status = runstate.StatusFailed
		res.Error = err.Error()
	}
}

func fillUninvokedExecResults(results []ExecResult, tasks []RepoExecTask, recorder *runstate.Recorder) {
	for i := range results {
		if results[i].Path != "" {
			continue
		}
		task := tasks[i]
		r := task.Repo
		switch {
		case task.SkipReason != "":
			results[i] = ExecResult{Path: r.Path, Status: runstate.StatusSkipped, Error: task.SkipReason}
		case r.Missing:
			results[i] = ExecResult{Path: r.Path, Status: runstate.StatusSkipped, Error: "missing checkout"}
		default:
			results[i] = ExecResult{Path: r.Path, Command: append([]string(nil), task.Command...), Status: runstate.StatusCanceled, ExitCode: -1, Error: runstate.StatusCanceled}
			if recorder != nil {
				_ = recorder.MarkFinished(i, runstate.RepoFinish{Status: runstate.StatusCanceled, ExitCode: -1, Error: runstate.StatusCanceled})
			}
		}
	}
}

func summarizeExecReport(results []ExecResult, opts ExecOptions, prep preparedResume, limit int, startedAt time.Time, recorder *runstate.Recorder) ExecReport {
	if results == nil {
		results = []ExecResult{}
	}
	report := ExecReport{
		ResumedFrom: prep.resumedFrom,
		Script:      opts.Script,
		Command:     append([]string(nil), opts.Command...),
		Concurrency: limit,
		DurationMs:  time.Since(startedAt).Milliseconds(),
		Results:     results,
	}
	if recorder != nil {
		report.RunID = recorder.RunID()
		policy := opts.Retention
		if policy.Keep == 0 && policy.MaxAge == 0 {
			policy = runstate.RetentionPolicy{Keep: runstate.DefaultKeepRuns, MaxAge: runstate.DefaultMaxAge}
		}
		_, _ = recorder.Finalize(policy)
	}
	for _, res := range results {
		switch res.Status {
		case runstate.StatusSucceeded:
			report.Succeeded++
		case runstate.StatusSkipped:
			report.Skipped++
		case runstate.StatusFailed:
			report.Failed++
		case runstate.StatusCanceled:
			report.Canceled++
		case runstate.StatusTimedOut:
			report.TimedOut++
		}
	}
	report.Success = report.Failed == 0 && report.Canceled == 0 && report.TimedOut == 0
	return report
}

// RunExecTasks executes heterogeneous per-repository tasks under bounded concurrency.
func RunExecTasks(parentCtx context.Context, tasks []RepoExecTask, opts ExecOptions) (ExecReport, error) {
	if opts.Timeout < 0 {
		return ExecReport{}, errors.New("--timeout must be non-negative")
	}
	limit := opts.Concurrency
	if limit <= 0 {
		limit = gitx.DefaultExecConcurrency()
	}
	kind := opts.Kind
	if kind == "" {
		kind = "exec"
	}
	sig := runstate.ComputeSignature(kind, opts.Script, opts.Command, opts.AllowExit)
	tasks, prep, err := prepareResumeTasks(parentCtx, tasks, opts, kind, sig)
	if err != nil {
		return ExecReport{}, err
	}

	recorder := startRunRecorder(tasks, opts, kind, sig, limit, prep)
	prog := newExecProgress(ProgressOptions{
		Enabled:      opts.Progress && !opts.Stream,
		Writer:       opts.ProgressOut,
		Total:        countRunnableTasks(tasks),
		CommandLabel: execProgressLabel(opts),
	})
	defer prog.Finish()

	startedAt := time.Now()
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	var streamMu sync.Mutex
	env := gitx.CleanGitEnv()
	results, _ := gitx.RunBounded(ctx, len(tasks), limit, func(workerCtx context.Context, idx int) (ExecResult, error) {
		return executeSingleRepoTask(workerCtx, idx, tasks[idx], opts, env, &streamMu, recorder, prog, cancel), nil
	})
	prog.Finish()
	fillUninvokedExecResults(results, tasks, recorder)

	report := summarizeExecReport(results, opts, prep, limit, startedAt, recorder)
	if !report.Success {
		return report, fmt.Errorf("exec failed in %d/%d repositories (failed=%d, timed_out=%d, canceled=%d)",
			report.Failed+report.TimedOut+report.Canceled, len(report.Results)-report.Skipped,
			report.Failed, report.TimedOut, report.Canceled)
	}
	return report, nil
}

// RenderExecReport renders an ExecReport as JSON, grouped text, or a post-stream summary using default folding options.
func RenderExecReport(l i18n.Language, out io.Writer, report ExecReport, asJSON bool, streamed bool) error {
	return RenderExecReportWithOptions(l, out, report, asJSON, streamed, workspace.ListRenderOptions{})
}

// RenderExecReportWithOptions renders an ExecReport as JSON, grouped text, or a post-stream summary,
// folding skipped missing/other repositories into unified footer summaries unless expanded via opts.
func RenderExecReportWithOptions(l i18n.Language, out io.Writer, report ExecReport, asJSON bool, streamed bool, opts workspace.ListRenderOptions) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	var missingSkipped []string
	otherSkipped := map[string][]string{}
	var otherSkipOrder []string
	collectSkipped := func(res ExecResult) {
		reason := strings.TrimSpace(res.Error)
		if reason == hookReasonMissing {
			missingSkipped = append(missingSkipped, res.Path)
			return
		}
		if reason == "" {
			reason = l.T("common.skipped")
		}
		if _, exists := otherSkipped[reason]; !exists {
			otherSkipOrder = append(otherSkipOrder, reason)
		}
		otherSkipped[reason] = append(otherSkipped[reason], res.Path)
	}
	renderResult := func(res ExecResult) {
		if res.Status == hookStatusSkipped {
			collectSkipped(res)
			return
		}
		if !streamed {
			renderExecResultBlock(l, out, res)
			return
		}
		if res.Status != "failed" && res.Status != "timed_out" && res.Status != "canceled" {
			return
		}
		if res.LogFile != "" {
			fmt.Fprintf(out, "[%s] %s: %s (log: %s)\n", res.Path, res.Status, res.Error, res.LogFile)
		} else {
			fmt.Fprintf(out, "[%s] %s: %s\n", res.Path, res.Status, res.Error)
		}
	}
	for _, res := range report.Results {
		renderResult(res)
	}
	for _, reason := range otherSkipOrder {
		workspace.RenderFoldedSkipped(l, out, reason, otherSkipped[reason], opts)
	}
	workspace.RenderFoldedMissing(l, out, missingSkipped, opts)
	fmt.Fprintf(out, l.T("exec.summary"), report.Succeeded, report.Failed, report.TimedOut, report.Canceled, report.Skipped, report.Concurrency, report.DurationMs)
	if !report.Success && report.RunID != "" {
		fmt.Fprintf(out, l.T("exec.resume_hint"), report.RunID, report.RunID)
	}
	return nil
}

func renderExecResultBlock(l i18n.Language, out io.Writer, res ExecResult) {
	header := fmt.Sprintf("==> %s (%s", res.Path, res.Status)
	if res.Status == "failed" || (res.Status == "succeeded" && res.ExitCode != 0) {
		header += fmt.Sprintf(", exit %d", res.ExitCode)
	}
	header += fmt.Sprintf(", %dms)", res.DurationMs)
	fmt.Fprintln(out, header)
	if res.Stdout != "" {
		fmt.Fprint(out, res.Stdout)
		if !strings.HasSuffix(res.Stdout, "\n") {
			fmt.Fprintln(out)
		}
	}
	if res.Stderr != "" {
		fmt.Fprint(out, res.Stderr)
		if !strings.HasSuffix(res.Stderr, "\n") {
			fmt.Fprintln(out)
		}
	}
	if res.Truncated {
		if res.LogFile != "" {
			fmt.Fprintf(out, "%s (%s)\n", l.T("exec.output_truncated"), res.LogFile)
		} else {
			fmt.Fprintln(out, l.T("exec.output_truncated"))
		}
	}
	if res.Error != "" && res.Stderr == "" && res.Status != "succeeded" {
		fmt.Fprintln(out, res.Error)
	}
	if res.Status != "succeeded" && res.LogFile != "" {
		fmt.Fprintf(out, l.T("exec.log_file_hint"), res.LogFile)
	}
}
