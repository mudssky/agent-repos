package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/links"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func seedRuntimeWorkspace(t *testing.T) (base, root, runtimeA, runtimeB string) {
	t.Helper()
	base = setup(t)
	root = seed(t, base, "ws")
	normalApp := seed(t, base, "app-src")
	mustGit(t, root, "clone", "-q", normalApp, filepath.Join(root, "apps", "normal"))

	runtimeA = seed(t, base, "runtime-a")
	runtimeB = seed(t, base, "runtime-b")

	// Set up bare upstreams so sync/push/plan tests can exercise real tracking branches.
	for _, pair := range []struct {
		dir  string
		name string
	}{
		{root, "ws-origin.git"},
		{filepath.Join(root, "apps", "normal"), "normal-origin.git"},
		{runtimeA, "runtime-a-origin.git"},
		{runtimeB, "runtime-b-origin.git"},
	} {
		bare := filepath.Join(base, pair.name)
		mustGit(t, base, "init", "-q", "--bare", bare)
		if _, err := runGitAllowFail(pair.dir, "remote", "set-url", "origin", bare); err != nil {
			mustGit(t, pair.dir, "remote", "add", "origin", bare)
		}
		mustGit(t, pair.dir, "push", "-q", "-u", "origin", "main")
	}

	write(t, root, ".gitignore", "/apps/normal/\n/agent-repos.local.yaml\n")
	write(t, root, "agent-repos.yaml", `version: 1
repos:
  apps/normal:
    url: `+filepath.Join(base, "normal-origin.git")+`
    tags: [app]
linkTemplates:
  live/agent-config/alpha:
    path:
      default: `+runtimeA+`
    desc: Alpha runtime config
    tags: [runtime, alpha]
  live/agent-config/beta:
    path:
      default: `+runtimeB+`
    desc: Beta runtime config
    tags: [runtime, beta]
  live/agent-config/missing-tool:
    path:
      default: `+filepath.Join(base, "does-not-exist")+`
    desc: Uninstalled runtime tool
    tags: [runtime]
groups:
  apps: [apps/*]
  runtime: [live/agent-config/*]
scripts:
  check:
    desc: Print marker
    cmd: "echo script-ran"
`)
	mustGit(t, root, "add", ".gitignore", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "chore: setup workspace with linkTemplates")
	mustGit(t, root, "push", "-q", "origin", "main")
	return base, root, runtimeA, runtimeB
}

