package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mudssky/agent-repos/internal/config"
	"github.com/mudssky/agent-repos/internal/workspace"
)

func TestScanTTLCacheDisabledByDefaultHitFreshInvalidationAndWriteBypass(t *testing.T) {
	base := setupIsolated(t)
	remotes := filepath.Join(base, "remotes")
	if err := os.MkdirAll(remotes, 0o750); err != nil {
		t.Fatal(err)
	}
	appRemote := seed(t, remotes, "app")
	root := seed(t, base, "ws")
	write(t, root, "agent-repos.yaml", fmt.Sprintf(`version: 1
defaults:
  remote: local
  branch: main
remotes:
  local: %s
repos:
  apps/app:
    url: %s
`, remotes, appRemote))
	mustGit(t, root, "add", "agent-repos.yaml")
	mustGit(t, root, "commit", "-qm", "manifest")
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "gitignore")

	// 1. Default scan.cacheTTL is 0 (disabled): no scan-cache directory created, no cached flag.
	stateDir := os.Getenv("AGENT_REPOS_STATE_DIR")
	res, err := config.Resolve(root, nil)
	if err != nil || res.ScanCacheTTL != 0 {
		t.Fatalf("expected default scan.cacheTTL=0, got %s (err=%v)", res.ScanCacheTTL, err)
	}
	_ = run(t, root, "status", "--json")
	if _, statErr := os.Stat(filepath.Join(stateDir, "scan-cache")); !os.IsNotExist(statErr) {
		t.Fatalf("scan-cache directory must not be written when scan.cacheTTL=0")
	}

	// 2. Explicitly enabling scan.cacheTTL populates cache on run 1 and hits cache on run 2.
	run(t, root, "config", "set", "scan.cacheTTL", "2m")
	firstJSON := run(t, root, "status", "--json")
	if strings.Contains(firstJSON, `"scanCached": true`) {
		t.Fatalf("first run should be live scan, got:\n%s", firstJSON)
	}

	secondJSON := run(t, root, "status", "--json")
	var repos []workspace.Repository
	if err := json.Unmarshal([]byte(secondJSON), &repos); err != nil {
		t.Fatalf("unmarshal cached status JSON: %v\n%s", err, secondJSON)
	}
	if len(repos) != 2 || !repos[0].ScanCached || !repos[1].ScanCached || repos[0].ScanCachedAt.IsZero() {
		t.Fatalf("expected both repos to hit scan cache with timestamps, got %+v", repos)
	}

	// Overview and status text clearly label cached state.
	ov := run(t, root, "--plain")
	if !strings.Contains(ov, "Cached (2)") || !strings.Contains(ov, "--fresh") {
		t.Fatalf("expected overview to explicitly show Cached (2) and --fresh hint, got:\n%s", ov)
	}
	stText := run(t, root, "status")
	if !strings.Contains(stText, "cached ") {
		t.Fatalf("expected status table to annotate cached age, got:\n%s", stText)
	}

	// 3. --fresh bypasses cache and performs a live scan.
	freshJSON := run(t, root, "status", "--fresh", "--json")
	if strings.Contains(freshJSON, `"scanCached": true`) {
		t.Fatalf("--fresh must bypass scan cache, got:\n%s", freshJSON)
	}

	// 4. Lightweight .git/index mutation (git add) invalidates cache immediately even within TTL.
	appDir := filepath.Join(root, "apps", "app")
	stage(t, appDir, "staged.txt", "hello\n")
	afterAddJSON := run(t, root, "status", "--json")
	var afterAdd []workspace.Repository
	if err := json.Unmarshal([]byte(afterAddJSON), &afterAdd); err != nil {
		t.Fatal(err)
	}
	byPath := map[string]workspace.Repository{}
	for _, r := range afterAdd {
		byPath[r.Path] = r
	}
	if byPath["apps/app"].ScanCached || !byPath["apps/app"].Staged {
		t.Fatalf("expected git add in apps/app to invalidate cache immediately, got %+v", byPath["apps/app"])
	}
	if !byPath["."].ScanCached {
		t.Fatalf("expected untouched root repo to still hit cache, got %+v", byPath["."])
	}

	// 5. Write / planning commands ALWAYS bypass scan cache and inspect live Git state.
	planJSON := run(t, root, "plan", "--json")
	if strings.Contains(planJSON, `"scanCached": true`) {
		t.Fatalf("plan must never trust cached scan entries, got:\n%s", planJSON)
	}
	commitDryJSON := run(t, root, "commit", "--dry-run", "--json")
	if strings.Contains(commitDryJSON, `"scanCached": true`) {
		t.Fatalf("commit --dry-run must never trust cached scan entries, got:\n%s", commitDryJSON)
	}

	// 6. Env validation and shared manifest rejection.
	t.Setenv(config.EnvScanCacheTTL, "-10s")
	if _, err := resolveEffectiveScanSettings(root, 0, false, 0, false); err == nil {
		t.Fatalf("expected negative AGENT_REPOS_SCAN_CACHE_TTL to fail")
	}
	t.Setenv(config.EnvScanCacheTTL, "")

	write(t, root, "agent-repos.yaml", "version: 1\nscan:\n  cacheTTL: 2m\n")
	if _, err := workspace.Discover(root, false); err == nil {
		t.Fatalf("expected shared agent-repos.yaml with scan.cacheTTL to be rejected")
	}
}
