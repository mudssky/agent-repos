package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/ops"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestSyncDefaultBestEffortConfigAndStrictPriorityOrdering(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	cleanRemote := seed(t, remotes, "clean")
	dirtyRemote := seed(t, remotes, "dirty")
	divRemote := seed(t, remotes, "diverged")
	missingARemote := seed(t, remotes, "missing-a")
	missingZRemote := seed(t, remotes, "missing-z")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/clean: {url: %q}
  apps/dirty: {url: %q}
  apps/diverged: {url: %q}
  tools/missing-a: {url: %q}
  tools/missing-z: {url: %q}
`, remotes, cleanRemote, dirtyRemote, divRemote, missingARemote, missingZRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	run(t, root, "init", "apps/clean", "apps/dirty", "apps/diverged")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")

	rootRemote := filepath.Join(remotes, "ws.git")
	mustGit(t, base, "init", "-q", "--bare", rootRemote)
	mustGit(t, root, "remote", "add", "origin", rootRemote)
	mustGit(t, root, "push", "-qu", "origin", "main")

	// 1. Only missing repos alongside clean repos: default `sync` succeeds, fast-forwards clean,
	// omits `Needs attention:` header, and folds missing into a single bottom footer line.
	wantCleanV2 := advance(t, cleanRemote, "clean-v2")
	out := run(t, root, "--lang", "en", "sync")
	if got := mustGit(t, filepath.Join(root, "apps", "clean"), "rev-parse", "HEAD"); got != wantCleanV2 {
		t.Fatalf("default sync did not fast-forward apps/clean: got %s want %s", got, wantCleanV2)
	}
	if strings.Contains(out, "Needs attention:") {
		t.Fatalf("default sync should not print Needs attention when only missing repos exist:\n%s", out)
	}
	if strings.Contains(out, "tools/missing-a") || strings.Contains(out, "tools/missing-z") {
		t.Fatalf("default sync should fold missing paths by default:\n%s", out)
	}
	if !strings.Contains(out, "2 uncloned repo(s) ignored") {
		t.Fatalf("expected folded missing footer in default sync:\n%s", out)
	}

	// -v expands missing paths beneath the footer line.
	verboseOut := run(t, root, "--lang", "en", "sync", "-v")
	if !strings.Contains(verboseOut, "tools/missing-a") || !strings.Contains(verboseOut, "tools/missing-z") {
		t.Fatalf("sync -v should expand folded missing paths:\n%s", verboseOut)
	}

	// 2. Introduce diverged + dirty repos and test sync.mode=strict + sync.missing=fail configuration.
	_ = advance(t, divRemote, "div-remote")
	_ = advance(t, filepath.Join(root, "apps", "diverged"), "div-local")
	write(t, filepath.Join(root, "apps", "dirty"), "wip.txt", "dirty\n")
	wantCleanV3 := advance(t, cleanRemote, "clean-v3")

	run(t, root, "config", "set", "sync.mode", "strict")
	run(t, root, "config", "set", "sync.missing", "fail")

	strictOut, strictErr := runWithErr(root, "--lang", "en", "sync")
	if strictErr == nil {
		t.Fatalf("expected sync.mode=strict to fail on blocked/missing repos, got:\n%s", strictOut)
	}
	if got := mustGit(t, filepath.Join(root, "apps", "clean"), "rev-parse", "HEAD"); got != wantCleanV2 {
		t.Fatalf("sync.mode=strict must not mutate apps/clean before failing")
	}
	// Verify strict failure priority order: diverged -> local_changes -> missing (ascending path).
	idxDiv := strings.Index(strictOut, "apps/diverged")
	idxDirty := strings.Index(strictOut, "apps/dirty")
	idxMissA := strings.Index(strictOut, "tools/missing-a")
	idxMissZ := strings.Index(strictOut, "tools/missing-z")
	if idxDiv < 0 || idxDirty < 0 || idxMissA < 0 || idxMissZ < 0 {
		t.Fatalf("expected all failed repos in strict output:\n%s", strictOut)
	}
	if idxDiv >= idxDirty || idxDirty >= idxMissA || idxMissA >= idxMissZ {
		t.Fatalf("expected strict failure priority order (diverged < dirty < missing-a < missing-z), got:\n%s", strictOut)
	}

	// --skip-blocked overrides sync.mode=strict, and sync.missing=skip restores skipping missing repos.
	run(t, root, "config", "set", "sync.missing", "skip")
	overrideOut := run(t, root, "--lang", "en", "sync", "--skip-blocked")
	if got := mustGit(t, filepath.Join(root, "apps", "clean"), "rev-parse", "HEAD"); got != wantCleanV3 {
		t.Fatalf("--skip-blocked should override sync.mode=strict and fast-forward apps/clean")
	}
	if !strings.Contains(overrideOut, "Needs attention:") || !strings.Contains(overrideOut, "2 uncloned repo(s) ignored") {
		t.Fatalf("expected attention and folded missing summary:\n%s", overrideOut)
	}
}

func TestUnifiedMissingFoldingAcrossPlanRunHooksAndDoctor(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	activeRemote := seed(t, remotes, "active")
	missingRemote := seed(t, remotes, "missing-svc")
	write(t, activeRemote, "agent-repos.yaml", "version: 1\nscripts:\n  ping: [\"echo\", \"pong\"]\n")
	mustGit(t, activeRemote, "add", "agent-repos.yaml")
	mustGit(t, activeRemote, "commit", "-qm", "add script")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/active: {url: %q}
  apps/missing-svc: {url: %q}
`, remotes, activeRemote, missingRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	run(t, root, "init", "apps/active")
	write(t, root, ".gitignore", "/apps/active/\n/apps/missing-svc/\n")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")

	rootRemote := filepath.Join(remotes, "ws.git")
	mustGit(t, base, "init", "-q", "--bare", rootRemote)
	mustGit(t, root, "remote", "add", "origin", rootRemote)
	mustGit(t, root, "push", "-qu", "origin", "main")

	// 1. plan: missing repo does NOT block sync or hijack Recommended away from normal actions.
	var pl workspace.PlanDocument
	if err := json.Unmarshal([]byte(run(t, root, "plan", "--json")), &pl); err != nil {
		t.Fatal(err)
	}
	if pl.Recommended == "init" || pl.Recommended == "init-sync" {
		t.Fatalf("plan should not let missing repos hide normal actions when checked-out repos exist: %+v", pl)
	}
	if len(pl.SyncBlockers) != 0 {
		t.Fatalf("missing repo should not appear in SyncBlockers: %+v", pl.SyncBlockers)
	}
	planText := run(t, root, "--lang", "en", "plan")
	if strings.Contains(planText, "apps/missing-svc") {
		t.Fatalf("plan text should fold missing repo path by default:\n%s", planText)
	}
	if !strings.Contains(planText, "1 uncloned repo(s) ignored") {
		t.Fatalf("plan text should print unified folded missing footer:\n%s", planText)
	}

	// 2. run -r --dry-run and execution: fold missing and script-not-defined skips at bottom.
	dryRunText := run(t, root, "--lang", "en", "run", "-r", "ping", "--dry-run")
	if strings.Contains(dryRunText, "apps/missing-svc") {
		t.Fatalf("run --dry-run should fold missing repo path:\n%s", dryRunText)
	}
	if !strings.Contains(dryRunText, "1 uncloned repo(s) ignored") {
		t.Fatalf("run --dry-run should print folded missing footer:\n%s", dryRunText)
	}
	runText := run(t, root, "--lang", "en", "run", "-r", "ping")
	if !strings.Contains(runText, "pong") || strings.Contains(runText, "apps/missing-svc") || !strings.Contains(runText, "1 uncloned repo(s) ignored") {
		t.Fatalf("unexpected run -r output:\n%s", runText)
	}

	// 3. hooks status & hooks install: fold missing repos at bottom, keep JSON full.
	hooksText := run(t, root, "--lang", "en", "hooks", "status")
	if strings.Contains(hooksText, "apps/missing-svc") || !strings.Contains(hooksText, "1 uncloned repo(s) ignored") {
		t.Fatalf("hooks status should fold missing repo:\n%s", hooksText)
	}
	hooksVerbose := run(t, root, "--lang", "en", "hooks", "status", "-v")
	if !strings.Contains(hooksVerbose, "apps/missing-svc") {
		t.Fatalf("hooks status -v should expand missing repo:\n%s", hooksVerbose)
	}
	var hooksJSON ops.HooksStatusReport
	if err := json.Unmarshal([]byte(run(t, root, "hooks", "status", "--json")), &hooksJSON); err != nil {
		t.Fatal(err)
	}
	foundMissingHook := false
	for _, r := range hooksJSON.Repositories {
		if r.Path == "apps/missing-svc" && r.Provider == "missing" {
			foundMissingHook = true
		}
	}
	if !foundMissingHook {
		t.Fatalf("hooks status --json must preserve missing repo: %+v", hooksJSON)
	}

	// 4. doctor: uncloned missing repos do not spam warnings, appear in DoctorReport.Missing, and fold in text.
	var docRep ops.DoctorReport
	if err := json.Unmarshal([]byte(run(t, root, "doctor", "--json")), &docRep); err != nil {
		t.Fatal(err)
	}
	if !docRep.OK || docRep.Warnings != 0 || len(docRep.Missing) != 1 || docRep.Missing[0] != "apps/missing-svc" {
		t.Fatalf("expected clean doctor report with Missing=[apps/missing-svc], got: %+v", docRep)
	}
	docText := run(t, root, "--lang", "en", "doctor")
	if strings.Contains(docText, "apps/missing-svc") || !strings.Contains(docText, "1 uncloned repo(s) ignored") {
		t.Fatalf("doctor text should fold missing repo:\n%s", docText)
	}
	docVerbose := run(t, root, "--lang", "en", "doctor", "-v")
	if !strings.Contains(docVerbose, "apps/missing-svc") {
		t.Fatalf("doctor -v should expand missing repo:\n%s", docVerbose)
	}
}
