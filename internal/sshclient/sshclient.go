package sshclient

import (
	"fmt"
	"os"
	"time"

	"golang.org/x/crypto/ssh"
)

// Session represents an open SSH connection to a single remote host on which
// one or more commands can be executed sequentially before closing.
type Session interface {
	// Run executes cmd on the remote host and returns its combined stdout/stderr
	// output without trimming whitespace, along with any execution error.
	Run(cmd string) (string, error)
	// Close terminates the underlying SSH connection.
	Close() error
}

// Connector opens SSH sessions to remote hosts identified by "host:port".
// Abstracting connection creation behind this interface lets callers swap
// credentials (multiple Client instances) or inject fake connectors in unit tests.
type Connector interface {
	// Connect dials addr over TCP and returns an open Session, or an error if
	// the connection or authentication fails.
	Connect(addr string) (Session, error)
}

// Config holds the credentials and connection settings required to build an
// *ssh.ClientConfig via NewClientConfig.
type Config struct {
	User    string        // SSH login username (required).
	KeyPath string        // Path to the private key file on disk (required).
	Timeout time.Duration // TCP dial and SSH handshake timeout; 0 means no timeout.
}

// Client implements Connector using a single shared *ssh.ClientConfig.
// It is safe for concurrent use across goroutines because config is read-only
// after construction. Create separate Client instances when different credentials are needed.
type Client struct {
	config *ssh.ClientConfig
}

// NewClientConfig reads the private key from cfg.KeyPath, parses it, and builds
// an *ssh.ClientConfig configured for public-key authentication.
//
// Input: cfg with non-empty User and KeyPath (plus optional Timeout).
// Output: a reusable *ssh.ClientConfig, or an error if validation fails, the key
// file cannot be read, or the key cannot be parsed.
//
// Note: HostKeyCallback currently uses ssh.InsecureIgnoreHostKey() to preserve
// existing behavior on the local cluster network; replace with known_hosts when hardening.
func NewClientConfig(cfg Config) (*ssh.ClientConfig, error) {
	if cfg.User == "" {
		return nil, fmt.Errorf("ssh user must not be empty")
	}
	if cfg.KeyPath == "" {
		return nil, fmt.Errorf("ssh key path must not be empty")
	}

	key, err := os.ReadFile(cfg.KeyPath)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, err
	}

	return &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         cfg.Timeout,
	}, nil
}

// NewClient wraps a pre-built *ssh.ClientConfig in a Client that satisfies Connector.
// Input: cfg returned by NewClientConfig (or constructed manually).
// Output: a *Client ready to open sessions via Connect.
func NewClient(cfg *ssh.ClientConfig) *Client {
	return &Client{config: cfg}
}

// Connect dials addr (for example "192.168.1.10:22") over TCP and returns an
// open SSH Session.
// Output: a Session that the caller must Close, or an error if the client is
// unconfigured or dialing/authentication fails.
func (c *Client) Connect(addr string) (Session, error) {
	if c == nil || c.config == nil {
		return nil, fmt.Errorf("ssh client is not configured")
	}
	conn, err := ssh.Dial("tcp", addr, c.config)
	if err != nil {
		return nil, err
	}
	return &sshSession{client: conn}, nil
}

// sshSession adapts *ssh.Client to the Session interface, opening a fresh SSH
// exec channel per Run call while reusing the single TCP connection.
type sshSession struct {
	client *ssh.Client
}

// Run opens a new SSH channel on the existing connection, executes cmd, and
// returns combined stdout/stderr as a raw string plus any error.
func (s *sshSession) Run(cmd string) (string, error) {
	session, err := s.client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	out, err := session.CombinedOutput(cmd)
	return string(out), err
}

// Close closes the underlying *ssh.Client TCP connection.
func (s *sshSession) Close() error {
	return s.client.Close()
}
