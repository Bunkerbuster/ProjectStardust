# `internal/sshclient`

Centralized SSH connector for Project Stardust. This is the only package in the repository that imports `golang.org/x/crypto/ssh`.

## Design

- **`Session` interface** — represents an open SSH connection to one host (`Run(cmd) (string, error)` and `Close() error`). Multiple commands reuse the same TCP connection.
- **`Connector` interface** — dials `"host:port"` and returns a `Session`. Callers (`checker`, `runner`, `web`) depend on this interface instead of concrete SSH types.
- **`Client`** — concrete `Connector` backed by a read-only `*ssh.ClientConfig` (safe to share across goroutines). Create additional `Client` instances whenever different credentials are needed.

## Usage

```go
cfg, err := sshclient.NewClientConfig(sshclient.Config{
    User:    settings.SSH.User,
    KeyPath: settings.SSH.KeyPath,
    Timeout: time.Duration(settings.SSH.TimeoutSeconds) * time.Second,
})
if err != nil {
    log.Fatal(err)
}

conn := sshclient.NewClient(cfg)

sess, err := conn.Connect("192.168.1.10:22")
if err != nil {
    return err
}
defer sess.Close()

out, err := sess.Run("uptime -p")
```

## Notes

- `NewClientConfig` validates that `User` and `KeyPath` are non-empty, reads the key from disk, and parses it.
- `HostKeyCallback` currently uses `ssh.InsecureIgnoreHostKey()` to match the original behavior on the local cluster network. Replace it with `known_hosts` verification when hardening.
- `sshclient_test.go` verifies config validation, Ed25519 key parsing, and safe handling of unconfigured `Client` instances.

## Run Tests

```bash
go test -v ./internal/sshclient
```
