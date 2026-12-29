# `internal/templates`

Compiled-in maintenance template registry (allowlist pattern).

## Why Go instead of JSON?

- **Security:** eliminates mutable config files on disk and removes any file-path lookup or path-traversal surface from `/api/run`.
- **Safety:** compile-time type checking for `OrderMode`, per-phase concurrency (`AgentParallel`, `ControlPlaneParallel`), and step definitions.
- **Immutability:** `List()` and `Get(id)` return deep copies so callers cannot mutate the registry at runtime.

## Registered Templates

| ID | Order mode | Agent parallel | Control-plane parallel |
| --- | --- | --- | --- |
| `os_update` | `agents_first` | 3 | 1 |
| `eeprom_update` | `agents_first` | 3 | 1 |
| `k3s_update` | `control_plane_first` | 1 | 1 |
| `reboot` | `agents_first` | 1 | 1 |

To add a new template, define a new `ID*` constant and append a `models.Template` entry to `registry` in `registry.go`.

## Run Tests

```bash
go test -v ./internal/templates
```
