package gitx

import (
	"context"
	"fmt"
	"runtime"
	"sync"
)

const (
	defaultNetworkWorkers = 4
	maxLocalWorkers       = 6
	maxExecWorkers        = 4
	maxExplicitWorkers    = 32
)

// DefaultLocalConcurrency returns a conservative safe worker limit for local Git inspection.
func DefaultLocalConcurrency() int {
	return max(1, min(runtime.NumCPU(), maxLocalWorkers))
}

// DefaultNetworkConcurrency returns a conservative safe worker limit for remote Git fetches.
func DefaultNetworkConcurrency() int {
	return defaultNetworkWorkers
}

// DefaultExecConcurrency returns a conservative safe worker limit for running arbitrary commands
// across repositories so multi-threaded tools (like go test or pnpm build) do not overwhelm the host.
func DefaultExecConcurrency() int {
	n := runtime.NumCPU()
	if n <= 1 {
		return 1
	}
	return max(2, min(n/2, maxExecWorkers))
}

// ResolveConcurrency validates an optional explicit --concurrency override against the safe limit.
func ResolveConcurrency(explicit int, changed bool, fallback int) (int, error) {
	if !changed {
		return max(1, fallback), nil
	}
	if explicit < 1 || explicit > maxExplicitWorkers {
		return 0, fmt.Errorf("--concurrency must be between 1 and %d", maxExplicitWorkers)
	}
	return explicit, nil
}

// RunBounded runs fn over indices [0, count) with at most limit concurrent workers.
// Results and errors are written back by input index, preserving deterministic ordering.
func RunBounded[T any](ctx context.Context, count, limit int, fn func(ctx context.Context, idx int) (T, error)) ([]T, []error) {
	results := make([]T, count)
	errs := make([]error, count)
	if count == 0 {
		return results, errs
	}
	if limit <= 1 || count == 1 {
		for i := 0; i < count; i++ {
			if err := ctx.Err(); err != nil {
				errs[i] = err
				continue
			}
			results[i], errs[i] = fn(ctx, i)
		}
		return results, errs
	}
	workers := min(limit, count)
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if err := ctx.Err(); err != nil {
					errs[idx] = err
					continue
				}
				results[idx], errs[idx] = fn(ctx, idx)
			}
		}()
	}
	for i := 0; i < count; i++ {
		select {
		case <-ctx.Done():
			errs[i] = ctx.Err()
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
	return results, errs
}
