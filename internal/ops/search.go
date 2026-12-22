package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/i18n"
	"github.com/mudssky/agent-repos/internal/workspace"
)

const searchStatusCanceled = "canceled"

// SearchOptions configures concurrent multi-repo ripgrep execution.
type SearchOptions struct {
	Args        []string
	AllRepos    []workspace.Repository // Full workspace repo list used to exclude nested child repos from parent searches
	Concurrency int
	Timeout     time.Duration
	FilesOnly   bool
	IgnoreCase  bool
	OnResult    func(SearchResult) // Optional thread-safe callback invoked as each repository finishes searching
}

// SearchResult records the ripgrep outcome for one repository.
type SearchResult struct {
	Path       string `json:"path"`
	Status     string `json:"status"` // matched, no_match, skipped, failed, timed_out, canceled
	ExitCode   int    `json:"exitCode"`
	MatchLines int    `json:"matchLines,omitempty"`
	DurationMs int64  `json:"durationMs"`
	Stdout     string `json:"stdout,omitempty"`
	Stderr     string `json:"stderr,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
	Error      string `json:"error,omitempty"`
}

// SearchReport aggregates per-repository ripgrep results.
type SearchReport struct {
	Args        []string       `json:"args"`
	Concurrency int            `json:"concurrency"`
	Success     bool           `json:"success"`
	Matched     int            `json:"matched"`
	NoMatch     int            `json:"noMatch"`
	Skipped     int            `json:"skipped"`
	Failed      int            `json:"failed"`
	TimedOut    int            `json:"timedOut"`
	Canceled    int            `json:"canceled"`
	DurationMs  int64          `json:"durationMs"`
	Results     []SearchResult `json:"results"`
}

// directChildExcludes returns relative directory prefixes of repositories nested directly under repoPath.
// Excluding nested child repos prevents duplicate hits when a parent repo uses `.ignore` to allow traversal.
func directChildExcludes(repoPath string, allRepos []workspace.Repository) []string {
	var rels []string
	for _, other := range allRepos {
		if other.Path == repoPath || other.Path == "." || (other.Kind == "linked" && !other.LinkMounted) {
			continue
		}
		var rel string
		if repoPath == "." {
			rel = other.Path
		} else if after, ok := strings.CutPrefix(other.Path, repoPath+"/"); ok {
			rel = after
		} else {
			continue
		}
		rels = append(rels, rel)
	}
	if len(rels) <= 1 {
		return rels
	}
	slices.Sort(rels)
	var direct []string
	for _, rel := range rels {
		nested := false
		for _, prev := range direct {
			if strings.HasPrefix(rel, prev+"/") {
				nested = true
				break
			}
		}
		if !nested {
			direct = append(direct, rel)
		}
	}
	return direct
}

func hasAnyFlag(args []string, names ...string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		if slices.Contains(names, a) {
			return true
		}
	}
	return false
}

func buildRipgrepArgs(opts SearchOptions, childExcludes []string) []string {
	args := []string{"--color=never"}
	if opts.FilesOnly && !hasAnyFlag(opts.Args, "-l", "--files-with-matches") {
		args = append(args, "-l")
	}
	if opts.IgnoreCase && !hasAnyFlag(opts.Args, "-i", "--ignore-case", "-s", "--case-sensitive", "-S", "--smart-case") {
		args = append(args, "-i")
	}
	if !opts.FilesOnly && !hasAnyFlag(opts.Args, "-l", "--files-with-matches", "--files-without-match", "-c", "--count", "--count-matches", "--json", "--vimgrep") {
		args = append(args, "-n", "--with-filename")
	}
	for _, rel := range childExcludes {
		args = append(args, "--glob", "!"+rel+"/**")
	}
	args = append(args, opts.Args...)
	return args
}

func classifySearchErr(repoCtx, workerCtx context.Context, runErr error, timeout time.Duration, res *SearchResult) {
	switch {
	case errors.Is(repoCtx.Err(), context.DeadlineExceeded):
		res.Status = "timed_out"
		res.ExitCode = -1
		res.Error = fmt.Sprintf("search timed out after %s", timeout)
	case errors.Is(workerCtx.Err(), context.Canceled):
		res.Status = searchStatusCanceled
		res.ExitCode = -1
		res.Error = searchStatusCanceled
	default:
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 {
			res.Status = "no_match"
			res.ExitCode = 1
			return
		}
		res.Status = "failed"
		if errors.As(runErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
		res.Error = runErr.Error()
	}
}

func searchSingleRepo(workerCtx context.Context, r workspace.Repository, allRepos []workspace.Repository, rgBin string, env []string, opts SearchOptions) SearchResult {
	if r.IsLazyUncloned() {
		return SearchResult{Path: r.Path, Status: hookStatusSkipped, Error: "lazy (not cloned)"}
	}
	if r.Missing {
		return SearchResult{Path: r.Path, Status: hookStatusSkipped, Error: hookReasonMissing}
	}
	if workerCtx.Err() != nil {
		return SearchResult{Path: r.Path, Status: searchStatusCanceled, ExitCode: -1, Error: workerCtx.Err().Error()}
	}

	repoCtx := workerCtx
	if opts.Timeout > 0 {
		var repoCancel context.CancelFunc
		repoCtx, repoCancel = context.WithTimeout(workerCtx, opts.Timeout)
		defer repoCancel()
	}

	rgArgs := buildRipgrepArgs(opts, directChildExcludes(r.Path, allRepos))
	cmdStart := time.Now()
	cmd := exec.CommandContext(repoCtx, rgBin, rgArgs...)
	cmd.Dir = r.Dir
	cmd.Env = env
	cmd.WaitDelay = time.Second
	stdout := &limitedBuffer{limit: MaxExecOutputBytes}
	stderr := &limitedBuffer{limit: MaxExecOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	runErr := cmd.Run()
	outStr := stdout.buf.String()
	res := SearchResult{
		Path:       r.Path,
		DurationMs: time.Since(cmdStart).Milliseconds(),
		Stdout:     outStr,
		Stderr:     stderr.buf.String(),
		Truncated:  stdout.truncated || stderr.truncated,
	}
	if runErr == nil {
		res.Status = "matched"
		res.ExitCode = 0
		if trimmed := strings.TrimSuffix(outStr, "\n"); trimmed != "" {
			res.MatchLines = strings.Count(trimmed, "\n") + 1
		}
		return res
	}
	classifySearchErr(repoCtx, workerCtx, runErr, opts.Timeout, &res)
	return res
}

// RunSearchInRepos runs ripgrep concurrently across selected repositories.
// Unlike generic exec, ripgrep exit code 1 is classified as "no_match" rather than a failure.
func RunSearchInRepos(parentCtx context.Context, repos []workspace.Repository, opts SearchOptions) (SearchReport, error) {
	if len(opts.Args) == 0 {
		return SearchReport{}, errors.New("expected search pattern or ripgrep arguments, e.g. agent-repos search [selectors...] -- <pattern>")
	}
	if opts.Timeout < 0 {
		return SearchReport{}, errors.New("--timeout must be non-negative")
	}
	rgBin, err := exec.LookPath("rg")
	if err != nil {
		return SearchReport{}, errors.New("ripgrep (rg) is not installed on PATH; install ripgrep to use 'agent-repos search'")
	}

	limit := opts.Concurrency
	if limit <= 0 {
		limit = gitx.DefaultLocalConcurrency()
	}
	allRepos := opts.AllRepos
	if len(allRepos) == 0 {
		allRepos = repos
	}

	startedAt := time.Now()
	env := gitx.CleanGitEnv()
	results, _ := gitx.RunBounded(parentCtx, len(repos), limit, func(workerCtx context.Context, idx int) (SearchResult, error) {
		res := searchSingleRepo(workerCtx, repos[idx], allRepos, rgBin, env, opts)
		if opts.OnResult != nil {
			opts.OnResult(res)
		}
		return res, nil
	})

	if results == nil {
		results = []SearchResult{}
	}
	rep := SearchReport{
		Args:        append([]string(nil), opts.Args...),
		Concurrency: limit,
		DurationMs:  time.Since(startedAt).Milliseconds(),
		Results:     results,
	}
	for _, res := range results {
		switch res.Status {
		case "matched":
			rep.Matched++
		case "no_match":
			rep.NoMatch++
		case hookStatusSkipped:
			rep.Skipped++
		case "failed":
			rep.Failed++
		case "timed_out":
			rep.TimedOut++
		case searchStatusCanceled:
			rep.Canceled++
		}
	}
	rep.Success = rep.Failed == 0 && rep.TimedOut == 0 && rep.Canceled == 0
	if !rep.Success {
		return rep, fmt.Errorf("search failed in %d/%d repositories (failed=%d, timed_out=%d, canceled=%d)",
			rep.Failed+rep.TimedOut+rep.Canceled, len(results)-rep.Skipped,
			rep.Failed, rep.TimedOut, rep.Canceled)
	}
	return rep, nil
}

// RenderSearchReport renders a SearchReport as JSON or concise grouped text showing only matched/failed repos.
func RenderSearchReport(l i18n.Language, out io.Writer, rep SearchReport, asJSON, verbose bool) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	for _, res := range rep.Results {
		if res.Status == "no_match" {
			continue
		}
		if res.Status == hookStatusSkipped {
			if verbose {
				fmt.Fprintf(out, "==> %s (%s: %s)\n", res.Path, l.T("common.skipped"), res.Error)
			}
			continue
		}
		if res.Status == "matched" {
			fmt.Fprintf(out, "==> %s (%d)\n", res.Path, res.MatchLines)
			if res.Stdout != "" {
				fmt.Fprint(out, res.Stdout)
				if !strings.HasSuffix(res.Stdout, "\n") {
					fmt.Fprintln(out)
				}
			}
			if res.Truncated {
				fmt.Fprintln(out, l.T("exec.output_truncated"))
			}
			continue
		}
		fmt.Fprintf(out, "==> %s (%s, exit %d)\n", res.Path, res.Status, res.ExitCode)
		if res.Stderr != "" {
			fmt.Fprint(out, res.Stderr)
			if !strings.HasSuffix(res.Stderr, "\n") {
				fmt.Fprintln(out)
			}
		} else if res.Error != "" {
			fmt.Fprintln(out, res.Error)
		}
	}
	if rep.Matched == 0 && rep.Failed == 0 && rep.TimedOut == 0 && rep.Canceled == 0 {
		fmt.Fprintf(out, l.T("search.no_matches"), rep.NoMatch, rep.Skipped, rep.DurationMs)
		return nil
	}
	fmt.Fprintf(out, l.T("search.summary"), rep.Matched, rep.NoMatch, rep.Skipped, rep.Failed+rep.TimedOut+rep.Canceled, rep.DurationMs)
	return nil
}
