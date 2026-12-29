# `internal/statuscache`

Thread-safe in-memory snapshot cache and background polling scheduler for dashboard health checks.

## Design

- **`Cache`** stores the latest `models.NodeStatus` per node name behind a `sync.RWMutex`.
  - `Update(status)` updates a single node atomically (used by both background polls and manual checks).
  - `Snapshot(nodes)` returns a fresh slice aligned to inventory order, skipping unchecked nodes.
  - Nil-safe so callers or tests without a cache configured never panic.
- **`Poller`** runs a refresh callback on a fixed `time.Ticker` interval until its `context.Context` is canceled.
  - Uses an `atomic.Bool` flag to skip overlapping ticks if a poll runs longer than the interval.
  - `DefaultPollInterval` is `5 * time.Minute`.

## Usage

```go
cache := statuscache.New()
poller := statuscache.NewPoller(statuscache.DefaultPollInterval, func(ctx context.Context) {
    checker.CheckAllNodesStream(ctx, nodes, port, conn, checker.DefaultMaxParallel, func(_ int, st models.NodeStatus) {
        cache.Update(st)
    })
    cache.SetLastPollAt(time.Now())
})
go poller.Start(ctx)
```

## Run Tests

```bash
go test -v ./internal/statuscache
```
