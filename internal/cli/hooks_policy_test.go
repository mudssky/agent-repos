package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/ops"
)

func installMockLefthook(t *testing.T, dir string) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock lefthook test skipped on Windows")
	}
	logFile := filepath.Join(dir, "lefthook-calls.log")
	binPath := filepath.Join(dir, "mock-lefthook")
	script := fmt.Sprintf(`#!/usr/bin/env sh
set -eu
if [ "${1:-}" = "install" ]; then
  git_common="$(git rev-parse --path-format=absolute --git-common-dir)"
  mkdir -p "$git_common/hooks"
  cat > "$git_common/hooks/pre-commit" <<'EOF'
#!/usr/bin/env sh
# installed by mock lefthook
exit 0
EOF
  chmod +x "$git_common/hooks/pre-commit"
  printf 'install|%%s\n' "$PWD" >> %q
  exit 0
fi
printf 'run|stage=%%s|cfg=%%s|args=%%s|pwd=%%s\n' "${2:-}" "${LEFTHOOK_CONFIG:-}" "$*" "$PWD" >> %q
if [ -n "${LEFTHOOK_CONFIG:-}" ] && [ -f "${LEFTHOOK_CONFIG}" ]; then
  cat "${LEFTHOOK_CONFIG}" >> %q
fi
`, logFile, logFile, logFile)
	if err := os.WriteFile(binPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock lefthook: %v", err)
	}
	t.Setenv("AGENT_REPOS_LEFTHOOK_BIN", binPath)
	return binPath, logFile
}

