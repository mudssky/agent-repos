package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/runstate"
)

func TestExecResumeDirtyDriftRetryFailedAndLogs(t *testing.T) {
	d := setupIsolated(t)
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

	// External state files outside the Git worktrees so test instrumentation doesn't dirty repos.
	trackFile := filepath.Join(d, "executed.log")
	failB := filepath.Join(d, "fail-b")
	write(t, d, "fail-b", "1")

	// Script emits > 64 KiB in apps/a to prove persisted job logs are untruncated,
	// and fails in apps/b while fail-b exists.
	script := fmt.Sprintf(`
name=$(basename "$PWD")
echo "$name" >> %q
if [ "$name" = "a" ]; then
  awk 'BEGIN{for(i=0;i<2000;i++) printf "line-%%04d-0123456789012345678901234567890123456789\n", i}'
fi
if [ "$name" = "b" ] && [ -f %q ]; then
  echo "b-failure-marker" >&2
  exit 9
fi
echo "ok-$name"
`, trackFile, failB)

	// 1. Initial run: a and c succeed, b fails.
	raw1, err1 := runWithErr(root, "exec", "apps", "--json", "-j", "1", "--", "sh", "-c", script)
	if err1 == nil {
		t.Fatalf("expected initial run to fail, got nil\n%s", raw1)
	}
	var rep1 ops.ExecReport
	if uerr := json.Unmarshal([]byte(raw1), &rep1); uerr != nil {
		t.Fatalf("unmarshal rep1: %v\n%s", uerr, raw1)
	}
	if rep1.RunID == "" || rep1.Succeeded != 2 || rep1.Failed != 1 {
		t.Fatalf("unexpected rep1: %+v", rep1)
	}
	if !rep1.Results[0].Truncated || rep1.Results[0].LogFile == "" {
		t.Fatalf("expected truncated in-memory output with full logFile for apps/a: %+v", rep1.Results[0])
	}
	fullLogA, err := os.ReadFile(rep1.Results[0].LogFile)
	if err != nil {
		t.Fatalf("read full log for apps/a: %v", err)
	}
	if len(fullLogA) <= ops.MaxExecOutputBytes || !strings.Contains(string(fullLogA), "line-1999-") {
		t.Fatalf("expected untruncated >64KiB log file, got %d bytes", len(fullLogA))
	}

	// 2. Command signature mismatch must be rejected on --resume.
	if _, err := runWithErr(root, "exec", "apps", "--resume", "--", "echo", "different"); err == nil || !strings.Contains(err.Error(), "command mismatch") {
		t.Fatalf("expected command mismatch error, got %v", err)
	}

	// 3. Fix b, clear tracker, and --resume: only b should execute (a and c skipped as already succeeded).
	_ = os.Remove(failB)
	_ = os.WriteFile(trackFile, nil, 0o600)
	raw2 := run(t, root, "exec", "apps", "--json", "-j", "1", "--resume", "--", "sh", "-c", script)
	var rep2 ops.ExecReport
	if uerr := json.Unmarshal([]byte(raw2), &rep2); uerr != nil {
		t.Fatalf("unmarshal rep2: %v\n%s", uerr, raw2)
	}
	if !rep2.Success || rep2.ResumedFrom != rep1.RunID || rep2.Succeeded != 1 || rep2.Skipped != 2 {
		t.Fatalf("unexpected rep2: %+v", rep2)
	}
	ran2, _ := os.ReadFile(trackFile)
	if strings.TrimSpace(string(ran2)) != "b" {
		t.Fatalf("expected only 'b' to run on --resume, got %q", string(ran2))
	}

	// 4. Modify apps/a (making it dirty) and --resume=<run1>: apps/a MUST re-run by default!
	write(t, filepath.Join(root, "apps", "a"), "changed.txt", "new-code\n")
	_ = os.WriteFile(trackFile, nil, 0o600)
	raw3 := run(t, root, "exec", "apps", "--json", "-j", "1", "--resume="+rep1.RunID, "--", "sh", "-c", script)
	var rep3 ops.ExecReport
	if uerr := json.Unmarshal([]byte(raw3), &rep3); uerr != nil {
		t.Fatalf("unmarshal rep3: %v\n%s", uerr, raw3)
	}
	if !rep3.Success || rep3.Succeeded != 2 || rep3.Skipped != 1 {
		t.Fatalf("expected dirty apps/a + failed apps/b to re-run (2 succeeded, 1 skipped), got %+v", rep3)
	}
	ran3, _ := os.ReadFile(trackFile)
	if !strings.Contains(string(ran3), "a") || !strings.Contains(string(ran3), "b") || strings.Contains(string(ran3), "c") {
		t.Fatalf("expected a and b to run (c skipped), got %q", string(ran3))
	}

	// 5. With --no-verify-dirty against rep1, dirty apps/a is strictly skipped.
	_ = os.WriteFile(trackFile, nil, 0o600)
	raw4 := run(t, root, "exec", "apps", "--json", "-j", "1", "--resume="+rep1.RunID, "--no-verify-dirty", "--", "sh", "-c", script)
	var rep4 ops.ExecReport
	if uerr := json.Unmarshal([]byte(raw4), &rep4); uerr != nil {
		t.Fatalf("unmarshal rep4: %v\n%s", uerr, raw4)
	}
	if !rep4.Success || rep4.Succeeded != 1 || rep4.Skipped != 2 {
		t.Fatalf("expected --no-verify-dirty to skip dirty apps/a, got %+v", rep4)
	}

	// 6. --retry-failed against rep1 only runs apps/b even though apps/a is dirty.
	_ = os.WriteFile(trackFile, nil, 0o600)
	raw5 := run(t, root, "exec", "apps", "--json", "-j", "1", "--retry-failed="+rep1.RunID, "--", "sh", "-c", script)
	var rep5 ops.ExecReport
	if uerr := json.Unmarshal([]byte(raw5), &rep5); uerr != nil {
		t.Fatalf("unmarshal rep5: %v\n%s", uerr, raw5)
	}
	if !rep5.Success || rep5.Succeeded != 1 || rep5.Skipped != 2 {
		t.Fatalf("expected --retry-failed to run only apps/b, got %+v", rep5)
	}

	// 7. Inspect `logs` subcommands: list, specific run --failed, specific repo, and prune.
	var summaries []ops.RunSummary
	if uerr := json.Unmarshal([]byte(run(t, root, "logs", "--json")), &summaries); uerr != nil {
		t.Fatalf("unmarshal logs list: %v", uerr)
	}
	if len(summaries) < 5 {
		t.Fatalf("expected at least 5 recorded runs, got %d", len(summaries))
	}

	failedOut := run(t, root, "logs", rep1.RunID, "--failed")
	if !strings.Contains(failedOut, "apps/b") || !strings.Contains(failedOut, "b-failure-marker") {
		t.Fatalf("expected failed log content for apps/b, got:\n%s", failedOut)
	}

	repoLogOut := run(t, root, "logs", rep1.RunID, "apps/a")
	if !strings.Contains(repoLogOut, "line-1999-") {
		t.Fatalf("expected full untruncated log via `logs <id> apps/a`")
	}

	var pruneDry runstate.PruneResult
	if uerr := json.Unmarshal([]byte(run(t, root, "logs", "prune", "--keep", "2", "--dry-run", "--json")), &pruneDry); uerr != nil {
		t.Fatalf("unmarshal prune dry-run: %v", uerr)
	}
	if !pruneDry.DryRun || pruneDry.Kept != 2 || pruneDry.Removed < 3 {
		t.Fatalf("unexpected prune dry-run: %+v", pruneDry)
	}
	var pruneReal runstate.PruneResult
	if uerr := json.Unmarshal([]byte(run(t, root, "logs", "prune", "--keep", "2", "--json")), &pruneReal); uerr != nil {
		t.Fatalf("unmarshal prune real: %v", uerr)
	}
	if pruneReal.DryRun || pruneReal.Kept != 2 || pruneReal.Removed < 3 {
		t.Fatalf("unexpected prune real: %+v", pruneReal)
	}
}

