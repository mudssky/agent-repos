package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	defaultExecTimeout = 5 * time.Minute
	maxExecOutputBytes = 64 * 1024
)

type execOptions struct {
	Command     []string
	Concurrency int
	Timeout     time.Duration
	FailFast    bool
}

type execResult struct {
	Path       string `json:"path"`
	Status     string `json:"status"` // succeeded, failed, skipped, canceled, timed_out
	ExitCode   int    `json:"exitCode"`
	DurationMs int64  `json:"durationMs"`
	Stdout     string `json:"stdout,omitempty"`
	Stderr     string `json:"stderr,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	Error      string `json:"error,omitempty"`
}

type execReport struct {
	Command     []string     `json:"command"`
	Concurrency int          `json:"concurrency"`
	Success     bool         `json:"success"`
	Succeeded   int          `json:"succeeded"`
	Failed      int          `json:"failed"`
	Skipped     int          `json:"skipped"`
	Canceled    int          `json:"canceled"`
	TimedOut    int          `json:"timedOut"`
	DurationMs  int64        `json:"durationMs"`
	Results     []execResult `json:"results"`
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

func cleanGitEnv() []string {
	var env []string
	for _, v := range os.Environ() {
		k, _, _ := strings.Cut(v, "=")
		switch strings.ToUpper(k) {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_PREFIX", "GIT_OBJECT_DIRECTORY":
			continue
		}
		env = append(env, v)
	}
	return env
}

func runExecInRepos(parentCtx context.Context, repos []repository, opts execOptions) (execReport, error) {
	if len(opts.Command) == 0 || strings.TrimSpace(opts.Command[0]) == "" {
		return execReport{}, errors.New("expected command after '--', e.g. agent-repos exec [selectors...] -- <command> [args...]")
	}
	if opts.Timeout < 0 {
		return execReport{}, errors.New("--timeout must be non-negative")
	}
	limit := opts.Concurrency
	if limit <= 0 {
		limit = defaultExecConcurrency()
	}

	startedAt := time.Now()
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	env := cleanGitEnv()
	results, _ := runBounded(ctx, len(repos), limit, func(workerCtx context.Context, idx int) (execResult, error) {
		r := repos[idx]
		if r.Missing {
			return execResult{
				Path:   r.Path,
				Status: "skipped",
				Error:  "missing checkout",
			}, nil
		}
		if workerCtx.Err() != nil {
			return execResult{
				Path:     r.Path,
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
		cmd := exec.CommandContext(repoCtx, opts.Command[0], opts.Command[1:]...)
		cmd.Dir = r.dir
		cmd.Env = env
		cmd.WaitDelay = time.Second
		stdout := &limitedBuffer{limit: maxExecOutputBytes}
		stderr := &limitedBuffer{limit: maxExecOutputBytes}
		cmd.Stdout = stdout
		cmd.Stderr = stderr

		err := cmd.Run()
		dur := time.Since(cmdStart).Milliseconds()
		res := execResult{
			Path:       r.Path,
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
			res.Status = "failed"
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				res.ExitCode = exitErr.ExitCode()
			} else {
				res.ExitCode = -1
			}
			res.Error = err.Error()
		}
		if opts.FailFast {
			cancel()
		}
		return res, nil
	})

	// Fill any slot skipped by runBounded when workerCtx was already canceled before invocation.
	for i := range results {
		if results[i].Path == "" {
			r := repos[i]
			if r.Missing {
				results[i] = execResult{Path: r.Path, Status: "skipped", Error: "missing checkout"}
			} else {
				results[i] = execResult{Path: r.Path, Status: "canceled", ExitCode: -1, Error: "canceled"}
			}
		}
	}

	report := execReport{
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

func (l language) renderExecReport(out io.Writer, report execReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	for _, res := range report.Results {
		if res.Status == "skipped" {
			fmt.Fprintf(out, "==> %s (%s: %s)\n", res.Path, l.text("skipped", "跳过"), res.Error)
			continue
		}
		header := fmt.Sprintf("==> %s (%s", res.Path, res.Status)
		if res.Status == "failed" {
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
			fmt.Fprintln(out, l.text("[output truncated]", "[输出已截断]"))
		}
		if res.Error != "" && res.Stderr == "" && res.Status != "succeeded" {
			fmt.Fprintln(out, res.Error)
		}
	}
	fmt.Fprintf(out, l.text(
		"Summary: %d succeeded, %d failed, %d timed_out, %d canceled, %d skipped (concurrency=%d, %dms)\n",
		"汇总：%d 成功，%d 失败，%d 超时，%d 取消，%d 跳过（并发=%d，%dms）\n",
	), report.Succeeded, report.Failed, report.TimedOut, report.Canceled, report.Skipped, report.Concurrency, report.DurationMs)
	return nil
}
