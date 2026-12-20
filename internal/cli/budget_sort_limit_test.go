package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mudssky/cli-telemetry/cobrax"
	"github.com/mudssky/cli-telemetry/telemetry"

	"github.com/mudssky/agent-repos/internal/ops"
)

func setupMultiRepoBudgetFixture(t *testing.T) (ws string) {
	t.Helper()
	ws = t.TempDir()
	manifestYAML := `version: 1
remotes:
  origin: https://example.com/org
repos:
  apps/alpha:
    remote: origin
    desc: Alpha service application with long detailed description for token budget testing
    tags: [go, service]
  apps/beta:
    remote: origin
    desc: Beta frontend web app with long detailed description for token budget testing
    tags: [ts, web]
  libs/gamma:
    remote: origin
    desc: Gamma shared library with long detailed description for token budget testing
    tags: [go, lib]
  tools/delta:
    remote: origin
    desc: Delta helper CLI with long detailed description for token budget testing
    tags: [cli, worktree]
`
	if err := os.WriteFile(filepath.Join(ws, "agent-repos.yaml"), []byte(manifestYAML), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	now := time.Now()
	// Regular .git directories with staggered logs/HEAD mtimes:
	// newest -> tools/delta (via .git pointer file!), then libs/gamma, apps/beta, apps/alpha.
	regular := []struct {
		rel string
		age time.Duration
	}{
		{"apps/alpha", 4 * time.Hour},
		{"apps/beta", 3 * time.Hour},
		{"libs/gamma", 2 * time.Hour},
	}
	for _, r := range regular {
		logsDir := filepath.Join(ws, filepath.FromSlash(r.rel), ".git", "logs")
		if err := os.MkdirAll(logsDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", logsDir, err)
		}
		headLog := filepath.Join(logsDir, "HEAD")
		if err := os.WriteFile(headLog, []byte("0000 commit\n"), 0o600); err != nil {
			t.Fatalf("write HEAD log: %v", err)
		}
		ts := now.Add(-r.age)
		_ = os.Chtimes(headLog, ts, ts)
	}

	// tools/delta uses a `.git` gitdir pointer file (simulating linked worktree / submodule)
	deltaDir := filepath.Join(ws, "tools", "delta")
	realGitDir := filepath.Join(ws, ".external-gitdir-delta")
	if err := os.MkdirAll(deltaDir, 0o755); err != nil {
		t.Fatalf("mkdir delta: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(realGitDir, "logs"), 0o755); err != nil {
		t.Fatalf("mkdir real gitdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(deltaDir, ".git"), []byte("gitdir: "+realGitDir+"\n"), 0o600); err != nil {
		t.Fatalf("write .git pointer: %v", err)
	}
	deltaLog := filepath.Join(realGitDir, "logs", "HEAD")
	if err := os.WriteFile(deltaLog, []byte("0000 commit\n"), 0o600); err != nil {
		t.Fatalf("write delta log: %v", err)
	}
	newest := now.Add(-5 * time.Minute)
	_ = os.Chtimes(deltaLog, newest, newest)

	return ws
}

func TestSortRecentLimitAndCompactCatalog(t *testing.T) {
	ws := setupMultiRepoBudgetFixture(t)
	t.Setenv("DO_NOT_TRACK", "1")

	// 1. list --sort recent --limit 2 (text: stdout has pure 2 paths, stderr has truncation hint)
	var out, errBuf bytes.Buffer
	root := NewCommand()
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs([]string{"-C", ws, "list", "--sort", "recent", "--limit", "2"})
	if err := root.Execute(); err != nil {
		t.Fatalf("list --sort recent --limit 2 failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || lines[0] != "tools/delta" || lines[1] != "libs/gamma" {
		t.Fatalf("expected [tools/delta libs/gamma], got %v (stderr=%q)", lines, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "showing 2 of") {
		t.Fatalf("expected truncation hint on stderr, got %q", errBuf.String())
	}

	// 2. list --json --sort recent --limit 2 remains top-level string array
	out.Reset()
	errBuf.Reset()
	root = NewCommand()
	root.SetOut(&out)
	root.SetErr(&errBuf)
	root.SetArgs([]string{"-C", ws, "list", "--json", "--sort", "recent", "--limit", "2"})
	if err := root.Execute(); err != nil {
		t.Fatalf("list --json --sort recent --limit 2 failed: %v", err)
	}
	var gotPaths []string
	if err := json.Unmarshal(out.Bytes(), &gotPaths); err != nil {
		t.Fatalf("decode list --json: %v", err)
	}
	if len(gotPaths) != 2 || gotPaths[0] != "tools/delta" || gotPaths[1] != "libs/gamma" {
		t.Fatalf("unexpected json list order: %v", gotPaths)
	}

	// 3. catalog --json --compact --sort recent --limit 2 emits compact payload + truncation metadata
	out.Reset()
	root = NewCommand()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"-C", ws, "catalog", "--json", "--compact", "--sort", "recent", "--limit", "2"})
	if err := root.Execute(); err != nil {
		t.Fatalf("catalog --json --compact failed: %v", err)
	}
	var compact ops.CompactCatalogDocument
	if err := json.Unmarshal(out.Bytes(), &compact); err != nil {
		t.Fatalf("decode compact catalog: %v\nraw=%s", err, out.String())
	}
	if !compact.Truncated || compact.Total != 4 || compact.Shown != 2 || len(compact.Repos) != 2 {
		t.Fatalf("unexpected compact metadata: %+v", compact)
	}
	if compact.Repos[0].Path != "tools/delta" || compact.Repos[1].Path != "libs/gamma" {
		t.Fatalf("expected compact repos sorted by recent, got %+v", compact.Repos)
	}

	// 4. catalog --write ignores --limit and --max-tokens
	mdFile := filepath.Join(ws, "CATALOG.md")
	out.Reset()
	root = NewCommand()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"-C", ws, "catalog", "--write", mdFile, "--limit", "1", "--max-tokens", "5"})
	if err := root.Execute(); err != nil {
		t.Fatalf("catalog --write failed: %v", err)
	}
	written, err := os.ReadFile(mdFile)
	if err != nil {
		t.Fatalf("read written catalog: %v", err)
	}
	for _, repo := range []string{"apps/alpha", "apps/beta", "libs/gamma", "tools/delta"} {
		if !strings.Contains(string(written), repo) {
			t.Fatalf("catalog --write must not truncate; missing %s in:\n%s", repo, written)
		}
	}
}

func TestOutputTokenBudgetGuardrailAndTelemetryExtra(t *testing.T) {
	ws := setupMultiRepoBudgetFixture(t)
	tdir := t.TempDir()
	t.Setenv("AGENT_CLI_TELEMETRY_DIR", tdir)
	t.Setenv("DO_NOT_TRACK", "")

	// 1. Trigger budget guardrail with small --max-tokens -> exit 0 + structured JSON + budget_exceeded=true in telemetry
	var out bytes.Buffer
	root := NewCommand()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"-C", ws, "catalog", "--json", "--max-tokens", "40"})
	if err := cobrax.ExecuteContext(context.Background(), root, cobrax.Options{App: "agent-repos"}); err != nil {
		t.Fatalf("expected exit 0 on budget guardrail, got err: %v", err)
	}
	var guard BudgetGuardReport
	if err := json.Unmarshal(out.Bytes(), &guard); err != nil {
		t.Fatalf("decode BudgetGuardReport: %v\nraw=%s", err, out.String())
	}
	if !guard.BudgetExceeded || guard.Command != "catalog" || guard.MaxTokens != 40 || guard.TotalItems != 4 || len(guard.Hints) == 0 {
		t.Fatalf("unexpected BudgetGuardReport: %+v", guard)
	}
	if guard.Breakdown["apps"] != 2 || guard.Breakdown["libs"] != 1 || guard.Breakdown["tools"] != 1 {
		t.Fatalf("unexpected breakdown: %+v", guard.Breakdown)
	}

	// 2. --max-tokens 0 bypasses guardrail and returns full catalog JSON
	out.Reset()
	root = NewCommand()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"-C", ws, "catalog", "--json", "--max-tokens", "0"})
	if err := cobrax.ExecuteContext(context.Background(), root, cobrax.Options{App: "agent-repos"}); err != nil {
		t.Fatalf("catalog --max-tokens 0 failed: %v", err)
	}
	var fullDoc ops.CatalogDocument
	if err := json.Unmarshal(out.Bytes(), &fullDoc); err != nil {
		t.Fatalf("decode full catalog: %v", err)
	}
	if fullDoc.Total != 4 {
		t.Fatalf("expected full 4 repos, got %d", fullDoc.Total)
	}

	// 3. Verify telemetry captured budget_exceeded=true, budget_limit=40, sort="path"
	events, err := telemetry.ReadEvents(telemetry.ReadOptions{
		Dirs: []string{filepath.Join(tdir, "agent-repos")},
	})
	if err != nil || len(events) != 2 {
		t.Fatalf("expected 2 telemetry events, got %d err=%v", len(events), err)
	}
	if events[0].Extra["budget_exceeded"] != true || events[0].Extra["sort"] != "path" {
		t.Fatalf("expected budget_exceeded=true and sort=path on guarded call, got %+v", events[0].Extra)
	}
}

