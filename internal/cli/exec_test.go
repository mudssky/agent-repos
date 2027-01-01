package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestExecMultiRepoGroupedOutputAndMissingSkip(t *testing.T) {
	d := setup(t)
	root := seed(t, d, "root")
	a := seed(t, d, "a")
	b := seed(t, d, "b")
	missing := seed(t, d, "missing")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/a: {url: %q, branch: main}
  apps/b: {url: %q, branch: main}
groups:
  work: ["apps/*"]
`, a, b))
	run(t, root, "init")
	// Add a third missing checkout after init to verify skipped reporting.
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/a: {url: %q, branch: main}
  apps/b: {url: %q, branch: main}
  apps/missing: {url: %q, branch: main}
groups:
  work: ["apps/*"]
`, a, b, missing))

	// Poison ambient GIT_DIR to verify exec strips it so git runs inside each repo.
	t.Setenv("GIT_DIR", filepath.Join(d, "nonexistent.git"))

	out := run(t, root, "--lang", "en", "exec", "@work", "--", "git", "rev-parse", "--show-toplevel")
	idxA := strings.Index(out, "==> apps/a (succeeded")
	idxB := strings.Index(out, "==> apps/b (succeeded")
	idxM := strings.Index(out, "1 uncloned repo(s) ignored")
	if idxA < 0 || idxB < 0 || idxM < 0 || (idxA >= idxB || idxB >= idxM) {
		t.Fatalf("expected deterministic grouped output with folded missing footer, got:\n%s", out)
	}
	if strings.Contains(out, "==> apps/missing") {
		t.Fatalf("default exec should fold missing checkout instead of printing an inline block:\n%s", out)
	}
	verboseOut := run(t, root, "--lang", "en", "exec", "-v", "@work", "--", "git", "rev-parse", "--show-toplevel")
	if !strings.Contains(verboseOut, "apps/missing") {
		t.Fatalf("exec -v should expand folded missing repo path, got:\n%s", verboseOut)
	}
	if !strings.Contains(out, filepath.Join(root, "apps", "a")) || !strings.Contains(out, filepath.Join(root, "apps", "b")) {
		t.Fatalf("exec did not isolate GIT_DIR per repo:\n%s", out)
	}

	// JSON mode returns structured report with conservative default concurrency.
	raw := run(t, root, "exec", "--exact", ".", "apps/a", "--json", "--", "sh", "-c", "pwd")
	var rep ops.ExecReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("unmarshal ops.ExecReport: %v\n%s", err, raw)
	}
	if !rep.Success || rep.Succeeded != 2 || rep.Skipped != 0 || rep.Concurrency != gitx.DefaultExecConcurrency() || len(rep.Results) != 2 {
		t.Fatalf("unexpected ops.ExecReport: %+v", rep)
	}
	if rep.Results[0].Path != "." || rep.Results[1].Path != "apps/a" {
		t.Fatalf("unexpected repo order: %+v", rep.Results)
	}

	// Missing '--' must fail with clear guidance.
	if _, err := runWithErr(root, "exec", "apps/a"); err == nil || !strings.Contains(err.Error(), "--") {
		t.Fatalf("expected '--' usage error, got %v", err)
	}
}

func TestExecPartialFailureTimeoutAndFailFast(t *testing.T) {
	t.Parallel()
	d := setup(t)
	root := seed(t, d, "root")
	a := seed(t, d, "a")
	b := seed(t, d, "b")
	c := seed(t, d, "c")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/a: {url: %q, branch: main}
  apps/b: {url: %q, branch: main}
  apps/c: {url: %q, branch: main}
`, a, b, c))
	run(t, root, "init")
	write(t, filepath.Join(root, "apps", "b"), "fail.flag", "1")

	// Partial failure without --fail-fast runs all repos, exits non-zero, and preserves all results in JSON.
	out, err := runWithErr(root, "exec", "apps", "--json", "--concurrency", "2", "--", "sh", "-c", "if [ -f fail.flag ]; then echo boom >&2; exit 7; fi; echo ok")
	if err == nil || !workspace.IsReportedError(err) {
		t.Fatalf("expected reportedError on partial failure, got %T %v\n%s", err, err, out)
	}
	var rep ops.ExecReport
	if uerr := json.Unmarshal([]byte(out), &rep); uerr != nil {
		t.Fatalf("unmarshal partial ops.ExecReport: %v\n%s", uerr, out)
	}
	if rep.Success || rep.Succeeded != 2 || rep.Failed != 1 || rep.Concurrency != 2 {
		t.Fatalf("unexpected partial failure summary: %+v", rep)
	}
	if rep.Results[1].Path != "apps/b" || rep.Results[1].Status != "failed" || rep.Results[1].ExitCode != 7 || !strings.Contains(rep.Results[1].Stderr, "boom") {
		t.Fatalf("unexpected failed repo result: %+v", rep.Results[1])
	}

	// Per-repo timeout marks timed_out and cancels command.
	outTimeout, errTimeout := runWithErr(root, "exec", "--exact", "apps/a", "--json", "--timeout", "150ms", "--", "sleep", "5")
	if errTimeout == nil {
		t.Fatalf("expected timeout error, got nil\n%s", outTimeout)
	}
	var repTimeout ops.ExecReport
	if uerr := json.Unmarshal([]byte(outTimeout), &repTimeout); uerr != nil {
		t.Fatalf("unmarshal timeout report: %v\n%s", uerr, outTimeout)
	}
	if repTimeout.TimedOut != 1 || repTimeout.Results[0].Status != "timed_out" {
		t.Fatalf("expected timed_out status: %+v", repTimeout)
	}

	// --fail-fast with concurrency=1 cancels remaining repositories after the first failure.
	write(t, filepath.Join(root, "apps", "a"), "fail.flag", "1")
	outFF, errFF := runWithErr(root, "exec", "apps", "--json", "--concurrency", "1", "--fail-fast", "--", "sh", "-c", "if [ -f fail.flag ]; then exit 3; fi; echo should-not-run")
	if errFF == nil {
		t.Fatalf("expected fail-fast error, got nil\n%s", outFF)
	}
	var repFF ops.ExecReport
	if uerr := json.Unmarshal([]byte(outFF), &repFF); uerr != nil {
		t.Fatalf("unmarshal fail-fast report: %v\n%s", uerr, outFF)
	}
	if repFF.Failed != 1 || repFF.Canceled != 2 || repFF.Results[0].Status != "failed" || repFF.Results[1].Status != "canceled" || repFF.Results[2].Status != "canceled" {
		t.Fatalf("unexpected fail-fast results: %+v", repFF)
	}
}

func TestExecOutputTruncationAndSafeLimit(t *testing.T) {
	t.Parallel()
	d := setup(t)
	root := seed(t, d, "root")
	// Verify large output is truncated safely rather than growing unbounded.
	out := run(t, root, "exec", "--exact", ".", "--json", "--", "sh", "-c", "head -c 100000 /dev/zero | tr '\\0' 'x'")
	var rep ops.ExecReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Success || len(rep.Results) != 1 || !rep.Results[0].Truncated || len(rep.Results[0].Stdout) != ops.MaxExecOutputBytes {
		t.Fatalf("expected truncated output of %d bytes, got truncated=%v len=%d", ops.MaxExecOutputBytes, rep.Results[0].Truncated, len(rep.Results[0].Stdout))
	}
	// Verify DefaultExecConcurrency stays conservative.
	if got := gitx.DefaultExecConcurrency(); got < 1 || got > 4 {
		t.Fatalf("DefaultExecConcurrency out of bounds: %d", got)
	}
	_ = os.DevNull
}
