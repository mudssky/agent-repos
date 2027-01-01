package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/gitx"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestSyncExplicitPolicySkipsNetworkSyncEvenWhenAwakeOrDirty(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	activeRemote := seed(t, remotes, "active")
	refRemote := seed(t, remotes, "langfuse")
	optInRemote := seed(t, remotes, "ref-optin")

	root := seed(t, base, "ws")
	manifestYAML := fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
scanExplicit:
  - "reference/**"
syncExplicit:
  - "reference/**"
groups:
  reference: ["reference"]
repos:
  apps/active:
    url: %s
    tags: [app, oss]
  reference/github/langfuse:
    url: %s
    tags: [reference, oss]
  reference/github/optin:
    url: %s
    sync: default
    scan: default
    tags: [reference, oss]
`, remotes, activeRemote, refRemote, optInRemote)
	write(t, root, "agent-repos.yaml", manifestYAML)
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")

	// Make reference/github/langfuse dirty and inspect it once so scanExplicit persists KeepAwake=true,
	// mirroring a reference repo with local edits that should still be skipped by default sync/fetch.
	refDir := filepath.Join(root, "reference", "github", "langfuse")
	write(t, refDir, "local-override.txt", "local config\n")
	_ = run(t, root, "status", "reference/github/langfuse", "--json")
	stOut := run(t, root, "status", "--json")
	if !strings.Contains(stOut, `"syncPolicy": "explicit"`) {
		t.Fatalf("expected status --json to report syncPolicy=explicit, got:\n%s", stOut)
	}
	if strings.Contains(stOut, `"scanDeferred": true`) {
		t.Fatalf("expected awakened dirty langfuse and scan:default optin not to be deferred, got:\n%s", stOut)
	}

	// Advance all three remotes so any unintended fetch/sync is immediately observable via origin/main.
	activeHead1 := advance(t, activeRemote, "active-1")
	refRemoteBefore := mustGit(t, refDir, "rev-parse", "refs/remotes/origin/main")
	refRemoteHead := advance(t, refRemote, "langfuse-1")
	optInHead1 := advance(t, optInRemote, "optin-1")

	// 1. plan --json must not let sync:explicit dirty repo appear in syncBlockers, and should mark it skipped.
	planJSON := run(t, root, "plan", "--json")
	var pl workspace.PlanDocument
	if err := json.Unmarshal([]byte(planJSON), &pl); err != nil {
		t.Fatalf("parse plan --json: %v\n%s", err, planJSON)
	}
	if _, blocked := pl.SyncBlockers["reference/github/langfuse"]; blocked {
		t.Fatalf("sync:explicit repo must not block unscoped plan sync: %+v", pl.SyncBlockers)
	}

	// 2. status --fetch must skip fetching sync:explicit repo while refreshing active & opt-in repos.
	_ = run(t, root, "status", "--fetch", "--json")
	if got := mustGit(t, refDir, "rev-parse", "refs/remotes/origin/main"); got != refRemoteBefore {
		t.Fatalf("unscoped status --fetch must not fetch sync:explicit repo (origin/main changed from %s to %s)", refRemoteBefore, got)
	}
	if got := mustGit(t, filepath.Join(root, "apps", "active"), "rev-parse", "refs/remotes/origin/main"); got != activeHead1 {
		t.Fatalf("expected status --fetch to refresh apps/active origin/main to %s, got %s", activeHead1, got)
	}

	// 3. Unscoped sync must fast-forward active & sync:default opt-in repo, skip sync:explicit repo without fetching,
	//    and report excludedSyncExplicit in JSON and text output.
	syncJSON := run(t, root, "sync", "--json")
	var rep workspace.ExecutionReport
	if err := json.Unmarshal([]byte(syncJSON), &rep); err != nil {
		t.Fatalf("parse sync --json: %v\n%s", err, syncJSON)
	}
	if rep.Summary == nil || rep.Summary.ExcludedSyncExplicit != 1 {
		t.Fatalf("expected excludedSyncExplicit=1 in sync summary, got %+v", rep.Summary)
	}
	if got := mustGit(t, filepath.Join(root, "apps", "active"), "rev-parse", "HEAD"); got != activeHead1 {
		t.Fatalf("expected apps/active at %s, got %s", activeHead1, got)
	}
	if got := mustGit(t, filepath.Join(root, "reference", "github", "optin"), "rev-parse", "HEAD"); got != optInHead1 {
		t.Fatalf("expected sync:default repo reference/github/optin at %s, got %s", optInHead1, got)
	}
	if got := mustGit(t, refDir, "rev-parse", "refs/remotes/origin/main"); got != refRemoteBefore {
		t.Fatalf("unscoped sync must not fetch sync:explicit repo (origin/main changed from %s to %s)", refRemoteBefore, got)
	}
	syncText := run(t, root, "--lang", "en", "sync")
	if !strings.Contains(syncText, "[sync:explicit] 1 sync:explicit repo(s) skipped") {
		t.Fatalf("expected [sync:explicit] footer in sync output, got:\n%s", syncText)
	}

	// 4. Unscoped pull and --tag filter must also skip sync:explicit repo.
	_ = run(t, root, "pull", "--tag", "oss", "--json")
	if got := mustGit(t, refDir, "rev-parse", "refs/remotes/origin/main"); got != refRemoteBefore {
		t.Fatalf("pull --tag oss must not fetch sync:explicit repo (origin/main changed from %s to %s)", refRemoteBefore, got)
	}

	// 5. Explicit path selector or --all must fetch and fast-forward (untracked local-override.txt does not overlap).
	_ = run(t, root, "sync", "reference/github/langfuse", "--json")
	if got := mustGit(t, refDir, "rev-parse", "HEAD"); got != refRemoteHead {
		t.Fatalf("explicit sync reference/github/langfuse should fast-forward to %s, got %s", refRemoteHead, got)
	}

	refRemoteHead2 := advance(t, refRemote, "langfuse-2")
	_ = run(t, root, "sync", "--all", "--json")
	if got := mustGit(t, refDir, "rev-parse", "HEAD"); got != refRemoteHead2 {
		t.Fatalf("sync --all should fast-forward sync:explicit repo to %s, got %s", refRemoteHead2, got)
	}
}

func TestLocalSyncExplicitOverrideAndGlobalRejection(t *testing.T) {
	base := setupIsolated(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	slowRemote := seed(t, remotes, "slow")
	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/slow:
    url: %s
`, remotes, slowRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "gitignore")

	// Machine-local agent-repos.local.yaml can skip syncing apps/slow without editing tracked manifest.
	write(t, root, "agent-repos.local.yaml", "sync:\n  explicit:\n    - \"apps/slow\"\n")
	slowDir := filepath.Join(root, "apps", "slow")
	beforeRef := mustGit(t, slowDir, "rev-parse", "refs/remotes/origin/main")
	nextHead := advance(t, slowRemote, "slow-upstream-1")

	syncJSON := run(t, root, "sync", "--json")
	if strings.Contains(syncJSON, `"apps/slow"`) {
		t.Fatalf("local sync.explicit should skip apps/slow in unscoped sync, got:\n%s", syncJSON)
	}
	if got := mustGit(t, slowDir, "rev-parse", "refs/remotes/origin/main"); got != beforeRef {
		t.Fatalf("local sync.explicit must prevent fetching apps/slow, origin/main became %s", got)
	}

	// Explicit selector still syncs it.
	_ = run(t, root, "sync", "apps/slow", "--json")
	if got := mustGit(t, slowDir, "rev-parse", "HEAD"); got != nextHead {
		t.Fatalf("explicit sync apps/slow should update to %s, got %s", nextHead, got)
	}

	// Global config must reject sync.explicit just like scan.explicit.
	globalCfg := os.Getenv("AGENT_REPOS_CONFIG")
	write(t, filepath.Dir(globalCfg), filepath.Base(globalCfg), "sync:\n  explicit:\n    - \"apps/slow\"\n")
	if _, err := runWithErr(root, "config", "list"); err == nil || !strings.Contains(err.Error(), "sync.explicit is only supported in workspace") {
		t.Fatalf("expected global config to reject sync.explicit, got err=%v", err)
	}
}

