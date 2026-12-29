package sshclient

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writeTestEd25519Key generates an ephemeral Ed25519 private key in PKCS#8 PEM
// format, writes it to a temporary directory cleaned up by t, and returns its path.
func writeTestEd25519Key(t *testing.T) string {
	t.Helper()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyPath, block, 0600); err != nil {
		t.Fatalf("write key file: %v", err)
	}
	return keyPath
}

// TestNewClientConfig verifies the happy path of NewClientConfig.
// Input: valid Config with a freshly generated Ed25519 key and a 5s timeout.
// Expected: no error, and User, Timeout, and a single Auth method are configured.
func TestNewClientConfig(t *testing.T) {
	keyPath := writeTestEd25519Key(t)

	cfg, err := NewClientConfig(Config{
		User:    "pi",
		KeyPath: keyPath,
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.User != "pi" {
		t.Errorf("got user %q, want %q", cfg.User, "pi")
	}
	if cfg.Timeout != 5*time.Second {
		t.Errorf("got timeout %v, want %v", cfg.Timeout, 5*time.Second)
	}
	if len(cfg.Auth) != 1 {
		t.Errorf("got %d auth methods, want 1", len(cfg.Auth))
	}
}

// TestNewClientConfigValidationErrors verifies that invalid Config inputs are rejected.
// Cases: empty user, empty key path, non-existent key file, and malformed key bytes.
// Expected: each subtest returns a non-nil error.
func TestNewClientConfigValidationErrors(t *testing.T) {
	badKey := filepath.Join(t.TempDir(), "bad_key")
	if err := os.WriteFile(badKey, []byte("not-a-private-key"), 0600); err != nil {
		t.Fatalf("write bad key: %v", err)
	}

	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "empty user", cfg: Config{KeyPath: badKey}},
		{name: "empty key path", cfg: Config{User: "pi"}},
		{name: "missing key file", cfg: Config{User: "pi", KeyPath: filepath.Join(t.TempDir(), "does_not_exist")}},
		{name: "invalid key content", cfg: Config{User: "pi", KeyPath: badKey}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewClientConfig(tc.cfg); err == nil {
				t.Errorf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

// TestClientConnectUnconfigured verifies that Connect fails safely when called
// on a nil *Client or a Client initialized with a nil *ssh.ClientConfig.
// Expected: both calls return a non-nil error instead of panicking.
func TestClientConnectUnconfigured(t *testing.T) {
	var nilClient *Client
	if _, err := nilClient.Connect("127.0.0.1:22"); err == nil {
		t.Error("expected error for nil Client, got nil")
	}

	emptyClient := NewClient(nil)
	if _, err := emptyClient.Connect("127.0.0.1:22"); err == nil {
		t.Error("expected error for Client with nil config, got nil")
	}
}
