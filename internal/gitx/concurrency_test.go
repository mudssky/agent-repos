package gitx

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunBoundedRespectsLimitAndOrder(t *testing.T) {
	const total = 16
	const limit = 3
	var active, peak atomic.Int32

	results, errs := RunBounded(context.Background(), total, limit, func(_ context.Context, idx int) (int, error) {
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
	_, errs := RunBounded(ctx, 20, 2, func(c context.Context, idx int) (int, error) {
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

	if got := DefaultLocalConcurrency(); got < 1 || got > maxLocalWorkers || got > runtime.NumCPU() {
		t.Fatalf("unexpected DefaultLocalConcurrency: %d", got)
	}
	if got := DefaultNetworkConcurrency(); got != 4 {
		t.Fatalf("unexpected DefaultNetworkConcurrency: %d", got)
	}
	if got := DefaultExecConcurrency(); got < 1 || got > maxExecWorkers {
		t.Fatalf("unexpected DefaultExecConcurrency: %d", got)
	}
	for _, bad := range []int{-1, 0, maxExplicitWorkers + 1} {
		if _, err := ResolveConcurrency(bad, true, 4); err == nil {
			t.Fatalf("expected error for --concurrency %d", bad)
		}
	}
	if got, err := ResolveConcurrency(1, true, 4); err != nil || got != 1 {
		t.Fatalf("ResolveConcurrency(1): got %d, %v", got, err)
	}
	if got, err := ResolveConcurrency(0, false, 4); err != nil || got != 4 {
		t.Fatalf("ResolveConcurrency(default): got %d, %v", got, err)
	}
}