func TestGetAndManifestCloneCommands(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	appARemote := seed(t, remotes, "app-a")
	appBRemote := seed(t, remotes, "app-b")
	toolRemote := seed(t, remotes, "tool-x")
	refRemote := seed(t, remotes, "ref-y")

	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
lazy:
  - "reference/**"
scanExplicit:
  - "reference/**"
groups:
  tools: ["tools/*"]
repos:
  apps/a:
    url: %s
  apps/b:
    url: %s
  tools/x:
    url: %s
  reference/github/y:
    url: %s
`, remotes, appARemote, appBRemote, toolRemote, refRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")

	// 1. `agent-repos get apps/a` clones only apps/a.
	run(t, root, "get", "apps/a")
	if !gitx.Exists(filepath.Join(root, "apps", "a", ".git")) {
		t.Fatal("expected `get apps/a` to clone apps/a")
	}
	if gitx.Exists(filepath.Join(root, "apps", "b", ".git")) || gitx.Exists(filepath.Join(root, "tools", "x", ".git")) {
		t.Fatal("expected `get apps/a` not to clone unselected repositories")
	}

	// 2. `agent-repos clone @tools` clones manifest group @tools.
	run(t, root, "clone", "@tools")
	if !gitx.Exists(filepath.Join(root, "tools", "x", ".git")) {
		t.Fatal("expected `clone @tools` to clone tools/x")
	}
	if gitx.Exists(filepath.Join(root, "apps", "b", ".git")) {
		t.Fatal("expected `clone @tools` not to clone apps/b")
	}

	// 3. Passing URL-only flag (--ref) with manifest path returns a clear error.
	if _, err := runWithErr(root, "clone", "apps/b", "--ref"); err == nil || !strings.Contains(err.Error(), "only supported when cloning a remote repository URL") {
		t.Fatalf("expected URL-only flag error for `clone apps/b --ref`, got err=%v", err)
	}

	// 4. `agent-repos get` without args populates remaining non-lazy checkouts (apps/b) while keeping lazy reference uncloned.
	run(t, root, "get")
	if !gitx.Exists(filepath.Join(root, "apps", "b", ".git")) {
		t.Fatal("expected `get` to clone remaining non-lazy apps/b")
	}
	if gitx.Exists(filepath.Join(root, "reference", "github", "y", ".git")) {
		t.Fatal("expected `get` without --include-lazy to leave lazy reference/github/y uncloned")
	}

	// 5. `agent-repos get reference/github/y` (or `clone reference/github/y`) clones lazy repo on demand.
	out := run(t, root, "get", "reference/github/y", "--json")
	if !gitx.Exists(filepath.Join(root, "reference", "github", "y", ".git")) {
		t.Fatal("expected `get reference/github/y` to clone lazy repo on demand")
	}
	if !strings.Contains(out, `"branch": "main"`) {
		t.Fatalf("expected `get reference/github/y --json` to inspect cloned repo branch, got:\n%s", out)
	}
}