func TestRunRecursiveResumeNoRecordAndDebugLogFile(t *testing.T) {
	d := setupIsolated(t)
	root := seed(t, d, "root")
	a := seed(t, d, "a")
	b := seed(t, d, "b")

	failB := filepath.Join(d, "fail-b")
	write(t, d, "fail-b", "1")
	write(t, a, ".agent-repos.yaml", "version: 1\nscripts:\n  check: \"echo check-a\"\n")
	mustGit(t, a, "add", ".agent-repos.yaml")
	mustGit(t, a, "commit", "-qm", "add script")

	write(t, b, ".agent-repos.yaml", fmt.Sprintf("version: 1\nscripts:\n  check: \"if [ -f %s ]; then exit 4; fi; echo check-b\"\n", failB))
	mustGit(t, b, "add", ".agent-repos.yaml")
	mustGit(t, b, "commit", "-qm", "add script")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
repos:
  apps/a: {url: %q, branch: main}
  apps/b: {url: %q, branch: main}
`, a, b))
	run(t, root, "init")

	// 1. --no-record produces empty RunID.
	rawNoRec := run(t, root, "run", "-r", "check", "apps/a", "--no-record", "--json")
	var repNoRec ops.ExecReport
	if err := json.Unmarshal([]byte(rawNoRec), &repNoRec); err != nil {
		t.Fatalf("unmarshal no-record: %v", err)
	}
	if repNoRec.RunID != "" || repNoRec.Results[0].LogFile != "" {
		t.Fatalf("expected no runId/logFile under --no-record: %+v", repNoRec)
	}

	// 2. Run -r fails in apps/b, then --resume completes only apps/b.
	rawFail, err := runWithErr(root, "run", "-r", "check", "apps", "--json")
	if err == nil {
		t.Fatalf("expected run -r failure in apps/b\n%s", rawFail)
	}
	_ = os.Remove(failB)

	diagFile := filepath.Join(d, "cli-diag.log")
	rawResumed := run(t, root, "--log-file", diagFile, "run", "-r", "check", "apps", "--resume", "--json")
	var repResumed ops.ExecReport
	if err := json.Unmarshal([]byte(rawResumed), &repResumed); err != nil {
		t.Fatalf("unmarshal resumed run: %v\n%s", err, rawResumed)
	}
	if !repResumed.Success || repResumed.Succeeded != 1 || repResumed.Skipped != 1 || repResumed.ResumedFrom == "" {
		t.Fatalf("unexpected resumed run report: %+v", repResumed)
	}
	diagBytes, err := os.ReadFile(diagFile)
	if err != nil {
		t.Fatalf("read diag log file: %v", err)
	}
	if !strings.Contains(string(diagBytes), "cli_start") || !strings.Contains(string(diagBytes), "git_command") {
		t.Fatalf("expected structured slog events in diag file, got:\n%s", string(diagBytes))
	}

	// 3. Config keys logs.keep and logs.maxAge validate and persist.
	run(t, root, "config", "set", "logs.keep", "15")
	run(t, root, "config", "set", "logs.maxAge", "7d")
	cfgOut := run(t, root, "config")
	if !strings.Contains(cfgOut, "logs.keep") || !strings.Contains(cfgOut, "15") || !strings.Contains(cfgOut, "7d") {
		t.Fatalf("expected updated logs config keys, got:\n%s", cfgOut)
	}
	if _, err := runWithErr(root, "config", "set", "logs.keep", "9999"); err == nil {
		t.Fatalf("expected validation error for logs.keep=9999")
	}
}
