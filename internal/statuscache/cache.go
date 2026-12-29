package statuscache

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"ProjectStardust/internal/models"
)

// DefaultPollInterval is the default interval between background health check refreshes.
const DefaultPollInterval = 5 * time.Minute

// Snapshot is the JSON-friendly view returned by Cache.Snapshot.
type Snapshot struct {
	Statuses   []models.NodeStatus `json:"statuses"`               // Latest cached status per node (only nodes checked at least once).
	LastPollAt time.Time           `json:"last_poll_at,omitempty"` // Timestamp of the most recent completed background poll.
}

// Cache stores the most recent models.NodeStatus for each node name in a
// concurrency-safe in-memory map.
//
// Pattern: thread-safe Snapshot Cache. Reads hold a shared RLock and return value
// copies so HTTP handlers can serialize responses safely while background polling
// or manual SSE checks update entries concurrently.
type Cache struct {
	mu         sync.RWMutex
	statuses   map[string]models.NodeStatus
	lastPollAt time.Time
}

// New returns an initialized, empty Cache.
func New() *Cache {
	return &Cache{
		statuses: make(map[string]models.NodeStatus),
	}
}

// Update records or replaces the cached status for st.Name.
// Input: completed NodeStatus (entries with an empty Name are ignored).
func (c *Cache) Update(st models.NodeStatus) {
	if c == nil || st.Name == "" {
		return
	}
	c.mu.Lock()
	c.statuses[st.Name] = st
	c.mu.Unlock()
}

// SetLastPollAt records when the latest background poll finished.
func (c *Cache) SetLastPollAt(t time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.lastPollAt = t
	c.mu.Unlock()
}

// Snapshot returns a copy of cached statuses ordered according to nodes, skipping
// nodes that have not yet been checked.
//
// Input: ordered slice of known inventory nodes.
// Output: Snapshot containing a freshly allocated Statuses slice and LastPollAt.
func (c *Cache) Snapshot(nodes []models.Node) Snapshot {
	if c == nil {
		return Snapshot{Statuses: []models.NodeStatus{}}
	}

	c.mu.RLock()
	defer c.mu.RUnlock()

	statuses := make([]models.NodeStatus, 0, len(nodes))
	for _, n := range nodes {
		if st, ok := c.statuses[n.Name]; ok {
			statuses = append(statuses, st)
		}
	}
	return Snapshot{
		Statuses:   statuses,
		LastPollAt: c.lastPollAt,
	}
}

// Poller periodically invokes a refresh function on a fixed interval while
// preventing overlapping runs.
type Poller struct {
	interval time.Duration
	run      func(ctx context.Context)
	running  atomic.Bool
}

// NewPoller creates a Poller that executes run every interval until its context
// is canceled.
// Input: positive tick interval and refresh callback (no-op if interval <= 0 or run == nil).
func NewPoller(interval time.Duration, run func(ctx context.Context)) *Poller {
	return &Poller{
		interval: interval,
		run:      run,
	}
}

// RunOnce executes the refresh function immediately unless another execution is
// already in progress.
// Output: true if run executed, false if skipped because of an overlap or nil callback.
func (p *Poller) RunOnce(ctx context.Context) bool {
	if p == nil || p.run == nil {
		return false
	}
	if !p.running.CompareAndSwap(false, true) {
		return false
	}
	defer p.running.Store(false)

	p.run(ctx)
	return true
}

// Start blocks and invokes RunOnce on every ticker interval until ctx is canceled.
// Call Start in a goroutine to run background polling without blocking startup.
func (p *Poller) Start(ctx context.Context) {
	if p == nil || p.run == nil || p.interval <= 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.RunOnce(ctx)
		}
	}
}