func runGitAllowFail(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func TestRuntimeLinksLifecycleIsolationAndSafeRemoval(t *testing.T) {
	base, root, runtimeA, runtimeB := seedRuntimeWorkspace(t)

	// 1. Shared linkTemplates do NOT auto-activate external access.
	if listOut := run(t, root, "list"); strings.Contains(listOut, "live/agent-config/") {
		t.Fatalf("inactive linkTemplates must not appear in list:\n%s", listOut)
	}
	if _, err := runWithErr(root, "exec", "@runtime", "--", "echo", "hi"); err == nil || !strings.Contains(err.Error(), "no repositories match") {
		t.Fatalf("empty @runtime group must fail instead of falling back to whole workspace, got err=%v", err)
	}

	// 2. links apply --dry-run resolves in memory without touching disk or state cache.
	dryJSON := run(t, root, "links", "apply", "--dry-run", "--json")
	var dryRep links.ApplyReport
	if err := json.Unmarshal([]byte(dryJSON), &dryRep); err != nil {
		t.Fatalf("unmarshal dry-run report: %v\n%s", err, dryJSON)
	}
	if !dryRep.DryRun || !dryRep.Success || len(dryRep.Items) != 3 {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	stateFile, err := links.StateFilePath(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stateFile); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write state cache file %s", stateFile)
	}
	if _, err := os.Lstat(filepath.Join(root, "live", "agent-config", "alpha")); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create directory links")
	}

	// 3. links scan updates discovery cache without activating bindings.
	scanJSON := run(t, root, "links", "scan", "--json")
	var scanRep links.ScanReport
	if err := json.Unmarshal([]byte(scanJSON), &scanRep); err != nil {
		t.Fatalf("unmarshal scan report: %v\n%s", err, scanJSON)
	}
	if len(scanRep.Entries) != 3 {
		t.Fatalf("expected 3 scanned entries, got %+v", scanRep.Entries)
	}
	var missingCheckedAt string
	for _, e := range scanRep.Entries {
		if e.Active {
			t.Fatalf("links scan must not auto-activate entry %s", e.Key)
		}
		if e.Key == "live/agent-config/missing-tool" {
			if e.Status != links.StatusMissing || e.CheckedAt == nil {
				t.Fatalf("expected missing-tool status=missing with checkedAt, got %+v", e)
			}
			missingCheckedAt = e.CheckedAt.Format("2006-01-02T15:04:05.999999999Z07:00")
		}
		if (e.Key == "live/agent-config/alpha" || e.Key == "live/agent-config/beta") && e.Status != links.StatusAvailable {
			t.Fatalf("expected %s status=available, got %+v", e.Key, e)
		}
	}
	// Daily `links list --all` reads cached missing status without re-probing disk.
	cachedListJSON := run(t, root, "links", "list", "--all", "--json")
	var cachedEntries []links.ListEntry
	if err := json.Unmarshal([]byte(cachedListJSON), &cachedEntries); err != nil {
		t.Fatal(err)
	}
	for _, e := range cachedEntries {
		if e.Key == "live/agent-config/missing-tool" {
			if e.Status != links.StatusMissing || e.CheckedAt == nil || e.CheckedAt.Format("2006-01-02T15:04:05.999999999Z07:00") != missingCheckedAt {
				t.Fatalf("links list --all should reuse cached missing check time, got %+v", e)
			}
		}
	}

	// 4. links apply activates available links, skips missing without blocking, writes .git/info/exclude,
	//    and keeps parent workspace git status completely clean.
	applyJSON := run(t, root, "links", "apply", "--json")
	var applyRep links.ApplyReport
	if err := json.Unmarshal([]byte(applyJSON), &applyRep); err != nil {
		t.Fatalf("unmarshal apply report: %v\n%s", err, applyJSON)
	}
	if !applyRep.Success || !applyRep.ExcludeSynced {
		t.Fatalf("expected successful apply with excludeSynced=true, got %+v", applyRep)
	}
	if st := mustGit(t, root, "status", "--porcelain"); st != "" {
		t.Fatalf("parent workspace git status must remain clean after links apply, got:\n%s", st)
	}

	// 5. Editing files and running scripts via the mounted entry matches the real repository,
	//    and entering the mounted directory stops root resolution at the runtime repo boundary.
	alphaMount := filepath.Join(root, "live", "agent-config", "alpha")
	write(t, alphaMount, "config.toml", "model = \"test\"\n")
	rawReal, err := os.ReadFile(filepath.Join(runtimeA, "config.toml"))
	if err != nil || string(rawReal) != "model = \"test\"\n" {
		t.Fatalf("file written through mount must appear in real repo: err=%v content=%q", err, string(rawReal))
	}
	if stMount, stReal := mustGit(t, alphaMount, "status", "--porcelain"), mustGit(t, runtimeA, "status", "--porcelain"); stMount != stReal || !strings.Contains(stMount, "config.toml") {
		t.Fatalf("git status mismatch mount=%q real=%q", stMount, stReal)
	}
	if resolvedRoot := strings.TrimSpace(run(t, alphaMount, "root")); filepath.Clean(resolvedRoot) != filepath.Clean(alphaMount) {
		// ResolveBoundedRoot with -C is explicit; verify implicit upward discovery from inside mount.
		t.Fatalf("explicit -C root mismatch: %q vs %q", resolvedRoot, alphaMount)
	}
	t.Run("inside-mount-root-boundary", func(t *testing.T) {
		t.Chdir(alphaMount)
		c := NewCommand()
		c.SetArgs([]string{"root"})
		var rootBuf strings.Builder
		c.SetOut(&rootBuf)
		if err := c.Execute(); err != nil {
			t.Fatal(err)
		}
		gotInMountRoot, _ := filepath.EvalSymlinks(strings.TrimSpace(rootBuf.String()))
		realA, _ := filepath.EvalSymlinks(runtimeA)
		if filepath.Clean(gotInMountRoot) != filepath.Clean(realA) {
			t.Fatalf("running inside runtime link should stay at runtime repo boundary %q, got %q", realA, gotInMountRoot)
		}
	})

	// 6. Explicit policy boundaries:
	//    - list & status include active runtime links;
	//    - unscoped exec/plan/commit/sync/catalog/search exclude explicit runtime links;
	//    - explicit @runtime and live/agent-config/alpha include them (once per real repo).
	listOut := run(t, root, "list")
	for _, want := range []string{"apps/normal", "live/agent-config/alpha", "live/agent-config/beta"} {
		if !strings.Contains(listOut, want) {
			t.Fatalf("list should show %q:\n%s", want, listOut)
		}
	}
	if strings.Contains(listOut, "missing-tool") {
		t.Fatalf("inactive missing-tool must not appear in list:\n%s", listOut)
	}
	statusOut := run(t, root, "status")
	if !strings.Contains(statusOut, "live/agent-config/alpha") {
		t.Fatalf("status should show active runtime link:\n%s", statusOut)
	}

	// Unscoped exec & --dirty exec & '!apps/normal' exec must NOT hit explicit runtime repos.
	execAll := run(t, root, "exec", "--json", "--", "git", "rev-parse", "--show-toplevel")
	if strings.Contains(execAll, "live/agent-config/alpha") || strings.Contains(execAll, "live/agent-config/beta") {
		t.Fatalf("unscoped exec must exclude explicit runtime links:\n%s", execAll)
	}
	execDirty := run(t, root, "exec", "--dirty", "--json", "--", "git", "status", "--porcelain")
	if strings.Contains(execDirty, "live/agent-config/alpha") {
		t.Fatalf("--dirty without positive selector must exclude explicit runtime links:\n%s", execDirty)
	}
	execExclude := run(t, root, "exec", "!apps/normal", "--json", "--", "git", "rev-parse", "--show-toplevel")
	if strings.Contains(execExclude, "live/agent-config/alpha") {
		t.Fatalf("exclude-only selector must exclude explicit runtime links:\n%s", execExclude)
	}

	// Unscoped plan must exclude explicit runtime links (so dirty runtimeA doesn't block workspace sync).
	planOut := run(t, root, "plan", "--json")
	if strings.Contains(planOut, "live/agent-config/alpha") {
		t.Fatalf("unscoped plan must exclude explicit runtime links:\n%s", planOut)
	}

	// Unscoped catalog must exclude explicit runtime links.
	catOut := run(t, root, "catalog", "--json")
	if strings.Contains(catOut, "live/agent-config/alpha") {
		t.Fatalf("unscoped catalog must exclude explicit runtime links:\n%s", catOut)
	}

	// Explicit @runtime hits alpha and beta exactly once each.
	execRuntime := run(t, root, "exec", "@runtime", "--json", "--", "git", "rev-parse", "--show-toplevel")
	if strings.Count(execRuntime, `"live/agent-config/alpha"`) != 1 || strings.Count(execRuntime, `"live/agent-config/beta"`) != 1 {
		t.Fatalf("expected @runtime exec to hit alpha and beta once each:\n%s", execRuntime)
	}
	if strings.Contains(execRuntime, `"apps/normal"`) {
		t.Fatalf("@runtime exec must not touch normal apps:\n%s", execRuntime)
	}

	// Unscoped search must NOT enter mounted runtime links; explicit @runtime search finds tracked/unignored files
	// and respects .gitignore inside the runtime repo.
	if _, err := exec.LookPath("rg"); err == nil {
		write(t, runtimeA, ".gitignore", "secret.local\n")
		write(t, runtimeA, "secret.local", "RUNTIME_ONLY_SECRET_TOKEN\n")
		write(t, runtimeA, "visible.txt", "RUNTIME_VISIBLE_MARKER\n")
		unscopedSearch := run(t, root, "search", "--json", "--", "RUNTIME_VISIBLE_MARKER")
		if !strings.Contains(unscopedSearch, `"matched": 0`) || strings.Contains(unscopedSearch, "visible.txt") || strings.Contains(unscopedSearch, "live/agent-config/alpha") {
			t.Fatalf("unscoped search must not traverse mounted runtime links:\n%s", unscopedSearch)
		}
		explicitSearch := run(t, root, "search", "@runtime", "--json", "--", "RUNTIME_VISIBLE_MARKER")
		if !strings.Contains(explicitSearch, "live/agent-config/alpha") || !strings.Contains(explicitSearch, "visible.txt") {
			t.Fatalf("explicit @runtime search should hit runtime link:\n%s", explicitSearch)
		}
		ignoredSearch := run(t, root, "search", "@runtime", "--json", "--", "RUNTIME_ONLY_SECRET_TOKEN")
		if strings.Contains(ignoredSearch, "secret.local") {
			t.Fatalf("explicit runtime search must respect runtime repo .gitignore:\n%s", ignoredSearch)
		}
	}

	// Adopt must not report mounted runtime links as unmanaged repositories.
	adoptOut := run(t, root, "adopt", "--dry-run", "--json")
	if strings.Contains(adoptOut, "live/agent-config") {
		t.Fatalf("adopt must ignore managed runtime links:\n%s", adoptOut)
	}

	// 7. Install missing tool later -> targeted refresh & apply activates only that key without affecting others.
	lateDir := seed(t, base, "does-not-exist")
	_ = lateDir
	scanSingle := run(t, root, "links", "scan", "live/agent-config/missing-tool", "--json")
	if !strings.Contains(scanSingle, `"status": "available"`) {
		t.Fatalf("targeted scan after installing tool should detect available:\n%s", scanSingle)
	}
	applySingle := run(t, root, "links", "apply", "live/agent-config/missing-tool", "--json")
	if !strings.Contains(applySingle, `"action": "activate"`) {
		t.Fatalf("targeted apply should activate newly installed tool:\n%s", applySingle)
	}

	// 8. Safe removal: dry-run does not delete mount; real remove cleans mount & exclude while preserving
	//    uncommitted changes in the target repository.
	rmDry := run(t, root, "links", "remove", "live/agent-config/alpha", "--dry-run", "--json")
	if !strings.Contains(rmDry, `"action": "remove"`) {
		t.Fatalf("unexpected remove dry-run:\n%s", rmDry)
	}
	if _, err := os.Lstat(alphaMount); err != nil {
		t.Fatalf("remove --dry-run must not delete mount: %v", err)
	}
	rmOut := run(t, root, "links", "rm", "live/agent-config/alpha", "--json")
	if !strings.Contains(rmOut, `"mountRemoved": true`) {
		t.Fatalf("expected mountRemoved=true on links rm:\n%s", rmOut)
	}
	if _, err := os.Lstat(alphaMount); !os.IsNotExist(err) {
		t.Fatalf("expected alpha mount deleted after links rm")
	}
	// Target repo uncommitted file must remain completely untouched.
	if data, err := os.ReadFile(filepath.Join(runtimeA, "config.toml")); err != nil || string(data) != "model = \"test\"\n" {
		t.Fatalf("links remove must never touch target repo files: err=%v data=%q", err, string(data))
	}
	// Beta remains mounted and active.
	if _, err := os.Lstat(filepath.Join(root, "live", "agent-config", "beta")); err != nil {
		t.Fatalf("removing alpha must not affect beta mount: %v", err)
	}
	if runtimeB == "" {
		t.Fatal("unreachable")
	}
}

