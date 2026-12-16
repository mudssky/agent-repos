package main

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunBoundedRespectsLimitAndOrder(t *testing.T) {
	const total = 16
	const limit = 3
	var active, peak atomic.Int32

	results, errs := runBounded(context.Background(), total, limit, func(_ context.Context, idx int) (int, error) {
		cur := active.Add(1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		active.Add(-1)
		return idx * 10, nil
	})
	if peak.Load() > limit {
		t.Fatalf("peak concurrency %d exceeded limit %d", peak.Load(), limit)
	}
	if peak.Load() < 2 {
		t.Fatalf("expected concurrent execution, peak=%d", peak.Load())
	}
	for i := 0; i < total; i++ {
		if errs[i] != nil || results[i] != i*10 {
			t.Fatalf("index %d: got (%d, %v), want (%d, nil)", i, results[i], errs[i], i*10)
		}
	}
}

func TestRunBoundedCancellationAndValidation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var started atomic.Int32
	_, errs := runBounded(ctx, 20, 2, func(c context.Context, idx int) (int, error) {
		if started.Add(1) == 1 {
			cancel()
		}
		time.Sleep(10 * time.Millisecond)
		return idx, c.Err()
	})
	canceled := 0
	for _, err := range errs {
		if err != nil {
			canceled++
		}
	}
	if canceled == 0 {
		t.Fatal("expected canceled tasks after context cancellation")
	}

	if got := defaultLocalConcurrency(); got < 1 || got > maxLocalWorkers || got > runtime.NumCPU() {
		t.Fatalf("unexpected defaultLocalConcurrency: %d", got)
	}
	if got := defaultNetworkConcurrency(); got != 4 {
		t.Fatalf("unexpected defaultNetworkConcurrency: %d", got)
	}
	if got := defaultExecConcurrency(); got < 1 || got > maxExecWorkers {
		t.Fatalf("unexpected defaultExecConcurrency: %d", got)
	}
	for _, bad := range []int{-1, 0, maxExplicitWorkers + 1} {
		if _, err := resolveConcurrency(bad, true, 4); err == nil {
			t.Fatalf("expected error for --concurrency %d", bad)
		}
	}
	if got, err := resolveConcurrency(1, true, 4); err != nil || got != 1 {
		t.Fatalf("resolveConcurrency(1): got %d, %v", got, err)
	}
	if got, err := resolveConcurrency(0, false, 4); err != nil || got != 4 {
		t.Fatalf("resolveConcurrency(default): got %d, %v", got, err)
	}
}

func TestConcurrentDiscoveryAndSyncMatchesSerial(t *testing.T) {
	d := setup(t)
	rootRemote := seed(t, d, "root-remote")
	var remotes []string
	var manifestLines string
	manifestLines = "version: 1\nrepos:\n"
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("svc-%d", i)
		r := seed(t, d, name)
		remotes = append(remotes, r)
		manifestLines += fmt.Sprintf("  apps/%s: {url: %q, branch: main}\n", name, r)
	}
	skipRemote := seed(t, d, "skip-remote")
	mustGit(t, rootRemote, "submodule", "add", skipRemote, "vendor/skip")
	mustGit(t, rootRemote, "config", "--file", ".gitmodules", "submodule.vendor/skip.update", "none")
	write(t, rootRemote, "repos.yaml", manifestLines)
	mustGit(t, rootRemote, "add", ".gitmodules", "repos.yaml")
	mustGit(t, rootRemote, "commit", "-qm", "workspace")

	root := filepath.Join(d, "workspace")
	mustGit(t, d, "clone", rootRemote, root)
	run(t, root, "init")
	mustGit(t, root, "add", ".gitignore")
	mustGit(t, root, "commit", "-qm", "ignores")

	// Advance half the clones upstream to exercise concurrent preflight fetch and sync.
	wantHeads := map[string]string{}
	for i := 0; i < 3; i++ {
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

	// Concurrent sync preflight + serial children-first merge succeeds across all repos.
	run(t, root, "sync", "--concurrency", "4")
	for rel, want := range wantHeads {
		if got := mustGit(t, filepath.Join(root, rel), "rev-parse", "HEAD"); got != want {
			t.Fatalf("%s: got HEAD %s, want %s", rel, got, want)
		}
	}
}
