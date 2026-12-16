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
	if err := os.MkdirAll(filepath.Join(root, "apps", "a", "node_modules", "pkg"), 0o750); err != nil {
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

func TestPackageJSONFallbackLocalFirstRunAndListFilter(t *testing.T) {
	d := setup(t)
	nodeRemote := seed(t, d, "node-app")
	goRemote := seed(t, d, "go-tool")
	root := seed(t, d, "workspace")

	// Node repo with package.json (both native scripts + agentRepos object) and pnpm-lock.yaml.
	write(t, nodeRemote, "pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
	write(t, nodeRemote, "package.json", `{
  "name": "node-app",
  "description": "Plain npm description",
  "scripts": {
    "build": "vite build",
    "custom": "echo old"
  },
  "agentRepos": {
    "desc": "Custom Node App Desc",
    "tags": ["web", "ts"],
    "scripts": {
      "custom": {
        "desc": "Overridden via agentRepos",
        "cmd": ["sh", "-c", "printf from-node-agentRepos"]
      }
    }
  }
}`)
	mustGit(t, nodeRemote, "add", "package.json", "pnpm-lock.yaml")
	mustGit(t, nodeRemote, "commit", "-m", "add package.json")

	// Go repo with .agent-repos.yaml scripts.
	write(t, goRemote, ".agent-repos.yaml", `version: 1
desc: Go CLI tool
tags: [go]
scripts:
  check:
    desc: Local go check
    cmd: ["sh", "-c", "printf local-go-check"]
`)
	mustGit(t, goRemote, "add", ".agent-repos.yaml")
	mustGit(t, goRemote, "commit", "-m", "add .agent-repos.yaml")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  branch: main
repos:
  apps/web:
    url: %q
  tools/cli:
    url: %q
groups:
  apps: ["apps/*"]
scripts:
  check:
    desc: Workspace root check
    cmd: ["sh", "-c", "printf root-check"]
  root-only:
    desc: Only defined on workspace root
    cmd: ["sh", "-c", "printf root-only-ok"]
`, nodeRemote, goRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-m", "add workspace manifest")
	run(t, root, "init")

	// 1. Catalog picks up package.json agentRepos.desc and tags.
	catOut := run(t, root, "catalog", "--json")
	if !strings.Contains(catOut, "Custom Node App Desc") || !strings.Contains(catOut, `"web"`) {
		t.Fatalf("expected package.json agentRepos metadata in catalog:\n%s", catOut)
	}

	// 2. `run -l @apps --json` lists pnpm-detected build script and overridden custom script.
	listAppsJSON := run(t, root, "run", "-l", "@apps", "--json")
	var appScripts []ops.ScriptEntry
	if err := json.Unmarshal([]byte(listAppsJSON), &appScripts); err != nil {
		t.Fatalf("decode script list: %v\n%s", err, listAppsJSON)
	}
	byName := map[string]ops.ScriptEntry{}
	for _, s := range appScripts {
		byName[s.Name] = s
	}
	if len(byName["build"].Command) != 3 || byName["build"].Command[0] != "pnpm" || byName["build"].Command[2] != "build" {
		t.Fatalf("expected pnpm run build from package.json, got %+v", byName["build"])
	}
	if byName["custom"].Desc != "Overridden via agentRepos" {
		t.Fatalf("expected agentRepos script override, got %+v", byName["custom"])
	}

	// 3. `run -l --tag go` filters scripts to Go repos only.
	listGo := run(t, root, "run", "-l", "--tag", "go")
	if !strings.Contains(listGo, "tools/cli") || strings.Contains(listGo, "apps/web") {
		t.Fatalf("expected --tag go script list to include tools/cli only:\n%s", listGo)
	}

	// 4. Inside tools/cli: `run check` runs local script; `run -w check` runs root script; `run root-only` falls back to root.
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
	cliDir := filepath.Join(root, "tools", "cli")
	if got := runIn(cliDir, "run", "check"); !strings.Contains(got, "local-go-check") {
		t.Fatalf("expected local-go-check in tools/cli, got:\n%s", got)
	}
	if got := runIn(cliDir, "run", "-w", "check"); !strings.Contains(got, "root-check") {
		t.Fatalf("expected root-check with -w in tools/cli, got:\n%s", got)
	}
	if got := runIn(cliDir, "run", "root-only"); !strings.Contains(got, "root-only-ok") {
		t.Fatalf("expected root-only fallback in tools/cli, got:\n%s", got)
	}
	if got := runIn(cliDir, "run"); !strings.Contains(got, "Local go check") || strings.Contains(got, "Workspace root check") {
		t.Fatalf("expected `run` inside tools/cli to list local scripts, got:\n%s", got)
	}
	if got := runIn(cliDir, "run", "-w"); !strings.Contains(got, "Workspace root check") {
		t.Fatalf("expected `run -w` inside tools/cli to list root scripts, got:\n%s", got)
	}
}

func TestPyprojectTOMLSupportAndSkillCLI(t *testing.T) {
	d := setup(t)
	pyRemote := seed(t, d, "py-svc")
	pyPlainRemote := seed(t, d, "py-plain")
	root := seed(t, d, "workspace")

	// Python repo with uv.lock, [tool.poe.tasks], and [tool.agent-repos] overrides.
	write(t, pyRemote, "uv.lock", "version = 1\n")
	write(t, pyRemote, "pyproject.toml", `[project]
name = "py-svc"
description = "Fallback python description"

[tool.poe.tasks]
lint = "ruff check ."
check = { help = "Run poe check", cmd = "pytest" }

[tool.agent-repos]
desc = "Explicit Python Service"
tags = ["python", "backend"]

[tool.agent-repos.scripts]
check = { desc = "Custom pytest check", cmd = ["sh", "-c", "printf py-custom-ok"] }
fmt = "ruff format ."
`)
	mustGit(t, pyRemote, "add", "uv.lock", "pyproject.toml")
	mustGit(t, pyRemote, "commit", "-m", "add pyproject.toml")

	// Plain Python repo with only [project].description fallback.
	write(t, pyPlainRemote, "pyproject.toml", `[project]
name = "py-plain"
description = "Plain python fallback desc"
`)
	mustGit(t, pyPlainRemote, "add", "pyproject.toml")
	mustGit(t, pyPlainRemote, "commit", "-m", "add plain pyproject")

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  branch: main
repos:
  services/py-svc:
    url: %q
  services/py-plain:
    url: %q
`, pyRemote, pyPlainRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-m", "add manifest")
	run(t, root, "init")

	// 1. Catalog picks up [tool.agent-repos].desc/tags and [project].description fallback.
	catOut := run(t, root, "catalog", "--json")
	for _, want := range []string{"Explicit Python Service", `"python"`, "Plain python fallback desc"} {
		if !strings.Contains(catOut, want) {
			t.Fatalf("expected %q in catalog output:\n%s", want, catOut)
		}
	}

	// 2. `run -l services/py-svc --json` exposes uv-detected poe task and agent-repos override.
	pyScriptsJSON := run(t, root, "run", "-l", "services/py-svc", "--json")
	var pyScripts []ops.ScriptEntry
	if err := json.Unmarshal([]byte(pyScriptsJSON), &pyScripts); err != nil {
		t.Fatalf("decode py scripts: %v\n%s", err, pyScriptsJSON)
	}
	byName := map[string]ops.ScriptEntry{}
	for _, s := range pyScripts {
		byName[s.Name] = s
	}
	if len(byName["lint"].Command) != 4 || byName["lint"].Command[0] != "uv" || byName["lint"].Command[3] != "lint" {
		t.Fatalf("expected uv run poe lint, got %+v", byName["lint"])
	}
	if byName["check"].Desc != "Custom pytest check" {
		t.Fatalf("expected [tool.agent-repos.scripts] override for check, got %+v", byName["check"])
	}
	if byName["fmt"].Shell != "ruff format ." {
		t.Fatalf("expected string script fmt, got %+v", byName["fmt"])
	}

	// 3. Running overridden check script via `run -r check services/py-svc` executes it cleanly.
	runOut := run(t, root, "run", "-r", "check", "services/py-svc")
	if !strings.Contains(runOut, "py-custom-ok") {
		t.Fatalf("expected py-custom-ok output, got:\n%s", runOut)
	}

	// 4. `agent-repos skill print` supports both en and zh-CN.
	enSkill := run(t, root, "skill", "print", "--lang", "en")
	if !strings.Contains(enSkill, "# agent-repos Multi-Repo Workspace Skill") {
		t.Fatalf("unexpected en skill:\n%s", enSkill)
	}
	zhSkill := run(t, root, "skill", "print", "--lang", "zh-CN")
	if !strings.Contains(zhSkill, "# agent-repos 多仓工作区操作指南") {
		t.Fatalf("unexpected zh-CN skill:\n%s", zhSkill)
	}

	// 5. Workspace-local `skill install --lang zh-CN`, idempotency, and switching to en.
	installZh := run(t, root, "skill", "install", "--lang", "zh-CN", "--json")
	var rep ops.SkillInstallReport
	if err := json.Unmarshal([]byte(installZh), &rep); err != nil {
		t.Fatalf("decode install json: %v\n%s", err, installZh)
	}
	if rep.Scope != "workspace" || rep.Lang != "zh-CN" || rep.Status != "installed" {
		t.Fatalf("unexpected install report: %+v", rep)
	}
	reinstall := run(t, root, "skill", "install", "--lang", "zh-CN", "--json")
	if err := json.Unmarshal([]byte(reinstall), &rep); err != nil || rep.Status != "unchanged" {
		t.Fatalf("expected unchanged on second install, got %v %+v", err, rep)
	}
	switchEn := run(t, root, "skill", "install", "--lang", "en", "--json")
	if err := json.Unmarshal([]byte(switchEn), &rep); err != nil || rep.Status != "updated" || rep.Lang != "en" {
		t.Fatalf("expected updated to en, got %v %+v", err, rep)
	}

	// 6. Global install with fake HOME auto-links ~/.claude/skills/agent-repos and guards symlinks.
	fakeHome := filepath.Join(d, "fake-home")
	claudeSkills := filepath.Join(fakeHome, ".claude", "skills")
	if err := os.MkdirAll(claudeSkills, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)

	globalJSON := run(t, root, "skill", "install", "--global", "--lang", "zh-CN", "--json")
	if err := json.Unmarshal([]byte(globalJSON), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Scope != "global" || !rep.ClaudeLinked || rep.Lang != "zh-CN" {
		t.Fatalf("unexpected global skill install report: %+v", rep)
	}
	if target, err := os.Readlink(filepath.Join(claudeSkills, "agent-repos")); err != nil || !strings.Contains(target, filepath.Join(".agents", "skills", "agent-repos")) {
		t.Fatalf("expected claude symlink to .agents/skills/agent-repos, got %q err=%v", target, err)
	}

	// Verify `skill status --json` detects both workspace (en) and global (zh-CN).
	statusJSON := run(t, root, "skill", "status", "--json")
	var st ops.SkillStatusReport
	if err := json.Unmarshal([]byte(statusJSON), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Locations) != 2 || !st.Locations[0].Installed || st.Locations[0].Lang != "en" || !st.Locations[1].Installed || st.Locations[1].Lang != "zh-CN" {
		t.Fatalf("unexpected skill status: %+v", st)
	}

	// Symlink guard on custom --dir: refuse without --force, succeed with --force.
	customBase := filepath.Join(d, "custom-skills")
	if err := os.MkdirAll(customBase, 0o755); err != nil {
		t.Fatal(err)
	}
	dummySrc := filepath.Join(d, "dummy-src")
	if err := os.MkdirAll(dummySrc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dummySrc, filepath.Join(customBase, "agent-repos")); err != nil {
		t.Fatal(err)
	}
	if _, err := runWithErr(root, "skill", "install", "--dir", customBase, "--lang", "zh-CN"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected symlink guard error requiring --force, got %v", err)
	}
	forceJSON := run(t, root, "skill", "install", "--dir", customBase, "--lang", "zh-CN", "--force", "--json")
	var forceRep ops.SkillInstallReport
	if err := json.Unmarshal([]byte(forceJSON), &forceRep); err != nil || !forceRep.ReplacedLink || forceRep.Status != "installed" {
		t.Fatalf("expected --force to replace symlink, got %v %+v", err, forceRep)
	}
}
