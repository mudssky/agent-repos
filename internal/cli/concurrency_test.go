package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestConcurrentDiscoveryAndSyncMatchesSerial(t *testing.T) {
	t.Parallel()
	d := setup(t)
	rootRemote := seed(t, d, "root-remote")
	var remotes []string
	var manifestLines string
	manifestLines = "version: 1\nrepos:\n"
	var manifestLinesSb15 strings.Builder
	for i := range 6 {
		name := fmt.Sprintf("svc-%d", i)
		r := seed(t, d, name)
		remotes = append(remotes, r)
		fmt.Fprintf(&manifestLinesSb15, "  apps/%s: {url: %q, branch: main}\n", name, r)
	}
	manifestLines += manifestLinesSb15.String()
	skipRemote := seed(t, d, "skip-remote")
	mustGit(t, rootRemote, "submodule", "add", skipRemote, "vendor/skip")
	mustGit(t, rootRemote, "config", "--file", ".gitmodules", "submodule.vendor/skip.update", "none")
	write(t, rootRemote, "agent-repos.yaml", manifestLines)
	mustGit(t, rootRemote, "add", ".gitmodules", "agent-repos.yaml")
	mustGit(t, rootRemote, "commit", "-qm", "workspace")

	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", rootRemote, root)
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignores")

	// Advance half the clones upstream to exercise concurrent preflight fetch and sync.
	wantHeads := map[string]string{}
	for i := range 3 {
		wantHeads[fmt.Sprintf("apps/svc-%d", i)] = advance(t, remotes[i], fmt.Sprintf("upstream-%d", i))
	}

	// Serial (--concurrency 1) and concurrent (--concurrency 4) outputs must match byte-for-byte.
	for _, args := range [][]string{
		{"status", "--json"},
		{"tree", "-v"},
		{"plan", "--json"},
	} {
		serial := run(t, root, append([]string{"--concurrency", "1"}, args...)...)
		parallel := run(t, root, append([]string{"--concurrency", "4"}, args...)...)
		if serial != parallel {
			t.Fatalf("output mismatch for %v:\nserial:\n%s\nparallel:\n%s", args, serial, parallel)
		}
	}

	// Invalid --concurrency via CLI must fail clearly.
	if _, err := runWithErr(root, "status", "--concurrency", "0"); err == nil {
		t.Fatal("expected error for --concurrency 0")
	}

	// Concurrent pull preflight + serial children-first merge succeeds across all repos.
	run(t, root, "pull", "--concurrency", "4")
	for rel, want := range wantHeads {
		if got := mustGit(t, filepath.Join(root, rel), "rev-parse", "HEAD"); got != want {
			t.Fatalf("%s: got HEAD %s, want %s", rel, got, want)
		}
	}
}
