package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestExplicitScanPolicyDeferAutoWakeAndSubmodulePinWake(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	activeRemote := seed(t, remotes, "active")
	forkRemote := seed(t, remotes, "fork")
	subRemote := seed(t, remotes, "refsub")

	root := seed(t, base, "ws")
	manifestYAML := fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
scanExplicit:
  - "reference/*"
repos:
  apps/active:
    url: %s
  reference/fork:
    url: %s
`, remotes, activeRemote, forkRemote)
	write(t, root, "agent-repos.yaml", manifestYAML)
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")

	// Also add a submodule under reference/refsub to test submodule HEAD!=pin auto-wake.
	mustGit(t, root, "-c", "protocol.file.allow=always", "submodule", "add", subRemote, "reference/refsub")
	mustGit(t, root, "commit", "-qm", "add reference submodule")

	// 1. Unscoped overview defers both reference/fork and reference/refsub, exits 0, and prints Deferred (2).
	ov := run(t, root, "--plain")
	if !strings.Contains(ov, "Deferred (2)") {
		t.Fatalf("expected unscoped overview to fold 2 deferred repos, got:\n%s", ov)
	}

	// 2. status --json marks both as scanDeferred=true; --clean must never include deferred repos.
	rawJSON := run(t, root, "status", "--json")
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(rawJSON), &repos); err != nil {
		t.Fatalf("parse status --json: %v\n%s", err, rawJSON)
	}
	deferredCount := 0
	for _, r := range repos {
		if strings.HasPrefix(r.Path, "reference/") {
			if !r.ScanDeferred || r.ScanPolicy != "explicit" {
				t.Fatalf("expected %s to be scanDeferred under explicit policy, got %+v", r.Path, r)
			}
			deferredCount++
		}
	}
	if deferredCount != 2 {
		t.Fatalf("expected 2 deferred repos in JSON, got %d", deferredCount)
	}

	cleanJSON := run(t, root, "status", "--clean", "--json")
	if strings.Contains(cleanJSON, "reference/fork") || strings.Contains(cleanJSON, "reference/refsub") {
		t.Fatalf("--clean must never include deferred explicit-scan repos, got:\n%s", cleanJSON)
	}

	// 3. list and catalog still include explicit-scan repositories.
	listOut := run(t, root, "list")
	if !strings.Contains(listOut, "reference/fork") || !strings.Contains(listOut, "reference/refsub") {
		t.Fatalf("list must include scan: explicit repos, got:\n%s", listOut)
	}

	// 4. Explicit selector and --all force real inspection.
	scopedJSON := run(t, root, "status", "reference/fork", "--json")
	var scoped []workspace.Repository
	if err := json.Unmarshal([]byte(scopedJSON), &scoped); err != nil {
		t.Fatal(err)
	}
	if len(scoped) != 1 || scoped[0].ScanDeferred || scoped[0].Branch != "main" {
		t.Fatalf("explicit status reference/fork must inspect real branch, got %+v", scoped)
	}
	allJSON := run(t, root, "status", "--all", "--json")
	if strings.Contains(allJSON, `"scanDeferred": true`) {
		t.Fatalf("status --all must inspect all deferred repos, got:\n%s", allJSON)
	}

	// 5. Auto-wake via lightweight .git/index change (git add) stays awake while dirty and re-defers when clean.
	forkDir := filepath.Join(root, "reference", "fork")
	stage(t, forkDir, "touch.txt", "edited\n")
	wokeOv := run(t, root, "--plain")
	if !strings.Contains(wokeOv, "reference/fork") || !strings.Contains(wokeOv, "staged") {
		t.Fatalf("expected git add in reference/fork to auto-wake unscoped overview, got:\n%s", wokeOv)
	}
	// Second unscoped run while still dirty must remain awake (KeepAwake=true).
	wokeOv2 := run(t, root, "--plain")
	if !strings.Contains(wokeOv2, "reference/fork") || !strings.Contains(wokeOv2, "staged") {
		t.Fatalf("expected dirty reference/fork to remain awake across runs, got:\n%s", wokeOv2)
	}
	// Clean it up -> next scan observes clean state and updates baseline; following run defers again.
	mustGit(t, forkDir, "reset", "-q", "HEAD", "--", "touch.txt")
	if err := os.Remove(filepath.Join(forkDir, "touch.txt")); err != nil {
		t.Fatal(err)
	}
	_ = run(t, root, "--plain") // observes clean state and clears KeepAwake
	quietOv := run(t, root, "--plain")
	if !strings.Contains(quietOv, "Deferred (2)") {
		t.Fatalf("expected reference/fork to return to deferred once clean, got:\n%s", quietOv)
	}

	// 6. Submodule pointer change (new commit in reference/refsub) auto-wakes unscoped overview.
	subDir := filepath.Join(root, "reference", "refsub")
	advance(t, subDir, "ahead-in-sub")
	subWokeOv := run(t, root, "--plain")
	if !strings.Contains(subWokeOv, "Snapshot differences") || !strings.Contains(subWokeOv, "reference/refsub") {
		t.Fatalf("expected submodule commit to auto-wake reference/refsub and surface snapshot diff, got:\n%s", subWokeOv)
	}

	// 7. Unscoped plan excludes untouched deferred repos safely without blocking.
	planOut := run(t, root, "plan", "--json")
	if strings.Contains(planOut, `"reference/fork"`) {
		t.Fatalf("unscoped plan should exclude untouched deferred reference/fork, got:\n%s", planOut)
	}
}

func TestLocalScanExplicitConfigOverrideAndGlobalRejection(t *testing.T) {
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	bigRemote := seed(t, remotes, "big")
	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/big:
    url: %s
`, remotes, bigRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "gitignore")

	// Machine-local agent-repos.local.yaml can mark apps/big as scan.explicit without editing tracked manifest.
	write(t, root, "agent-repos.local.yaml", "scan:\n  explicit:\n    - \"apps/big\"\n")
	ov := run(t, root, "--plain")
	if !strings.Contains(ov, "Deferred (1)") {
		t.Fatalf("expected local scan.explicit to defer apps/big, got:\n%s", ov)
	}
	// Running from inside apps/big wakes it automatically via cwd wakePaths.
	t.Chdir(filepath.Join(root, "apps", "big"))
	c := NewCommand()
	c.SetArgs([]string{"status", "--json"})
	var buf strings.Builder
	c.SetOut(&buf)
	if err := c.Execute(); err != nil {
		t.Fatalf("status from inside apps/big failed: %v", err)
	}
	if strings.Contains(buf.String(), `"scanDeferred": true`) {
		t.Fatalf("running inside apps/big should wake it automatically, got:\n%s", buf.String())
	}
}