func TestRuntimeLinksOverridesConflictsDriftRebindAndLegacyCompat(t *testing.T) {
	t.Parallel()
	base, root, runtimeA, runtimeB := seedRuntimeWorkspace(t)
	customRepo := seed(t, base, "custom-alpha")
	legacyRepo := seed(t, base, "legacy-ext")

	// 1. Local override: custom path for alpha, disabled for beta, plus legacy local link.
	write(t, root, "agent-repos.local.yaml", `linkOverrides:
  live/agent-config/alpha:
    path: `+customRepo+`
  live/agent-config/beta:
    enabled: false
links:
  external/legacy: `+legacyRepo+`
`)
	applyJSON := run(t, root, "links", "apply", "--json")
	var rep links.ApplyReport
	if err := json.Unmarshal([]byte(applyJSON), &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.Success {
		t.Fatalf("expected apply success with override+disabled:\n%s", applyJSON)
	}
	realCustom, _ := filepath.EvalSymlinks(customRepo)
	for _, it := range rep.Items {
		switch it.Key {
		case "live/agent-config/alpha":
			if it.HitLayer != links.HitLayerOverride || filepath.Clean(it.RealPath) != filepath.Clean(realCustom) {
				t.Fatalf("expected alpha to use override path %s, got %+v", realCustom, it)
			}
		case "live/agent-config/beta":
			if it.Action != "skip_disabled" || it.Status != links.StatusDisabled {
				t.Fatalf("expected beta skipped as disabled, got %+v", it)
			}
		}
	}
	// Legacy local links continue to work alongside linkTemplates.
	if listOut := run(t, root, "list"); !strings.Contains(listOut, "external/legacy") {
		t.Fatalf("legacy local link must remain visible in list:\n%s", listOut)
	}

	// 2. State cache deleted -> existing symlink pointing to same real Git root cleanly rebinds on apply.
	stateFile, err := links.StateFilePath(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(stateFile); err != nil {
		t.Fatal(err)
	}
	rebindDry := run(t, root, "links", "apply", "live/agent-config/alpha", "--dry-run", "--json")
	if !strings.Contains(rebindDry, `"action": "rebind"`) {
		t.Fatalf("expected rebind action when state cache was lost but symlink matches target:\n%s", rebindDry)
	}
	run(t, root, "links", "apply", "live/agent-config/alpha")

	// 3. Invalid override path must report error and NEVER fall back to shared template default (runtimeA).
	write(t, root, "agent-repos.local.yaml", `linkOverrides:
  live/agent-config/alpha:
    path: `+filepath.Join(base, "nonexistent-override")+`
  live/agent-config/beta:
    enabled: false
`)
	// Active binding became stale because override changed -> read-only status succeeds & flags stale,
	// while operational exec on that link refuses to run!
	statusJSON := run(t, root, "status", "--json")
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(statusJSON), &repos); err != nil {
		t.Fatal(err)
	}
	foundStale := false
	for _, r := range repos {
		if r.Path == "live/agent-config/alpha" && r.LinkStatus == links.StatusStale {
			foundStale = true
		}
	}
	if !foundStale {
		t.Fatalf("expected alpha marked stale in status --json after override change:\n%s", statusJSON)
	}
	if _, err := runWithErr(root, "exec", "live/agent-config/alpha", "--", "echo", "nope"); err == nil {
		t.Fatalf("exec on stale runtime link must fail")
	}
	badApplyOut, badApplyErr := runWithErr(root, "links", "apply", "live/agent-config/alpha", "--json")
	if badApplyErr == nil || !strings.Contains(badApplyOut, "local override path does not exist") {
		t.Fatalf("invalid local override must fail without falling back to default (%s): err=%v out=%s", runtimeA, badApplyErr, badApplyOut)
	}

	// 4. Restore valid override, then simulate drift by retargeting symlink to another repo (runtimeB).
	write(t, root, "agent-repos.local.yaml", `linkOverrides:
  live/agent-config/alpha:
    path: `+customRepo+`
  live/agent-config/beta:
    enabled: false
`)
	run(t, root, "links", "apply", "live/agent-config/alpha")
	alphaMount := filepath.Join(root, "live", "agent-config", "alpha")
	assertUnixSymlinkDriftHandling(t, root, alphaMount, runtimeB, realCustom)

	// 5. Real directory occupying mount path blocks apply cleanly.
	betaMount := filepath.Join(root, "live", "agent-config", "beta")
	if err := os.MkdirAll(betaMount, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, root, "agent-repos.local.yaml", `linkOverrides:
  live/agent-config/alpha:
    path: `+customRepo+`
`)
	occOut, occErr := runWithErr(root, "links", "apply", "live/agent-config/beta", "--json")
	if occErr == nil || !strings.Contains(occOut, "already exists and is not a link") {
		t.Fatalf("expected occupied real directory conflict: err=%v out=%s", occErr, occOut)
	}

	// 6. Legacy local links conflicting with shared linkTemplates key must error instead of shadowing.
	write(t, root, "agent-repos.local.yaml", `links:
  live/agent-config/alpha: `+customRepo+`
`)
	if _, err := runWithErr(root, "links", "list"); err == nil || !strings.Contains(err.Error(), "conflicts between shared linkTemplates and local links") {
		t.Fatalf("expected conflict error when legacy links uses a linkTemplates key, got %v", err)
	}
}

func assertUnixSymlinkDriftHandling(t *testing.T, root, alphaMount, runtimeB, realCustom string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Remove(alphaMount); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(runtimeB, alphaMount); err != nil {
		t.Fatal(err)
	}
	// Read-only status still succeeds and marks alpha as drifted.
	stOut := run(t, root, "status", "--json")
	if !strings.Contains(stOut, `"linkStatus": "drifted"`) {
		t.Fatalf("expected drifted linkStatus in status --json:\n%s", stOut)
	}
	// Operational command targeting drifted link must block.
	if _, err := runWithErr(root, "exec", "live/agent-config/alpha", "--", "echo", "blocked"); err == nil {
		t.Fatalf("expected exec to block on drifted runtime link")
	}
	// Doctor reports drifted error.
	docOut, docErr := runWithErr(root, "links", "doctor", "--json")
	if docErr == nil || !strings.Contains(docOut, "drifted_binding") {
		t.Fatalf("expected links doctor to report drifted_binding: err=%v out=%s", docErr, docOut)
	}
	// Safe remove refuses to delete symlink that no longer points to bound repository.
	rmOut, rmErr := runWithErr(root, "links", "remove", "live/agent-config/alpha", "--json")
	if rmErr == nil || !strings.Contains(rmOut, `"action": "conflict"`) {
		t.Fatalf("expected links remove to refuse drifted foreign symlink: err=%v out=%s", rmErr, rmOut)
	}
	// Restore expected symlink so cleanup/subsequent checks stay tidy.
	_ = os.Remove(alphaMount)
	_ = os.Symlink(realCustom, alphaMount)
}

func TestRuntimeLinksHookPolicyAndVirtualMount(t *testing.T) {
	t.Parallel()
	base, root, runtimeA, _ := seedRuntimeWorkspace(t)
	_ = base

	// Configure a workspace-wide hookPolicy with match: { all: true } and mount: false on beta.
	write(t, root, ".lefthook.policy.yml", "pre-commit:\n  commands:\n    noop:\n      run: echo ok\n")
	write(t, root, "agent-repos.yaml", `version: 1
hookPolicies:
  - name: workspace-all
    match:
      all: true
    lefthook: .lefthook.policy.yml
repos:
  apps/normal:
    url: `+filepath.Join(base, "normal-origin.git")+`
linkTemplates:
  live/agent-config/alpha:
    path: `+runtimeA+`
    mount: false
    tags: [runtime]
groups:
  runtime: [live/agent-config/*]
`)

	applyOut := run(t, root, "links", "apply", "--json")
	if !strings.Contains(applyOut, `"mountKind": "virtual"`) {
		t.Fatalf("expected mountKind=virtual when mount: false:\n%s", applyOut)
	}
	if _, err := os.Lstat(filepath.Join(root, "live", "agent-config", "alpha")); !os.IsNotExist(err) {
		t.Fatalf("mount: false must not create a directory link on disk")
	}

	// Unscoped `hooks status` and `match: { all: true }` must NOT apply to explicit runtime link.
	hooksOut := run(t, root, "hooks", "status", "--json")
	if strings.Contains(hooksOut, "live/agent-config/alpha") {
		t.Fatalf("unscoped hooks status must exclude explicit runtime link:\n%s", hooksOut)
	}
	hooksRuntime := run(t, root, "hooks", "status", "@runtime", "--json")
	if strings.Contains(hooksRuntime, "workspace-all") {
		t.Fatalf("hookPolicy match.all=true must not match explicit runtime link:\n%s", hooksRuntime)
	}
}

func TestRuntimeLinksRejectNonGitRootDuplicateRealPathAndKeepSubmodulesIntact(t *testing.T) {
	t.Parallel()
	base, root, runtimeA, _ := seedRuntimeWorkspace(t)

	// Add a real Git submodule to verify links apply/remove never mutate submodules.
	subSrc := seed(t, base, "sub-src")
	mustGit(t, root, "submodule", "add", "-q", subSrc, "libs/submod")
	mustGit(t, root, "commit", "-qm", "chore: add submodule")
	subHeadBefore := mustGit(t, filepath.Join(root, "libs", "submod"), "rev-parse", "HEAD")

	// Prepare a subdirectory inside runtimeA (not exact Git root) and a plain non-git directory.
	subDirInsideRepo := filepath.Join(runtimeA, "nested-dir")
	if err := os.MkdirAll(subDirInsideRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	plainDir := filepath.Join(base, "plain-non-git")
	if err := os.MkdirAll(plainDir, 0o755); err != nil {
		t.Fatal(err)
	}

	write(t, root, "agent-repos.yaml", `version: 1
repos:
  apps/normal:
    url: `+filepath.Join(base, "normal-origin.git")+`
linkTemplates:
  live/a-good:
    path: `+runtimeA+`
  live/z-dup:
    path: `+runtimeA+`
  live/subdir:
    path: `+subDirInsideRepo+`
  live/not-a-repo:
    path: `+plainDir+`
`)
	applyOut, applyErr := runWithErr(root, "links", "apply", "--json")
	if applyErr == nil {
		t.Fatalf("expected apply error for duplicate/subdir/non-git targets:\n%s", applyOut)
	}
	var rep links.ApplyReport
	if err := json.Unmarshal([]byte(applyOut), &rep); err != nil {
		t.Fatalf("unmarshal apply output: %v\n%s", err, applyOut)
	}
	actions := map[string]string{}
	for _, it := range rep.Items {
		actions[it.Key] = it.Action
	}
	if actions["live/a-good"] != "activate" {
		t.Fatalf("expected live/a-good activated (alphabetically first), got %+v", actions)
	}
	if actions["live/z-dup"] != "conflict" {
		t.Fatalf("expected duplicate real path live/z-dup rejected as conflict, got %+v", actions)
	}
	if actions["live/subdir"] != "error" || actions["live/not-a-repo"] != "error" {
		t.Fatalf("expected non-git-root targets rejected as error, got %+v", actions)
	}

	// Submodule HEAD and status remain untouched after links apply and links remove.
	run(t, root, "links", "remove", "live/a-good")
	if got := mustGit(t, filepath.Join(root, "libs", "submod"), "rev-parse", "HEAD"); got != subHeadBefore {
		t.Fatalf("submodule HEAD mutated: before=%s after=%s", subHeadBefore, got)
	}
}

func TestLinkTemplateKindDirValidation(t *testing.T) {
	t.Parallel()
	base := setup(t)
	root := seed(t, base, "ws-dir-validate")

	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "invalid kind",
			yaml:    "version: 1\nlinkTemplates:\n  live/dot_agents:\n    kind: symlink\n    path: ~/.agents\n",
			wantErr: "invalid link kind",
		},
		{
			name:    "dir with branch",
			yaml:    "version: 1\nlinkTemplates:\n  live/dot_agents:\n    kind: dir\n    path: ~/.agents\n    branch: main\n",
			wantErr: "branch and remote are not allowed",
		},
		{
			name:    "dir with remote",
			yaml:    "version: 1\nlinkTemplates:\n  live/dot_agents:\n    kind: dir\n    path: ~/.agents\n    remote: origin\n",
			wantErr: "branch and remote are not allowed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			write(t, root, "agent-repos.yaml", tc.yaml)
			if _, err := runWithErr(root, "links", "list", "--all"); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestDirLinkLifecycleSearchSyncAndDoctor(t *testing.T) {
	t.Parallel()
	base, root, _, _ := seedRuntimeWorkspace(t)

	agentsDir := filepath.Join(base, "dot-agents-home")
	if err := os.MkdirAll(filepath.Join(agentsDir, "skills", "hello"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, agentsDir, "skills/hello/SKILL.md", "# Hello Skill\nunique_dir_link_token_999\n")
	write(t, agentsDir, ".skill-lock.json", `{"version": 1}`+"\n")

	// Add a kind: dir link alongside a kind: repo link pointing to the same non-Git dir to ensure no silent downgrade.
	write(t, root, "agent-repos.yaml", `version: 1
repos:
  apps/normal:
    url: `+filepath.Join(base, "normal-origin.git")+`
    tags: [app]
linkTemplates:
  live/dot_agents:
    kind: dir
    path:
      default: `+agentsDir+`
    desc: Shared global skills directory
    tags: [runtime, skills]
  live/should-fail-repo:
    path:
      default: `+agentsDir+`
groups:
  apps: [apps/*]
  runtime: [live/dot_agents]
`)

	// 1. links scan: kind: dir is available, kind: repo without .git stays strictly invalid.
	scanJSON := run(t, root, "links", "scan", "--json")
	var scanRep links.ScanReport
	if err := json.Unmarshal([]byte(scanJSON), &scanRep); err != nil {
		t.Fatalf("unmarshal scan: %v\n%s", err, scanJSON)
	}
	byKey := map[string]links.ListEntry{}
	for _, e := range scanRep.Entries {
		byKey[e.Key] = e
	}
	if byKey["live/dot_agents"].Kind != "dir" || byKey["live/dot_agents"].Status != links.StatusAvailable {
		t.Fatalf("expected live/dot_agents kind=dir available, got %+v", byKey["live/dot_agents"])
	}
	if byKey["live/should-fail-repo"].Status != links.StatusInvalid {
		t.Fatalf("expected kind: repo without .git to stay invalid, got %+v", byKey["live/should-fail-repo"])
	}

	// 2. links apply live/dot_agents activates mount and updates .git/info/exclude.
	applyJSON := run(t, root, "links", "apply", "live/dot_agents", "--json")
	var applyRep links.ApplyReport
	if err := json.Unmarshal([]byte(applyJSON), &applyRep); err != nil {
		t.Fatalf("unmarshal apply: %v\n%s", err, applyJSON)
	}
	if !applyRep.Success || len(applyRep.Items) != 1 || applyRep.Items[0].Action != "activate" || applyRep.Items[0].Kind != "dir" {
		t.Fatalf("unexpected apply report: %+v", applyRep)
	}
	if _, err := os.Lstat(filepath.Join(root, "live", "dot_agents")); err != nil {
		t.Fatalf("expected mounted dir link at live/dot_agents: %v", err)
	}

	// 3. links doctor live/dot_agents & links list table show kind=dir and healthy status.
	docJSON := run(t, root, "links", "doctor", "live/dot_agents", "--json")
	var docRep links.DoctorReport
	if err := json.Unmarshal([]byte(docJSON), &docRep); err != nil {
		t.Fatalf("unmarshal doctor: %v\n%s", err, docJSON)
	}
	if !docRep.OK || len(docRep.Issues) != 0 {
		t.Fatalf("expected clean links doctor for kind: dir, got %+v", docRep)
	}
	listTable := run(t, root, "links", "list")
	if !strings.Contains(listTable, "KIND") || !strings.Contains(listTable, "live/dot_agents") || !strings.Contains(listTable, "dir") {
		t.Fatalf("expected KIND column and dir entry in links list:\n%s", listTable)
	}

	// 4. status live/dot_agents succeeds without Git errors or no-upstream warnings.
	statusJSON := run(t, root, "status", "live/dot_agents", "--json")
	var statusRepos []workspace.Repository
	if err := json.Unmarshal([]byte(statusJSON), &statusRepos); err != nil {
		t.Fatalf("unmarshal status: %v\n%s", err, statusJSON)
	}
	if len(statusRepos) != 1 || statusRepos[0].LinkKind != "dir" || statusRepos[0].Missing || statusRepos[0].HasLinkProblem() {
		t.Fatalf("unexpected dir link status: %+v", statusRepos)
	}
	statusText := run(t, root, "--lang=en", "status", "live/dot_agents", "--plain")
	if !strings.Contains(statusText, "linked:dir") || !strings.Contains(statusText, "dir") || strings.Contains(statusText, "no upstream") {
		t.Fatalf("expected linked:dir and dir status without no-upstream:\n%s", statusText)
	}

	// 5. sync --skip-blocked and explicit sync @runtime skip dir links without error or Attention items.
	syncOut := run(t, root, "sync", "--skip-blocked", "@runtime", "--json")
	if !strings.Contains(syncOut, `"success": true`) || strings.Contains(syncOut, `"attention"`) {
		t.Fatalf("expected sync --skip-blocked @runtime to skip dir link cleanly:\n%s", syncOut)
	}

	// 6. hooks status on dir link reports none without errors.
	hooksOut := run(t, root, "hooks", "status", "live/dot_agents", "--json")
	if !strings.Contains(hooksOut, `"provider": "none"`) {
		t.Fatalf("expected hooks status provider=none for dir link:\n%s", hooksOut)
	}

	// 7. search finds tokens inside live/dot_agents, and root search excludes the mounted dir link.
	if _, err := exec.LookPath("rg"); err == nil {
		searchHit := run(t, root, "search", "live/dot_agents", "--", "unique_dir_link_token_999")
		if !strings.Contains(searchHit, "SKILL.md") || !strings.Contains(searchHit, "unique_dir_link_token_999") {
			t.Fatalf("expected search live/dot_agents to hit SKILL.md:\n%s", searchHit)
		}
		rootSearch := run(t, root, "search", ".", "--exact", "--", "unique_dir_link_token_999")
		if strings.Contains(rootSearch, "unique_dir_link_token_999") {
			t.Fatalf("expected root search to exclude mounted dir link live/dot_agents:\n%s", rootSearch)
		}
	}

	// 8. links remove removes symlink without touching target files.
	run(t, root, "links", "remove", "live/dot_agents")
	if _, err := os.Lstat(filepath.Join(root, "live", "dot_agents")); !os.IsNotExist(err) {
		t.Fatalf("expected live/dot_agents symlink removed")
	}
	if _, err := os.Stat(filepath.Join(agentsDir, "skills", "hello", "SKILL.md")); err != nil {
		t.Fatalf("expected target files untouched after links remove: %v", err)
	}
}