func TestHookPoliciesZeroPollutionWorktreeExportAndDoctor(t *testing.T) {
	d := setupIsolated(t)
	_, callLog := installMockLefthook(t, d)

	goRemote := seed(t, d, "go-svc")
	tsRemote := seed(t, d, "ts-web")
	nativeRemote := seed(t, d, "native-githooks")
	standaloneRemote := seed(t, d, "standalone-lh")
	root := seed(t, d, "workspace")

	// ts-web carries its own local lefthook.yml that should be appended after workspace policies.
	write(t, tsRemote, "lefthook.yml", `pre-commit:
  commands:
    local-web:
      run: echo local-web-check
`)
	mustGit(t, tsRemote, "add", "lefthook.yml")
	mustGit(t, tsRemote, "commit", "-qm", "add local lefthook")

	// native-githooks has its own .githooks/ and should remain untouched by default.
	if err := os.MkdirAll(filepath.Join(nativeRemote, ".githooks"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nativeRemote, ".githooks", "pre-commit"), []byte("#!/usr/bin/env sh\nexit 0\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	mustGit(t, nativeRemote, "add", ".githooks/pre-commit")
	mustGit(t, nativeRemote, "commit", "-qm", "add .githooks")

	// standalone-lh is excluded from workspace policies and owns its own lefthook.yml.
	write(t, standaloneRemote, "lefthook.yml", `pre-commit:
  commands:
    solo:
      run: echo solo-check
`)
	mustGit(t, standaloneRemote, "add", "lefthook.yml")
	mustGit(t, standaloneRemote, "commit", "-qm", "add standalone lefthook")

	// Create workspace-level native lefthook policy fragments under .hooks/.
	if err := os.MkdirAll(filepath.Join(root, ".hooks"), 0o750); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, ".hooks"), "base.lefthook.yml", `pre-commit:
  parallel: true
  commands:
    secrets:
      run: echo base-secrets-v1
commit-msg:
  commands:
    msg-check:
      run: echo msg {1}
`)
	write(t, filepath.Join(root, ".hooks"), "go.lefthook.yml", `pre-commit:
  commands:
    gofmt:
      glob: "*.go"
      run: echo gofmt {staged_files}
      stage_fixed: true
`)

	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  branch: main
repos:
  apps/go-svc:
    url: %q
    tags: [go, backend]
  apps/ts-web:
    url: %q
    tags: [ts, web]
  tools/native:
    url: %q
    tags: [go]
  external/solo:
    url: %q
    tags: [solo]
groups:
  web: ["apps/ts-*"]
hookPolicies:
  - name: base
    match:
      all: true
      exclude: [".", "external/*"]
    lefthook: .hooks/base.lefthook.yml
  - name: go
    match:
      tags: [go]
    lefthook: .hooks/go.lefthook.yml
`, goRemote, tsRemote, nativeRemote, standaloneRemote))
	mustGit(t, root, "add", "agent-repos.yaml", ".hooks")
	mustGit(t, root, "commit", "-qm", "configure workspace hookPolicies")
	run(t, root, "init")

	// 1. Before install: hooks status should report inactive lefthook-policy / lefthook / githooks.
	var stBefore ops.HooksStatusReport
	if err := json.Unmarshal([]byte(run(t, root, "hooks", "status", "--json")), &stBefore); err != nil {
		t.Fatalf("unmarshal status before: %v", err)
	}
	byPath := map[string]ops.RepoHookStatus{}
	for _, item := range stBefore.Repositories {
		byPath[item.Path] = item
	}
	if byPath["apps/go-svc"].Provider != "lefthook-policy" || !byPath["apps/go-svc"].NeedsInstall ||
		!slices.Equal(byPath["apps/go-svc"].Policies, []string{"base", "go"}) ||
		!slices.Equal(byPath["apps/go-svc"].Stages, []string{"commit-msg", "pre-commit"}) {
		t.Fatalf("unexpected go-svc hook status before install: %+v", byPath["apps/go-svc"])
	}
	if byPath["apps/ts-web"].Provider != "lefthook-policy" || !slices.Equal(byPath["apps/ts-web"].Policies, []string{"base"}) {
		t.Fatalf("unexpected ts-web hook status before install: %+v", byPath["apps/ts-web"])
	}
	if byPath["tools/native"].Provider != "githooks" || !byPath["tools/native"].NeedsInstall {
		t.Fatalf("expected tools/native to preserve .githooks provider: %+v", byPath["tools/native"])
	}
	if byPath["external/solo"].Provider != "lefthook" || !byPath["external/solo"].NeedsInstall {
		t.Fatalf("expected external/solo to be inactive standalone lefthook: %+v", byPath["external/solo"])
	}

	// 2. Run `hooks install` across workspace.
	var inst ops.HooksInstallReport
	if err := json.Unmarshal([]byte(run(t, root, "hooks", "install", "--json")), &inst); err != nil {
		t.Fatalf("unmarshal install: %v", err)
	}
	instByPath := map[string]ops.RepoHookInstallResult{}
	for _, r := range inst.Results {
		instByPath[r.Path] = r
	}
	for _, p := range []string{"apps/go-svc", "apps/ts-web", "tools/native", "external/solo"} {
		if instByPath[p].Status != "installed" {
			t.Fatalf("expected %s installed, got %+v", p, instByPath[p])
		}
	}

	// 3. Zero-pollution verification: child repos must have completely clean git status.
	goDir := filepath.Join(root, "apps", "go-svc")
	tsDir := filepath.Join(root, "apps", "ts-web")
	if st := strings.TrimSpace(mustGit(t, goDir, "status", "--short")); st != "" {
		t.Fatalf("expected zero git diff in apps/go-svc after policy install, got:\n%s", st)
	}
	if st := strings.TrimSpace(mustGit(t, tsDir, "status", "--short")); st != "" {
		t.Fatalf("expected zero git diff in apps/ts-web after policy install, got:\n%s", st)
	}

	// Verify synthesized config for ts-web appends local lefthook.yml after workspace base policy.
	tsSynth, err := os.ReadFile(instByPath["apps/ts-web"].ConfigFile)
	if err != nil {
		t.Fatalf("read synthesized ts-web config: %v", err)
	}
	idxBase := strings.Index(string(tsSynth), filepath.Join(root, ".hooks", "base.lefthook.yml"))
	idxLocal := strings.Index(string(tsSynth), filepath.Join(tsDir, "lefthook.yml"))
	if idxBase < 0 || idxLocal < 0 || idxBase >= idxLocal {
		t.Fatalf("expected base policy before local lefthook.yml in extends:\n%s", string(tsSynth))
	}

	// 4. Real git commit in go-svc triggers pre-commit and commit-msg (with $1 commit message file).
	write(t, goDir, "main.go", "package main\n")
	mustGit(t, goDir, "add", "main.go")
	mustGit(t, goDir, "commit", "-qm", "feat: trigger hooks")
	logText, err := os.ReadFile(callLog)
	if err != nil {
		t.Fatalf("read mock lefthook log: %v", err)
	}
	if !strings.Contains(string(logText), "run|stage=pre-commit|cfg="+instByPath["apps/go-svc"].ConfigFile) {
		t.Fatalf("expected pre-commit LEFTHOOK_CONFIG invocation, got:\n%s", string(logText))
	}
	if !strings.Contains(string(logText), "run|stage=commit-msg|cfg="+instByPath["apps/go-svc"].ConfigFile) || !strings.Contains(string(logText), "COMMIT_EDITMSG") {
		t.Fatalf("expected commit-msg invocation with $1 COMMIT_EDITMSG passthrough, got:\n%s", string(logText))
	}

	// 5. LEFTHOOK=0 bypasses execution cleanly.
	_ = os.WriteFile(callLog, nil, 0o600)
	t.Setenv("LEFTHOOK", "0")
	write(t, goDir, "bypass.go", "package main\n")
	mustGit(t, goDir, "add", "bypass.go")
	mustGit(t, goDir, "commit", "-qm", "chore: bypass via LEFTHOOK=0")
	bypassLog, _ := os.ReadFile(callLog)
	if len(bypassLog) != 0 {
		t.Fatalf("expected zero mock lefthook calls under LEFTHOOK=0, got:\n%s", string(bypassLog))
	}
	t.Setenv("LEFTHOOK", "")

	// 6. Git worktree inherits managed shims automatically with zero extra install.
	wtDir := filepath.Join(d, "go-svc-wt")
	mustGit(t, goDir, "worktree", "add", "-b", "wt-branch", wtDir)
	write(t, wtDir, "wt.go", "package main\n")
	mustGit(t, wtDir, "add", "wt.go")
	mustGit(t, wtDir, "commit", "-qm", "feat: commit from worktree")
	wtLog, _ := os.ReadFile(callLog)
	if !strings.Contains(string(wtLog), "run|stage=pre-commit|cfg="+instByPath["apps/go-svc"].ConfigFile) {
		t.Fatalf("expected git worktree commit to invoke policy shim automatically, got:\n%s", string(wtLog))
	}

	// 7. Export standalone lefthook.yml for apps/ts-web (preview + --write + conflict guard).
	exportedYAML := run(t, root, "hooks", "export", "apps/go-svc")
	if !strings.Contains(exportedYAML, "base-secrets-v1") || !strings.Contains(exportedYAML, "gofmt") {
		t.Fatalf("expected merged base + go policies in exported YAML:\n%s", exportedYAML)
	}
	run(t, root, "hooks", "export", "apps/go-svc", "--write")
	writtenExport, err := os.ReadFile(filepath.Join(goDir, "lefthook.yml"))
	if err != nil || !strings.Contains(string(writtenExport), "gofmt") {
		t.Fatalf("expected written standalone lefthook.yml, err=%v", err)
	}
	if _, err := runWithErr(root, "hooks", "export", "apps/go-svc", "--write"); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected --force guard when lefthook.yml already exists, got %v", err)
	}
	_ = os.Remove(filepath.Join(goDir, "lefthook.yml"))

	// 8. Removing a stage from workspace policy cleans up stale managed shim on next install.
	write(t, filepath.Join(root, ".hooks"), "base.lefthook.yml", `pre-commit:
  commands:
    secrets:
      run: echo base-secrets-v2
`)
	run(t, root, "hooks", "install", "apps/go-svc")
	commitMsgShim := filepath.Join(goDir, ".git", "hooks", "commit-msg")
	if _, err := os.Stat(commitMsgShim); !os.IsNotExist(err) {
		t.Fatalf("expected stale commit-msg shim to be removed after policy update, stat err=%v", err)
	}

	// 9. Status after install shows all active; doctor warns clearly if lefthook binary is absent.
	var stAfter ops.HooksStatusReport
	if err := json.Unmarshal([]byte(run(t, root, "hooks", "status", "--json")), &stAfter); err != nil {
		t.Fatalf("unmarshal status after: %v", err)
	}
	for _, item := range stAfter.Repositories {
		if item.Path != "." && item.NeedsInstall {
			t.Fatalf("expected %s to be active after install, got %+v", item.Path, item)
		}
	}

	t.Setenv("AGENT_REPOS_LEFTHOOK_BIN", "")
	t.Setenv("PATH", filepath.Dir(mustLookGit(t)))
	var docRep ops.DoctorReport
	if err := json.Unmarshal([]byte(run(t, root, "doctor", "--json")), &docRep); err != nil {
		t.Fatalf("unmarshal doctor: %v", err)
	}
	foundMissingLH := false
	for _, chk := range docRep.Checks {
		if chk.Category == "hooks" && strings.Contains(chk.Summary, "lefthook binary not found") {
			foundMissingLH = true
		}
	}
	if !foundMissingLH {
		t.Fatalf("expected doctor warning for missing lefthook binary, got checks: %+v", docRep.Checks)
	}
}

func mustLookGit(t *testing.T) string {
	t.Helper()
	// Locate git so PATH can be stripped down to git's directory without lefthook.
	out := mustGit(t, t.TempDir(), "--exec-path")
	_ = out
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		cand := filepath.Join(dir, "git")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	t.Fatal("git binary not found on PATH")
	return ""
}