func TestExplicitScanPolicyStaysDeferredOnExcludeAndStaticFilters(t *testing.T) {
	t.Parallel()
	base := setup(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	activeRemote := seed(t, remotes, "active")
	archiveRemote := seed(t, remotes, "old")
	refRemote := seed(t, remotes, "langfuse")

	root := seed(t, base, "ws")
	manifestYAML := fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
scanExplicit:
  - "archive/**"
  - "reference/**"
groups:
  archive: ["archive"]
  reference: ["reference"]
repos:
  apps/active:
    url: %s
    tags: [app, oss]
  archive/old:
    url: %s
    tags: [archive]
  reference/github/langfuse:
    url: %s
    tags: [reference, oss]
`, remotes, activeRemote, archiveRemote, refRemote)
	write(t, root, "agent-repos.yaml", manifestYAML)
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "add manifest")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignore clones")

	// Advance both active and reference remotes so any unintended fetch/sync is immediately observable.
	activeHeadBefore := mustGit(t, filepath.Join(root, "apps", "active"), "rev-parse", "HEAD")
	refHeadBefore := mustGit(t, filepath.Join(root, "reference", "github", "langfuse"), "rev-parse", "HEAD")
	activeRemoteHead := advance(t, activeRemote, "active-upstream-1")
	refRemoteHead := advance(t, refRemote, "ref-upstream-1")
	if activeHeadBefore == activeRemoteHead || refHeadBefore == refRemoteHead {
		t.Fatal("expected upstream remotes to advance past local clones")
	}

	// 1. Exclude-only selector (!@archive) must keep untouched scanExplicit reference repo deferred.
	statusJSON := run(t, root, "status", "!@archive", "--json")
	var statusRepos []workspace.Repository
	if err := json.Unmarshal([]byte(statusJSON), &statusRepos); err != nil {
		t.Fatalf("parse status !@archive --json: %v\n%s", err, statusJSON)
	}
	foundRef := false
	for _, r := range statusRepos {
		if r.Path == "reference/github/langfuse" {
			foundRef = true
			if !r.ScanDeferred {
				t.Fatalf("status !@archive must keep reference/github/langfuse deferred, got %+v", r)
			}
		}
	}
	if !foundRef {
		t.Fatalf("expected status !@archive to list deferred reference/github/langfuse, got %+v", statusRepos)
	}

	// 2. plan !@archive must exclude deferred reference repo.
	planOut := run(t, root, "plan", "!@archive", "--json")
	if strings.Contains(planOut, `"reference/github/langfuse"`) {
		t.Fatalf("plan !@archive must exclude deferred reference/github/langfuse, got:\n%s", planOut)
	}

	// 3. sync !@archive must sync active repo without fetching/fast-forwarding deferred reference repo.
	syncOut := run(t, root, "sync", "!@archive", "--json")
	if strings.Contains(syncOut, `"reference/github/langfuse"`) {
		t.Fatalf("sync !@archive must skip deferred reference/github/langfuse, got:\n%s", syncOut)
	}
	if got := mustGit(t, filepath.Join(root, "apps", "active"), "rev-parse", "HEAD"); got != activeRemoteHead {
		t.Fatalf("expected apps/active to fast-forward to %s, got %s", activeRemoteHead, got)
	}
	if got := mustGit(t, filepath.Join(root, "reference", "github", "langfuse"), "rev-parse", "HEAD"); got != refHeadBefore {
		t.Fatalf("expected deferred reference/github/langfuse HEAD to remain %s, got %s", refHeadBefore, got)
	}

	// 4. Static filter (--tag oss) without explicit path/group or --all must also keep reference deferred.
	activeRemoteHead2 := advance(t, activeRemote, "active-upstream-2")
	tagSyncOut := run(t, root, "sync", "--tag", "oss", "--json")
	if strings.Contains(tagSyncOut, `"reference/github/langfuse"`) {
		t.Fatalf("sync --tag oss must skip deferred reference/github/langfuse, got:\n%s", tagSyncOut)
	}
	if got := mustGit(t, filepath.Join(root, "apps", "active"), "rev-parse", "HEAD"); got != activeRemoteHead2 {
		t.Fatalf("expected apps/active to fast-forward to %s, got %s", activeRemoteHead2, got)
	}
	if got := mustGit(t, filepath.Join(root, "reference", "github", "langfuse"), "rev-parse", "HEAD"); got != refHeadBefore {
		t.Fatalf("expected deferred reference/github/langfuse HEAD to remain %s after --tag sync, got %s", refHeadBefore, got)
	}

	// 5. Explicit group/path selector or --all must wake and sync reference/github/langfuse.
	_ = run(t, root, "sync", "@reference", "--json")
	if got := mustGit(t, filepath.Join(root, "reference", "github", "langfuse"), "rev-parse", "HEAD"); got != refRemoteHead {
		t.Fatalf("expected explicit sync @reference to fast-forward reference/github/langfuse to %s, got %s", refRemoteHead, got)
	}
}
