package pool

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// TestMapPreservesOrder verifies that results are returned in the exact order of
// the input slice even when later items finish faster than earlier items.
// Input: delays [40ms, 10ms, 30ms, 0ms] across 4 concurrent workers.
// Expected: output matches [0, 1, 2, 3].
func TestMapPreservesOrder(t *testing.T) {
	items := []struct {
		id    int
		delay time.Duration
	}{
		{id: 0, delay: 40 * time.Millisecond},
		{id: 1, delay: 10 * time.Millisecond},
		{id: 2, delay: 30 * time.Millisecond},
		{id: 3, delay: 0},
	}

	got := Map(context.Background(), items, 4, func(_ context.Context, item struct {
		id    int
		delay time.Duration
	}) int {
		time.Sleep(item.delay)
		return item.id
	})

	for i, val := range got {
		if val != i {
			t.Errorf("results[%d] = %d, want %d", i, val, i)
		}
	}
}

// TestMapEnforcesMaxWorkers verifies that no more than maxWorkers callbacks run
// simultaneously at any point in time.
// Input: 10 items with maxWorkers=3 and a 15ms simulated workload per item.
// Expected: observed peak concurrency is > 1 and <= 3.
func TestMapEnforcesMaxWorkers(t *testing.T) {
	const total = 10
	const limit = 3

	items := make([]int, total)
	var active atomic.Int32
	var peak atomic.Int32

	Map(context.Background(), items, limit, func(_ context.Context, _ int) struct{} {
		cur := active.Add(1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		active.Add(-1)
		return struct{}{}
	})

	if p := peak.Load(); p > limit {
		t.Errorf("peak concurrency = %d, want <= %d", p, limit)
	}
	if p := peak.Load(); p < 2 {
		t.Errorf("peak concurrency = %d, expected parallel execution (> 1)", p)
	}
}

// TestMapDefaultsAndEmpty verifies safe handling of empty input, non-positive
// maxWorkers (<= 0 defaults to sequential 1), and a nil context.
// Expected: empty input returns non-nil empty slice; non-positive maxWorkers
// processes every item with peak concurrency 1; nil context does not panic.
func TestMapDefaultsAndEmpty(t *testing.T) {
	empty := Map(context.Background(), []int{}, 5, func(_ context.Context, v int) int { return v })
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", empty)
	}

	var active, peak atomic.Int32
	//nolint:staticcheck // intentionally testing nil context fallback
	got := Map(nil, []int{1, 2, 3}, 0, func(_ context.Context, v int) int {
		cur := active.Add(1)
		if cur > peak.Load() {
			peak.Store(cur)
		}
		time.Sleep(5 * time.Millisecond)
		active.Add(-1)
		return v * 2
	})

	if peak.Load() != 1 {
		t.Errorf("expected sequential execution (peak=1) when maxWorkers=0, got %d", peak.Load())
	}
	want := []int{2, 4, 6}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("got[%d] = %d, want %d", i, got[i], w)
		}
	}
}

// TestMapRespectsContextCancellation verifies that queued jobs are skipped once
// the context is canceled.
// Input: 10 items with maxWorkers=1 where the first item cancels the context.
// Expected: only the first item executes; remaining slots keep zero value (0).
func TestMapRespectsContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	items := []int{1, 2, 3, 4, 5}
	var ran atomic.Int32

	got := Map(ctx, items, 1, func(_ context.Context, v int) int {
		ran.Add(1)
		cancel()
		return v * 10
	})

	if ran.Load() != 1 {
		t.Errorf("expected only 1 job to run before cancellation, ran %d", ran.Load())
	}
	if got[0] != 10 {
		t.Errorf("got[0] = %d, want 10", got[0])
	}
	for i := 1; i < len(got); i++ {
		if got[i] != 0 {
			t.Errorf("got[%d] = %d, want 0 (skipped)", i, got[i])
		}
	}
}

// TestMapWithCallbackStreamsInCompletionOrder verifies that onResult fires as
// each item finishes (fast items before slow items), while the returned slice
// still matches input order.
// Input: delays [40ms, 0ms, 20ms] across 3 concurrent workers.
// Expected: callback receives indices in order [1, 2, 0]; returned slice is [0, 1, 2].
func TestMapWithCallbackStreamsInCompletionOrder(t *testing.T) {
	delays := []time.Duration{40 * time.Millisecond, 0, 20 * time.Millisecond}
	var order []int

	got := MapWithCallback(
		context.Background(),
		delays,
		3,
		func(_ context.Context, d time.Duration) time.Duration {
			if d > 0 {
				time.Sleep(d)
			}
			return d
		},
		func(idx int, _ time.Duration) {
			order = append(order, idx)
		},
	)

	wantOrder := []int{1, 2, 0}
	if len(order) != len(wantOrder) {
		t.Fatalf("got %d callbacks (%v), want %d", len(order), order, len(wantOrder))
	}
	for i, w := range wantOrder {
		if order[i] != w {
			t.Errorf("callback[%d] = %d, want %d (full order: %v)", i, order[i], w, order)
		}
	}
	for i, d := range delays {
		if got[i] != d {
			t.Errorf("results[%d] = %v, want %v", i, got[i], d)
		}
	}
}
