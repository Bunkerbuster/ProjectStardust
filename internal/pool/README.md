# `internal/pool`

Reusable bounded Worker Pool helper for running independent per-item work concurrently while preserving input order.

## Design

- **`Map[T, R]`** spawns at most `min(maxWorkers, len(items))` worker goroutines reading indices from a buffered `jobs` channel.
- **`MapWithCallback[T, R]`** adds an optional `onResult(idx, result)` callback invoked in completion order (serialized with a mutex so callers can safely write to stdout or flush HTTP streams). `Map` delegates directly to it.
- Each worker writes directly to its own slot `results[idx]`, so no mutex is needed and result ordering always matches `items`.
- `maxWorkers <= 0` safely defaults to `1` (sequential execution), allowing callers to switch between sequential and parallel runs with a single parameter.
- Context cancellation stops workers from starting queued jobs; skipped slots retain the zero value of `R`.

## Usage

```go
statuses := pool.Map(ctx, nodes, 10, func(_ context.Context, node models.Node) models.NodeStatus {
    return CheckNode(node, port, conn)
})
```

## Run Tests

```bash
go test -v ./internal/pool
```
