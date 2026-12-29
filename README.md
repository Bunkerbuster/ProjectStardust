# Project Stardust

> *"Stardust"* — in *Star Wars: Rogue One*, the secret codename for the Death Star (named by Galen Erso after his daughter, Jyn).
> Here, **Project Stardust** is the codename for a local Raspberry Pi K3s cluster management tool written in Go — hopefully without an unguarded thermal exhaust port.

A lightweight Go tool (CLI + local Web UI) for checking a K3s cluster on Raspberry Pi nodes over SSH and running maintenance templates.



<img alt="alt_text"  src="Resources/ProjectStardust-K3sClusteroverview1.png" />





## Features

- **CLI menu** (`main.go`):
  1. Health check across all nodes (OS version, pending apt updates, EEPROM status, K3s version, disk usage, cgroup check, reboot required)
  2. Run OS Update template
  3. Run EEPROM Update template
  4. Run K3s Update template
  5. Start the local Web UI on `http://127.0.0.1:8080`
- **Web UI** (`internal/web/`):
  - Loads the latest cached status snapshot immediately on open (`GET /api/status`), refreshed automatically in the background every 5 minutes (`internal/statuscache/`)
  - Node selection checkboxes (all, agents only, control-plane only, or individual nodes) validated server-side against `inventory.json`
  - Live-streaming health check table via SSE (`/api/check/stream`, including temperature, uptime, duration, and per-node last-checked timestamp; existing rows stay visible and update in place when refreshing)
  - Clickable per-node detail pages (`/node/{name}`, backed by `GET /api/node/details`) showing kernel, arch, memory, load, disks, pending/kept-back OS updates, full EEPROM output, K3s service status, node info & labels, pods across all namespaces (queried via control-plane), and local containers (`crictl ps -a`)
  - One-click phased template execution targeted at the selected nodes with live-streaming log output in the browser (`POST /api/run/stream`)
- **Logging** (`internal/logger/`): writes template runs to both stdout and a timestamped log file in `logs/`

## Project Structure

```text
.
├── config/
│   ├── inventory.json   # Local cluster nodes (gitignored)
│   └── settings.cfg     # Local SSH settings (gitignored)
├── internal/
│   ├── checker/         # Per-node and concurrent health checks + unit tests
│   ├── loader/          # Loaders for settings and inventory
│   ├── logger/          # File + console logger
│   ├── models/          # Shared Go structs and role/order constants
│   ├── pool/            # Generic bounded worker pool + unit tests (see README inside)
│   ├── runner/          # Sequential, concurrent & phased template runner + unit tests
│   ├── sshclient/       # Centralized SSH connector behind interfaces (see README inside)
│   ├── statuscache/     # Thread-safe snapshot cache and background poller + unit tests (see README inside)
│   ├── templates/       # Compiled-in Go template registry (allowlist) + unit tests (see README inside)
│   └── web/             # Local HTTP server, SSE streaming endpoint, embedded HTML UI + tests
└── main.go              # CLI entrypoint
```

## Setup (Demo Config Files)

Both `config/settings.cfg` and `config/inventory.json` are excluded in `.gitignore` so your local IPs and usernames are never committed. Create them manually before running the tool using the examples below.

### 1. `config/settings.cfg`

```ini
# SSH settings
ssh_user=pi
ssh_port=22
ssh_key_path=~/.ssh/id_ed25519
ssh_timeout_seconds=10
```

Defaults if omitted: `ssh_port=22`, `ssh_timeout_seconds=15`. Leading `~/` in `ssh_key_path` is automatically expanded to your home directory.

### 2. `config/inventory.json`

```json
{
  "nodes": [
    { "name": "P01", "host": "192.168.1.10", "role": "control-plane", "order": 1 },
    { "name": "P02", "host": "192.168.1.11", "role": "control-plane", "order": 2 },
    { "name": "P03", "host": "192.168.1.12", "role": "agent", "order": 3 },
    { "name": "P04", "host": "192.168.1.13", "role": "agent", "order": 4 }
  ]
}
```

## How to Run

### Prerequisites

- Go (see version in `go.mod`)
- SSH key access to all cluster nodes

### Run directly

```bash
go run .
```

You will see an interactive menu:

```text
=== Project Stardust - K3s Cluster Tool ===
1. Health check (alle nodes controleren)
2. OS Update template uitvoeren
3. EEPROM Update template uitvoeren
4. K3s Update template uitvoeren
5. Lokale Web UI starten (http://127.0.0.1:8080)
0. Afsluiten
```

- **Option `1`:** Connects concurrently in batches of `checker.DefaultMaxParallel` (`5` at a time), prints each node live as soon as it finishes with its duration, and then displays the ordered status table with total elapsed time.
- **Options `2`–`4`:** Runs the matching compiled-in template from `internal/templates/` in role-based phases (e.g., agents in batches of 3, control-plane nodes 1 at a time) and writes output to both the terminal and `logs/<template>_YYYY-MM-DD_HH-MM-SS.log`.
- **Option `5`:** Starts the local Web UI. Open `http://127.0.0.1:8080` in your browser to run live-streaming health checks (via SSE `/api/check/stream`, showing per-node duration as each node finishes) and phased templates. Press `Ctrl+C` in the terminal to stop the server.
- **Option `0`:** Exit.

### Optional: Build a binary

```bash
go build -o stardust .
./stardust
```

*(On Windows, use `-o stardust.exe` and run `.\stardust.exe`.)*

## Running Tests

Unit tests live next to the source files they test (`*_test.go`), which is the standard Go convention — `go build` ignores them automatically.

```bash
go test -v ./...
go vet ./...
```

Tests for `checker` and `runner` use fake implementations of `sshclient.Connector` and `sshclient.Session`, so they run without real cluster nodes.

## Roadmap

- [x] Centralized, reusable `sshclient` (behind interfaces for easy mocking)
- [x] Bounded concurrency worker pool (`internal/pool`) wired into health checks (`checker.CheckAllNodes`) and phased template execution (`runner.ExecuteTemplatePhased`)
- [x] Compiled-in Go template registry (`internal/templates`, allowlist pattern) and role sorting fix (`control-plane` / `agent`)
- [x] Background health check polling and in-memory snapshot cache (`internal/statuscache`, `GET /api/status`)
- [x] Unit tests for `sshclient`, `pool`, `templates`, `statuscache`, `checker`, `runner`, and `web` (`go test ./...`)
- [x] Live streaming health check results (CLI progress + Web UI SSE `/api/check/stream`) with per-node duration (`DefaultMaxParallel = 5`)
- [x] Node selection checkboxes in the Web UI (`GET /api/nodes` + server-side allowlist validation for checks and templates)
- [x] Node detail page (`/node/{name}` + `GET /api/node/details`) with OS, storage, kept-back updates, EEPROM, K3s node/labels/pods, and container diagnostics
- [ ] *Later:* translate remaining Dutch strings in `checker`, `runner`, `templates`, and `main` to English
- [ ] *Later:* quick/full 2-stage health checks
- [ ] *Later:* dedicated K8s/Trino console via `P01`

## License

See [LICENSE](LICENSE).
