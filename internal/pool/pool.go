package pool

import (
	"context"
	"sync"
)

// Map applies fn to every element in items using at most maxWorkers concurrent
// goroutines and returns a slice of results in the exact same order as items.
//
// Input: context, input slice, maxWorkers (<= 0 defaults to 1), and callback fn.
// Output: a newly allocated slice of length len(items) aligned with items.
func Map[T, R any](ctx context.Context, items []T, maxWorkers int, fn func(context.Context, T) R) []R {
	return MapWithCallback(ctx, items, maxWorkers, fn, nil)
}

// MapWithCallback works like Map, and additionally invokes onResult(idx, result)
// as soon as each item finishes (in completion order, not input order).
//
// Pattern: fixed-size Worker Pool. At most min(maxWorkers, len(items)) worker
// goroutines pull indices from a jobs channel and write solely to results[idx].
// When onResult is non-nil, calls to it are serialized with a mutex so callers
// can safely write to streams, loggers, or HTTP flushes without adding their own lock.
//
// Input:
//   - ctx: cancellation context; if nil, context.Background() is used.
//   - items: input slice to process (never mutated).
//   - maxWorkers: maximum number of simultaneous workers; values <= 0 default to 1.
//   - fn: callback executed for each item with the active context.
//   - onResult: optional callback invoked once per completed item (may be nil).
//
// Output:
//   - A newly allocated slice of length len(items) where results[i] corresponds to items[i].
//   - If items is empty, returns a non-nil empty slice.
//   - If ctx is canceled before a job is started, that job is skipped, onResult is not
//     called for it, and its result slot retains the zero value of R.
func MapWithCallback[T, R any](
	ctx context.Context,
	items []T,
	maxWorkers int,
	fn func(context.Context, T) R,
	onResult func(idx int, result R),
) []R {
	results := make([]R, len(items))
	if len(items) == 0 {
		return results
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if maxWorkers <= 0 {
		maxWorkers = 1
	}
	if maxWorkers > len(items) {
		maxWorkers = len(items)
	}

	jobs := make(chan int, len(items))
	for i := range items {
		jobs <- i
	}
	close(jobs)

	var cbMu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(maxWorkers)
	for range maxWorkers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				res := fn(ctx, items[idx])
				results[idx] = res
				if onResult != nil {
					cbMu.Lock()
					onResult(idx, res)
					cbMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()

	return results
}
