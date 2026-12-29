package pool

import (
	"context"
	"sync"
)

// Map applies fn to every element in items using at most maxWorkers concurrent
// goroutines and returns a slice of results in the exact same order as items.
//
// Pattern: fixed-size Worker Pool. At most min(maxWorkers, len(items)) worker
// goroutines are spawned and pull item indices from a jobs channel. Each worker
// writes solely to results[idx], so no mutex is required for result storage.
//
// Input:
//   - ctx: cancellation context; if nil, context.Background() is used.
//   - items: input slice to process (never mutated).
//   - maxWorkers: maximum number of simultaneous workers; values <= 0 default to 1.
//   - fn: callback executed for each item with the active context.
//
// Output:
//   - A newly allocated slice of length len(items) where results[i] corresponds to items[i].
//   - If items is empty, returns a non-nil empty slice.
//   - If ctx is canceled before a job is started, that job is skipped and its result
//     slot retains the zero value of R.
func Map[T, R any](ctx context.Context, items []T, maxWorkers int, fn func(context.Context, T) R) []R {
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

	var wg sync.WaitGroup
	wg.Add(maxWorkers)
	for range maxWorkers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				results[idx] = fn(ctx, items[idx])
			}
		}()
	}
	wg.Wait()

	return results
}