func TestTUIAndMenuExemptFromOutputBudget(t *testing.T) {
	if isBudgetGuarded(tuiAction, false, false, "") {
		t.Fatal("tui must never be budget-guarded")
	}
	if isBudgetGuarded(menuAction, false, false, "") {
		t.Fatal("menu must never be budget-guarded")
	}

	ws := t.TempDir()
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = ws
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	gitRun("init")
	gitRun("config", "user.name", "Test User")
	gitRun("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(ws, "README.md"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write README: %v", err)
	}
	gitRun("add", "README.md")
	gitRun("commit", "-m", "init")
	t.Setenv("AGENT_REPOS_MAX_TOKENS", "5")
	t.Setenv("DO_NOT_TRACK", "1")

	// Even in non-TTY fallback with AGENT_REPOS_MAX_TOKENS=5, tui must NOT be replaced by BudgetGuardReport.
	var out bytes.Buffer
	root := NewCommand()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"-C", ws, "tui"})
	if err := root.Execute(); err != nil {
		t.Fatalf("tui fallback failed: %v", err)
	}
	if strings.Contains(out.String(), "Output budget exceeded") || strings.Contains(out.String(), "budgetExceeded") {
		t.Fatalf("tui output must never hit token budget guardrail, got:\n%s", out.String())
	}
}
