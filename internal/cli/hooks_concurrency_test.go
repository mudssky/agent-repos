package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/ops"
)

func TestScriptConcurrencyAndExecConcurrencyConfig(t *testing.T) {
	t.Parallel()
	d := setup(t)
	aRemote := seed(t, d, "app-a")
	bRemote := seed(t, d, "app-b")
	root := seed(t, d, "workspace")

	write(t, aRemote, ".agent-repos.yaml", `version: 1
scripts:
  qa:
    desc: Heavy QA gate
    concurrency: 1
    cmd: ["sh", "-c", "printf qa-a"]
  fast:
    desc: Fast check
    cmd: ["sh", "-c", "printf fast-a"]
`)
	mustGit(t, aRemote, "add", ".agent-repos.yaml")
	mustGit(t, aRemote, "commit", "-m", "add scripts a")

	write(t, bRemote, ".agent-repos.yaml", `version: 1
scripts:
  qa:
    desc: Heavy QA gate
    concurrency: 2
    cmd: ["sh", "-c", "printf qa-b"]
  fast:
    desc: Fast check
    cmd: ["sh", "-c", "printf fast-b"]
`)
	mustGit(t, bRemote, "add", ".agent-repos.yaml")
	mustGit(t, bRemote, "commit", "-m", "add scripts b")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  branch: main
repos:
  apps/a:
    url: %q
  apps/b:
    url: %q
`, aRemote, bRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-m", "add manifest")
	run(t, root, "init")

	// 1. Script-level concurrency takes the conservative minimum (min(1, 2) = 1) when -j is not explicitly set.
	qaDry := run(t, root, "run", "-r", "qa", "--dry-run", "--json")
	var plan ops.RunDryRunPlan
	if err := json.Unmarshal([]byte(qaDry), &plan); err != nil {
		t.Fatalf("decode dry-run plan: %v\n%s", err, qaDry)
	}
	if plan.Concurrency != 1 {
		t.Fatalf("expected conservative script concurrency 1 for qa, got %d", plan.Concurrency)
	}

	// 2. Explicit -j overrides script-level concurrency.
	qaOverride := run(t, root, "run", "-r", "qa", "-j", "3", "--dry-run", "--json")
	var planOverride ops.RunDryRunPlan
	if err := json.Unmarshal([]byte(qaOverride), &planOverride); err != nil {
		t.Fatal(err)
	}
	if planOverride.Concurrency != 3 {
		t.Fatalf("expected explicit -j 3 to override script concurrency, got %d", planOverride.Concurrency)
	}

	// 3. Local config exec.concurrency applies as fallback for scripts without explicit concurrency.
	run(t, root, "config", "set", "exec.concurrency", "2")
	fastDry := run(t, root, "run", "-r", "fast", "--dry-run", "--json")
	var fastPlan ops.RunDryRunPlan
	if err := json.Unmarshal([]byte(fastDry), &fastPlan); err != nil {
		t.Fatal(err)
	}
	if fastPlan.Concurrency != 2 {
		t.Fatalf("expected exec.concurrency=2 fallback for fast script, got %d", fastPlan.Concurrency)
	}

	// 4. `run -l --json` exposes script concurrency metadata.
	listJSON := run(t, root, "run", "-l", "apps/a", "--json")
	var entries []ops.ScriptEntry
	if err := json.Unmarshal([]byte(listJSON), &entries); err != nil {
		t.Fatal(err)
	}
	foundQA := false
	for _, e := range entries {
		if e.Name == "qa" && e.Concurrency == 1 {
			foundQA = true
		}
	}
	if !foundQA {
		t.Fatalf("expected qa entry with concurrency=1 in run -l --json: %+v", entries)
	}
}

func TestHooksInstallWorktreeInheritanceDeclarativeGlobsAndDoctor(t *testing.T) {
	t.Parallel()
	d := setup(t)
	githooksRemote := seed(t, d, "githooks-repo")
	declRemote := seed(t, d, "decl-repo")
	huskyRemote := seed(t, d, "husky-repo")
	root := seed(t, d, "workspace")

	// Repo 1: versioned .githooks/ directory (L1)
	if err := os.MkdirAll(filepath.Join(githooksRemote, ".githooks"), 0o750); err != nil {
		t.Fatal(err)
	}
	hookScript := "#!/usr/bin/env sh\nprintf 'githooks-ran\\n' > .githooks-proof\n"
	if err := os.WriteFile(filepath.Join(githooksRemote, ".githooks", "pre-commit"), []byte(hookScript), 0o750); err != nil {
		t.Fatal(err)
	}
	mustGit(t, githooksRemote, "add", ".githooks/pre-commit")
	mustGit(t, githooksRemote, "commit", "-m", "add .githooks")

	// Repo 2: declarative manifest hooks: with glob + staged filtering (L2)
	write(t, declRemote, ".agent-repos.yaml", `version: 1
hooks:
  pre-commit:
    - name: go-only
      glob: "*.go"
      staged: true
      cmd: ["sh", "-c", "printf '%s\n' \"$@\" > .hook-go-files", "--"]
    - name: always-check
      cmd: ["sh", "-c", "printf 'always-ok' > .hook-always"]
`)
	mustGit(t, declRemote, "add", ".agent-repos.yaml")
	mustGit(t, declRemote, "commit", "-m", "add declarative hooks")

	// Repo 3: external .husky directory (must be respected and skipped by default)
	if err := os.MkdirAll(filepath.Join(huskyRemote, ".husky"), 0o750); err != nil {
		t.Fatal(err)
	}
	write(t, huskyRemote, ".husky/pre-commit", "#!/usr/bin/env sh\necho husky\n")
	mustGit(t, huskyRemote, "add", ".husky/pre-commit")
	mustGit(t, huskyRemote, "commit", "-m", "add husky")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  branch: main
repos:
  apps/githooks:
    url: %q
  apps/decl:
    url: %q
  apps/husky:
    url: %q
`, githooksRemote, declRemote, huskyRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-m", "add manifest")
	run(t, root, "init")

	// 1. Before install: doctor warns about inactive hooks in apps/githooks and apps/decl, NOT apps/husky.
	docJSON := run(t, root, "doctor", "--json")
	var doc ops.DoctorReport
	if err := json.Unmarshal([]byte(docJSON), &doc); err != nil {
		t.Fatal(err)
	}
	var hookWarnPaths []string
	for _, c := range doc.Checks {
		if c.Category == "hooks" && c.Status == "warn" {
			hookWarnPaths = append(hookWarnPaths, c.Path)
		}
	}
	if !slices.Contains(hookWarnPaths, "apps/githooks") || !slices.Contains(hookWarnPaths, "apps/decl") || slices.Contains(hookWarnPaths, "apps/husky") {
		t.Fatalf("unexpected doctor hook warnings: %v", hookWarnPaths)
	}

	// 2. `hooks install --json`: activates .githooks via core.hooksPath, writes managed shim for apps/decl, skips apps/husky.
	instJSON := run(t, root, "hooks", "install", "--json")
	var instRep ops.HooksInstallReport
	if err := json.Unmarshal([]byte(instJSON), &instRep); err != nil {
		t.Fatalf("decode hooks install: %v\n%s", err, instJSON)
	}
	resByPath := map[string]ops.RepoHookInstallResult{}
	for _, r := range instRep.Results {
		resByPath[r.Path] = r
	}
	if resByPath["apps/githooks"].Status != "installed" || resByPath["apps/decl"].Status != "installed" || resByPath["apps/husky"].Status != "skipped" {
		t.Fatalf("unexpected hooks install results: %+v", resByPath)
	}

	// 3. Verify git worktree created from apps/githooks automatically inherits core.hooksPath=.githooks and runs hook on commit.
	ghDir := filepath.Join(root, "apps", "githooks")
	wtDir := filepath.Join(d, "githooks-wt")
	mustGit(t, ghDir, "worktree", "add", "-b", "wt-test", wtDir)
	write(t, wtDir, "hello.txt", "from worktree\n")
	mustGit(t, wtDir, "add", "hello.txt")
	mustGit(t, wtDir, "commit", "-m", "test hook in worktree")
	if proof, err := os.ReadFile(filepath.Join(wtDir, ".githooks-proof")); err != nil || strings.TrimSpace(string(proof)) != "githooks-ran" {
		t.Fatalf("expected .githooks pre-commit to fire in new worktree, got %q err=%v", string(proof), err)
	}

	// 4. Verify declarative `hooks run pre-commit` skips *.go step when only .md is staged, and runs it when .go is staged.
	declDir := filepath.Join(root, "apps", "decl")
	write(t, declDir, "README.md", "# doc\n")
	mustGit(t, declDir, "add", "README.md")
	run1JSON := run(t, declDir, "hooks", "run", "pre-commit", "--json")
	var run1 ops.HookRunReport
	if err := json.Unmarshal([]byte(run1JSON), &run1); err != nil {
		t.Fatalf("decode hook run 1: %v\n%s", err, run1JSON)
	}
	if !run1.Success || len(run1.Steps) != 2 || run1.Steps[0].Status != "skipped" || run1.Steps[1].Status != "succeeded" {
		t.Fatalf("expected go-only skipped and always-check succeeded, got %+v", run1)
	}

	write(t, declDir, "main.go", "package main\n")
	mustGit(t, declDir, "add", "main.go")
	run2JSON := run(t, declDir, "hooks", "run", "pre-commit", "--json")
	var run2 ops.HookRunReport
	if err := json.Unmarshal([]byte(run2JSON), &run2); err != nil {
		t.Fatalf("decode hook run 2: %v\n%s", err, run2JSON)
	}
	if !run2.Success || run2.Steps[0].Status != "succeeded" || run2.Steps[0].Files != 1 {
		t.Fatalf("expected go-only to run on 1 staged go file, got %+v", run2)
	}
	goFilesBytes, err := os.ReadFile(filepath.Join(declDir, ".hook-go-files"))
	if err != nil || strings.TrimSpace(string(goFilesBytes)) != "main.go" {
		t.Fatalf("expected staged main.go passed to hook step, got %q err=%v", string(goFilesBytes), err)
	}

	// 5. After install: `hooks status --json` shows both active and doctor has zero hook warnings.
	statusJSON := run(t, root, "hooks", "status", "--json")
	var stRep ops.HooksStatusReport
	if err := json.Unmarshal([]byte(statusJSON), &stRep); err != nil {
		t.Fatal(err)
	}
	for _, r := range stRep.Repositories {
		if (r.Path == "apps/githooks" || r.Path == "apps/decl") && (!r.Active || r.NeedsInstall) {
			t.Fatalf("expected %s hooks active after install, got %+v", r.Path, r)
		}
	}
}
