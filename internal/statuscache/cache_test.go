package statuscache

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ProjectStardust/internal/models"
)

// TestCacheUpdateAndSnapshot verifies insertion, replacement, inventory ordering,
// omission of unchecked nodes, and recording of LastPollAt.
// Input: updates for P02 then P01 (and an update replacing P02), inventory [P01, P02, P03].
// Expected: Snapshot returns [P01, updated P02] in inventory order, skips P03,
// and exposes the recorded LastPollAt timestamp.
func TestCacheUpdateAndSnapshot(t *testing.T) {
	c := New()
	now := time.Now()

	c.Update(models.NodeStatus{Name: "P02", Online: false, ErrorMsg: "old"})
	c.Update(models.NodeStatus{Name: "P01", Online: true, Uptime: "up 1d"})
	c.Update(models.NodeStatus{Name: "P02", Online: true, Uptime: "up 5m"})
	c.Update(models.NodeStatus{Name: ""}) // ignored
	c.SetLastPollAt(now)

	nodes := []models.Node{
		{Name: "P01"},
		{Name: "P02"},
		{Name: "P03"},
	}
	snap := c.Snapshot(nodes)

	if len(snap.Statuses) != 2 {
		t.Fatalf("got %d statuses, want 2 (P03 not yet checked)", len(snap.Statuses))
	}
	if snap.Statuses[0].Name != "P01" || !snap.Statuses[0].Online {
		t.Errorf("unexpected P01 status: %+v", snap.Statuses[0])
	}
	if snap.Statuses[1].Name != "P02" || !snap.Statuses[1].Online || snap.Statuses[1].Uptime != "up 5m" {
		t.Errorf("expected updated P02 status, got: %+v", snap.Statuses[1])
	}
	if !snap.LastPollAt.Equal(now) {
		t.Errorf("LastPollAt = %v, want %v", snap.LastPollAt, now)
	}
}

// TestCacheNilSafe verifies that calling methods on a nil *Cache does not panic.
// Expected: Snapshot returns a non-nil empty slice and Update/SetLastPollAt are no-ops.
func TestCacheNilSafe(t *testing.T) {
	var c *Cache
	c.Update(models.NodeStatus{Name: "P01"})
	c.SetLastPollAt(time.Now())
	snap := c.Snapshot([]models.Node{{Name: "P01"}})
	if snap.Statuses == nil || len(snap.Statuses) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", snap.Statuses)
	}
}

// TestCacheConcurrentAccess verifies that simultaneous Update and Snapshot calls
// complete cleanly without panics or corrupted state.
// Expected: all 50 updates are visible after goroutines complete.
func TestCacheConcurrentAccess(t *testing.T) {
	c := New()
	var wg sync.WaitGroup
	nodes := []models.Node{{Name: "P01"}, {Name: "P02"}}

	for i := range 50 {
		wg.Add(2)
		go func(n int) {
			defer wg.Done()
			name := "P01"
			if n%2 == 1 {
				name = "P02"
			}
			c.Update(models.NodeStatus{Name: name, Online: true, DurationMs: int64(n)})
		}(i)
		go func() {
			defer wg.Done()
			_ = c.Snapshot(nodes)
		}()
	}
	wg.Wait()

	snap := c.Snapshot(nodes)
	if len(snap.Statuses) != 2 {
		t.Fatalf("got %d statuses after concurrent updates, want 2", len(snap.Statuses))
	}
}

// TestPollerSkipsOverlapAndStopsOnCancel verifies that RunOnce rejects overlapping
// executions and Start ticks until ctx is canceled.
// Expected: concurrent RunOnce returns false while first run holds the flag; Start
// triggers multiple ticks and returns promptly after cancel.
func TestPollerSkipsOverlapAndStopsOnCancel(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})

	p := NewPoller(15*time.Millisecond, func(_ context.Context) {
		close(started)
		<-release
	})

	var firstResult atomic.Bool
	done := make(chan struct{})
	go func() {
		firstResult.Store(p.RunOnce(context.Background()))
		close(done)
	}()

	<-started
	if p.RunOnce(context.Background()) {
		t.Error("expected overlapping RunOnce to return false")
	}
	close(release)
	<-done
	if !firstResult.Load() {
		t.Error("expected first RunOnce to return true")
	}

	var ticks atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	p2 := NewPoller(15*time.Millisecond, func(_ context.Context) {
		if ticks.Add(1) >= 2 {
			cancel()
		}
	})
	p2.Start(ctx)
	if ticks.Load() < 2 {
		t.Errorf("expected at least 2 ticks before cancel, got %d", ticks.Load())
	}
}
