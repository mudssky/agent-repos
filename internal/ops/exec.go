package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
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
	Command     []string
	Concurrency int
	Timeout     time.Duration
	FailFast    bool
	Stream      bool
	StreamOut   io.Writer
	StreamErr   io.Writer
	AllowExit   []int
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
	Error      string   `json:"error,omitempty"`
}

// ExecReport aggregates per-repository ExecResults.
type ExecReport struct {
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

// RunExecTasks executes heterogeneous per-repository tasks under bounded concurrency.
func RunExecTasks(parentCtx context.Context, tasks []RepoExecTask, opts ExecOptions) (ExecReport, error) {
	if opts.Timeout < 0 {
		return ExecReport{}, errors.New("--timeout must be non-negative")
	}
	limit := opts.Concurrency
	if limit <= 0 {
		limit = gitx.DefaultExecConcurrency()
	}

	startedAt := time.Now()
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	var streamMu sync.Mutex
	env := gitx.CleanGitEnv()
	results, _ := gitx.RunBounded(ctx, len(tasks), limit, func(workerCtx context.Context, idx int) (ExecResult, error) {
		task := tasks[idx]
		r := task.Repo
		if task.SkipReason != "" {
			return ExecResult{
				Path:   r.Path,
				Status: "skipped",
				Error:  task.SkipReason,
			}, nil
		}
		if r.Missing {
			return ExecResult{
				Path:   r.Path,
				Status: "skipped",
				Error:  "missing checkout",
			}, nil
		}
		if len(task.Command) == 0 || strings.TrimSpace(task.Command[0]) == "" {
			return ExecResult{
				Path:   r.Path,
				Status: "skipped",
				Error:  "no command configured",
			}, nil
		}
		if workerCtx.Err() != nil {
			return ExecResult{
				Path:     r.Path,
				Command:  append([]string(nil), task.Command...),
				Status:   "canceled",
				ExitCode: -1,
				Error:    workerCtx.Err().Error(),
			}, nil
		}

		repoCtx := workerCtx
		var repoCancel context.CancelFunc
		if opts.Timeout > 0 {
			repoCtx, repoCancel = context.WithTimeout(workerCtx, opts.Timeout)
			defer repoCancel()
		}

		cmdStart := time.Now()
		cmd := exec.CommandContext(repoCtx, task.Command[0], task.Command[1:]...)
		cmd.Dir = r.Dir
		cmd.Env = env
		cmd.WaitDelay = time.Second
		stdout := &limitedBuffer{limit: MaxExecOutputBytes}
		stderr := &limitedBuffer{limit: MaxExecOutputBytes}
		if opts.Stream {
			outDest := opts.StreamOut
			if outDest == nil {
				outDest = os.Stdout
			}
			errDest := opts.StreamErr
			if errDest == nil {
				errDest = outDest
			}
			outStream := &prefixLineWriter{mu: &streamMu, out: outDest, prefix: r.Path}
			errStream := &prefixLineWriter{mu: &streamMu, out: errDest, prefix: r.Path}
			cmd.Stdout = io.MultiWriter(stdout, outStream)
			cmd.Stderr = io.MultiWriter(stderr, errStream)
			defer outStream.Flush()
			defer errStream.Flush()
		} else {
			cmd.Stdout = stdout
			cmd.Stderr = stderr
		}

		err := cmd.Run()
		dur := time.Since(cmdStart).Milliseconds()
		res := ExecResult{
			Path:       r.Path,
			Command:    append([]string(nil), task.Command...),
			DurationMs: dur,
			Stdout:     stdout.buf.String(),
			Stderr:     stderr.buf.String(),
			Truncated:  stdout.truncated || stderr.truncated,
		}
		if err == nil {
			res.Status = "succeeded"
			res.ExitCode = 0
			return res, nil
		}

		switch {
		case errors.Is(repoCtx.Err(), context.DeadlineExceeded):
			res.Status = "timed_out"
			res.ExitCode = -1
			res.Error = fmt.Sprintf("command timed out after %s", opts.Timeout)
		case errors.Is(workerCtx.Err(), context.Canceled):
			res.Status = "canceled"
			res.ExitCode = -1
			res.Error = "canceled"
		default:
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				res.ExitCode = exitErr.ExitCode()
				if slices.Contains(opts.AllowExit, res.ExitCode) {
					res.Status = "succeeded"
					return res, nil
				}
			} else {
				res.ExitCode = -1
			}
			res.Status = "failed"
			res.Error = err.Error()
		}
		if opts.FailFast {
			cancel()
		}
		return res, nil
	})

	// Fill any slot skipped by RunBounded when workerCtx was already canceled before invocation.
	for i := range results {
		if results[i].Path == "" {
			task := tasks[i]
			r := task.Repo
			if task.SkipReason != "" {
				results[i] = ExecResult{Path: r.Path, Status: "skipped", Error: task.SkipReason}
			} else if r.Missing {
				results[i] = ExecResult{Path: r.Path, Status: "skipped", Error: "missing checkout"}
			} else {
				results[i] = ExecResult{Path: r.Path, Command: append([]string(nil), task.Command...), Status: "canceled", ExitCode: -1, Error: "canceled"}
			}
		}
	}

	if results == nil {
		results = []ExecResult{}
	}
	report := ExecReport{
		Command:     append([]string(nil), opts.Command...),
		Concurrency: limit,
		DurationMs:  time.Since(startedAt).Milliseconds(),
		Results:     results,
	}
	for _, res := range results {
		switch res.Status {
		case "succeeded":
			report.Succeeded++
		case "skipped":
			report.Skipped++
		case "failed":
			report.Failed++
		case "canceled":
			report.Canceled++
		case "timed_out":
			report.TimedOut++
		}
	}
	report.Success = report.Failed == 0 && report.Canceled == 0 && report.TimedOut == 0
	if !report.Success {
		return report, fmt.Errorf("exec failed in %d/%d repositories (failed=%d, timed_out=%d, canceled=%d)",
			report.Failed+report.TimedOut+report.Canceled, len(results)-report.Skipped,
			report.Failed, report.TimedOut, report.Canceled)
	}
	return report, nil
}

// RenderExecReport renders an ExecReport as JSON, grouped text, or a post-stream summary.
func RenderExecReport(l i18n.Language, out io.Writer, report ExecReport, asJSON bool, streamed bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	if !streamed {
		for _, res := range report.Results {
			if res.Status == "skipped" {
				fmt.Fprintf(out, "==> %s (%s: %s)\n", res.Path, l.T("common.skipped"), res.Error)
				continue
			}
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
				fmt.Fprintln(out, l.T("exec.output_truncated"))
			}
			if res.Error != "" && res.Stderr == "" && res.Status != "succeeded" {
				fmt.Fprintln(out, res.Error)
			}
		}
	} else {
		for _, res := range report.Results {
			if res.Status == "failed" || res.Status == "timed_out" || res.Status == "canceled" {
				fmt.Fprintf(out, "[%s] %s: %s\n", res.Path, res.Status, res.Error)
			}
		}
	}
	fmt.Fprintf(out, l.T("exec.summary"), report.Succeeded, report.Failed, report.TimedOut, report.Canceled, report.Skipped, report.Concurrency, report.DurationMs)
	return nil
}
