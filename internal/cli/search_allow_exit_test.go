package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/ops"
)

func TestExecAllowExitAndSearchAcrossMultiRepo(t *testing.T) {
	if _, err := exec.LookPath("rg"); err != nil {
		t.Skip("ripgrep (rg) not installed on PATH")
	}
	d := setup(t)
	appARemote := seed(t, d, "app-a")
	appBRemote := seed(t, d, "app-b")
	lazyRemote := seed(t, d, "lazy-c")
	root := seed(t, d, "workspace")

	write(t, appARemote, "main.go", "package main\nfunc UniqueNeedle() {}\n")
	write(t, appARemote, ".gitignore", "node_modules/\n")
	mustGit(t, appARemote, "add", "main.go", ".gitignore")
	mustGit(t, appARemote, "commit", "-m", "add needle")

	write(t, appBRemote, "index.ts", "export const ok = true;\n")
	mustGit(t, appBRemote, "add", "index.ts")
	mustGit(t, appBRemote, "commit", "-m", "add index")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  branch: main
lazy:
  - "archive/*"
repos:
  apps/a:
    url: %q
    tags: [go, core]
  apps/b:
    url: %q
    tags: [ts]
  archive/c:
    url: %q
    tags: [legacy]
groups:
  apps: ["apps/*"]
`, appARemote, appBRemote, lazyRemote))
	// Add .ignore that un-ignores apps/a and apps/b to verify `agent-repos search`
	// excludes nested child repos from root search and never emits duplicate hits.
	write(t, root, ".ignore", "!/apps/a/\n!/apps/b/\n")
	write(t, root, "notes.txt", "root also mentions UniqueNeedle once\n")
	mustGit(t, root, "add", "agent-repos.yaml", ".ignore", "notes.txt")
	mustGit(t, root, "commit", "-m", "setup workspace")
	run(t, root, "init")

	// Add ignored node_modules inside apps/a to verify child .gitignore is still respected.
	if err := os.MkdirAll(filepath.Join(root, "apps/a/node_modules/pkg"), 0755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "apps/a"), "node_modules/pkg/fake.js", "UniqueNeedle in node_modules\n")

	// 1. Without --allow-exit, `exec -- rg` fails when apps/b returns exit 1.
	if _, err := runWithErr(root, "exec", "@apps", "--", "rg", "UniqueNeedle"); err == nil {
		t.Fatalf("expected exec -- rg without --allow-exit to fail when a repo has no matches")
	}

	// 2. With --allow-exit 1, `exec --allow-exit 1 @apps -- rg` succeeds cleanly while preserving exitCode=1 in JSON.
	execJSON := run(t, root, "exec", "--allow-exit", "1", "@apps", "--json", "--", "rg", "-l", "UniqueNeedle")
	var execRep ops.ExecReport
	if err := json.Unmarshal([]byte(execJSON), &execRep); err != nil {
		t.Fatalf("decode exec json: %v\n%s", err, execJSON)
	}
	if !execRep.Success || execRep.Succeeded != 2 || execRep.Failed != 0 {
		t.Fatalf("unexpected exec --allow-exit report: %+v", execRep)
	}
	if execRep.Results[0].ExitCode != 0 || execRep.Results[1].ExitCode != 1 {
		t.Fatalf("expected exit codes [0, 1], got [%d, %d]", execRep.Results[0].ExitCode, execRep.Results[1].ExitCode)
	}

	// 3. `agent-repos search` across whole workspace:
	//    - Root (.) matches notes.txt ONLY (does NOT duplicate apps/a/main.go despite .ignore!)
	//    - apps/a matches main.go ONLY (ignores node_modules/)
	//    - apps/b is classified as no_match (exit 1, NOT failed)
	//    - archive/c is skipped (lazy uncloned)
	searchJSON := run(t, root, "search", "--json", "UniqueNeedle")
	var sRep ops.SearchReport
	if err := json.Unmarshal([]byte(searchJSON), &sRep); err != nil {
		t.Fatalf("decode search json: %v\n%s", err, searchJSON)
	}
	if !sRep.Success || sRep.Matched != 2 || sRep.NoMatch != 1 || sRep.Skipped != 1 || sRep.Failed != 0 {
		t.Fatalf("unexpected search summary: %+v", sRep)
	}
	byPath := map[string]ops.SearchResult{}
	for _, r := range sRep.Results {
		byPath[r.Path] = r
	}
	if strings.Contains(byPath["."].Stdout, "apps/a") || !strings.Contains(byPath["."].Stdout, "notes.txt") {
		t.Fatalf("root search should exclude child repos and match notes.txt only, got:\n%s", byPath["."].Stdout)
	}
	if strings.Contains(byPath["apps/a"].Stdout, "node_modules") || !strings.Contains(byPath["apps/a"].Stdout, "main.go") {
		t.Fatalf("apps/a search should respect child .gitignore, got:\n%s", byPath["apps/a"].Stdout)
	}
	if byPath["apps/b"].Status != "no_match" || byPath["apps/b"].ExitCode != 1 {
		t.Fatalf("expected apps/b no_match (exit 1), got %+v", byPath["apps/b"])
	}
	if byPath["archive/c"].Status != "skipped" {
		t.Fatalf("expected archive/c skipped, got %+v", byPath["archive/c"])
	}

	// 4. Scoped search with --tag and -l / -i works without hitting unrelated repos.
	tagText := run(t, root, "search", "--tag", "go", "-l", "-i", "--", "uniqueneedle")
	if !strings.Contains(tagText, "==> apps/a") || !strings.Contains(tagText, "main.go") || strings.Contains(tagText, "notes.txt") {
		t.Fatalf("unexpected scoped search text:\n%s", tagText)
	}

	// 5. monorepo-hub template scaffolds companion .ignore file.
	hubDir := filepath.Join(d, "new-hub")
	run(t, hubDir, "init", "--git-init", "--template", "monorepo-hub")
	ignoreBytes, err := os.ReadFile(filepath.Join(hubDir, ".ignore"))
	if err != nil {
		t.Fatalf("expected monorepo-hub template to create .ignore: %v", err)
	}
	if !strings.Contains(string(ignoreBytes), "!/services/*/") {
		t.Fatalf("unexpected monorepo-hub .ignore:\n%s", string(ignoreBytes))
	}
}

func TestNestedNearestWorkspaceTopRootAndExecW(t *testing.T) {
	d := setup(t)
	leafRemote := seed(t, d, "leaf-remote")
	hubRemote := seed(t, d, "hub-remote")
	topRoot := seed(t, d, "top-workspace")

	// Leaf carries a metadata-only .agent-repos.yaml (no child repos); must NOT block parent resolution.
	write(t, leafRemote, ".agent-repos.yaml", "version: 1\ndesc: Leaf config repo\ntags: [config]\n")
	mustGit(t, leafRemote, "add", ".agent-repos.yaml")
	mustGit(t, leafRemote, "commit", "-m", "add leaf metadata")

	// Middle hub manages leaf and defines a hub-level script.
	write(t, hubRemote, "agent-repos.yaml", fmt.Sprintf(`version: 1
desc: Domain hub
repos:
  configs/leaf:
    url: %q
scripts:
  hub-ping:
    cmd: ["sh", "-c", "printf hub-ok"]
`, leafRemote))
	mustGit(t, hubRemote, "add", "agent-repos.yaml")
	mustGit(t, hubRemote, "commit", "-m", "add hub manifest")

	// Outer meta-workspace manages hub and defines a top-level script.
	write(t, topRoot, "agent-repos.yaml", fmt.Sprintf(`version: 1
desc: Top workspace
repos:
  hubs/my-hub:
    url: %q
scripts:
  top-ping:
    cmd: ["sh", "-c", "printf top-ok"]
`, hubRemote))
	mustGit(t, topRoot, "add", "agent-repos.yaml")
	mustGit(t, topRoot, "commit", "-m", "add top manifest")
	run(t, topRoot, "init")

	hubDir := filepath.Join(topRoot, "hubs", "my-hub")
	leafDir := filepath.Join(hubDir, "configs", "leaf")

	runIn := func(cwd string, args ...string) string {
		t.Helper()
		oldWd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(cwd); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(oldWd) }()
		cmd := NewCommand()
		var out strings.Builder
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("args %v in %s failed: %v\n%s", args, cwd, err, out.String())
		}
		return out.String()
	}

	// 1. Inside hub itself: default root is hubDir; --top jumps to topRoot.
	if got := strings.TrimSpace(runIn(hubDir, "root")); got != hubDir {
		t.Fatalf("root in hub = %q, want %q", got, hubDir)
	}
	if got := strings.TrimSpace(runIn(hubDir, "--top", "root")); got != topRoot {
		t.Fatalf("--top root in hub = %q, want %q", got, topRoot)
	}

	// 2. Inside leaf repo (even with .agent-repos.yaml metadata): default root is nearest hubDir; --top jumps to topRoot.
	if got := strings.TrimSpace(runIn(leafDir, "root")); got != hubDir {
		t.Fatalf("root in leaf = %q, want %q", got, hubDir)
	}
	if got := strings.TrimSpace(runIn(leafDir, "--top", "root")); got != topRoot {
		t.Fatalf("--top root in leaf = %q, want %q", got, topRoot)
	}

	// 3. Running parent hub script from inside leaf works directly (and -w mirrors pnpm -w run).
	if got := runIn(leafDir, "run", "-w", "hub-ping"); !strings.Contains(got, "hub-ok") {
		t.Fatalf("expected hub-ping from leaf, got:\n%s", got)
	}
	if got := runIn(leafDir, "--top", "run", "top-ping"); !strings.Contains(got, "top-ok") {
		t.Fatalf("expected --top run top-ping from leaf, got:\n%s", got)
	}

	// 4. `exec -w -- pwd` runs in the nearest workspace root (hubDir); `--top exec -w -- pwd` runs in topRoot.
	if got := runIn(leafDir, "exec", "-w", "--", "pwd"); !strings.Contains(got, hubDir) {
		t.Fatalf("exec -w from leaf should run in hubDir (%s), got:\n%s", hubDir, got)
	}
	if got := runIn(leafDir, "--top", "exec", "-w", "--", "pwd"); !strings.Contains(got, topRoot) {
		t.Fatalf("--top exec -w from leaf should run in topRoot (%s), got:\n%s", topRoot, got)
	}
}
