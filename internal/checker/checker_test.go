package checker

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"ProjectStardust/internal/models"
	"ProjectStardust/internal/sshclient"
)

// fakeConnector is a test double for sshclient.Connector that records the last
// dialed address and returns either connectErr or the configured fakeSession.
type fakeConnector struct {
	connectErr error        // Error returned by Connect when non-nil.
	session    *fakeSession // Session returned when connectErr is nil.
	lastAddr   string       // Last "host:port" passed to Connect.
}

// Connect implements sshclient.Connector using fakeConnector's canned response.
func (f *fakeConnector) Connect(addr string) (sshclient.Session, error) {
	f.lastAddr = addr
	if f.connectErr != nil {
		return nil, f.connectErr
	}
	return f.session, nil
}

// fakeSession is a test double for sshclient.Session that matches commands by
// substring against responses and records whether Close was called.
type fakeSession struct {
	responses map[string]fakeResult // Map of command substring -> canned output/error.
	closed    bool                  // Set to true when Close is called.
}

// fakeResult pairs a simulated command output with an optional error.
type fakeResult struct {
	out string
	err error
}

// Run returns the first canned result whose key is contained in cmd.
func (s *fakeSession) Run(cmd string) (string, error) {
	for key, res := range s.responses {
		if strings.Contains(cmd, key) {
			return res.out, res.err
		}
	}
	return "", nil
}

// Close marks the fake session as closed.
func (s *fakeSession) Close() error {
	s.closed = true
	return nil
}

// TestCheckNodeOffline verifies behavior when the SSH connection fails.
// Input: node P01 on port 2222 with a connector returning "connection refused".
// Expected: dials "192.168.1.10:2222", sets Online=false, and stores ErrorMsg.
func TestCheckNodeOffline(t *testing.T) {
	conn := &fakeConnector{connectErr: errors.New("connection refused")}
	node := models.Node{Name: "P01", Host: "192.168.1.10"}

	got := CheckNode(node, 2222, conn)

	if conn.lastAddr != "192.168.1.10:2222" {
		t.Errorf("connected to %q, want %q", conn.lastAddr, "192.168.1.10:2222")
	}
	if got.Online {
		t.Error("expected Online=false")
	}
	if got.ErrorMsg != "connection refused" {
		t.Errorf("got ErrorMsg %q, want %q", got.ErrorMsg, "connection refused")
	}
}

// TestCheckNodeOnlineHappyPath verifies parsing of all 9 health check fields when
// every SSH command succeeds.
// Input: fake responses for OS, apt, EEPROM, K3s, reboot, disk, cgroup, temp, and uptime.
// Expected: Online=true, session closed, and every NodeStatus field matches trimmed output.
func TestCheckNodeOnlineHappyPath(t *testing.T) {
	sess := &fakeSession{
		responses: map[string]fakeResult{
			"os-release":          {out: "Debian GNU/Linux 12 (bookworm)\n"},
			"apt list":            {out: "3\n"},
			"rpi-eeprom-update":   {out: "BOOTLOADER: up to date\n"},
			"k3s --version":       {out: "v1.31.2+k3s1\n"},
			"reboot-required":     {out: "JA\n"},
			"df -h /":             {out: "42%\n"},
			"cmdline.txt":         {out: "console=serial0 cgroup_enable=memory cgroup_memory=1\n"},
			"vcgencmd":            {out: "48.2'C\n"},
			"uptime -p":           {out: "up 2 days, 4 hours\n"},
		},
	}
	conn := &fakeConnector{session: sess}
	node := models.Node{Name: "P02", Host: "192.168.1.11"}

	got := CheckNode(node, 22, conn)

	if !sess.closed {
		t.Error("expected SSH session to be closed")
	}
	if !got.Online {
		t.Fatal("expected Online=true")
	}
	if got.OSVersion != "Debian GNU/Linux 12 (bookworm)" {
		t.Errorf("OSVersion = %q", got.OSVersion)
	}
	if got.OSUpdates != "3 updates" {
		t.Errorf("OSUpdates = %q, want %q", got.OSUpdates, "3 updates")
	}
	if got.EEPROMStatus != "Up-to-date" {
		t.Errorf("EEPROMStatus = %q, want %q", got.EEPROMStatus, "Up-to-date")
	}
	if got.K3sVersion != "v1.31.2+k3s1" {
		t.Errorf("K3sVersion = %q", got.K3sVersion)
	}
	if !got.RebootPending {
		t.Error("expected RebootPending=true")
	}
	if got.DiskUsage != "42%" {
		t.Errorf("DiskUsage = %q", got.DiskUsage)
	}
	if !got.CgroupOK {
		t.Error("expected CgroupOK=true")
	}
	if got.Temp != "48.2'C" {
		t.Errorf("Temp = %q", got.Temp)
	}
	if got.Uptime != "up 2 days, 4 hours" {
		t.Errorf("Uptime = %q", got.Uptime)
	}
}

// TestCheckNodeEEPROMAndCommandErrors verifies edge cases for EEPROM detection,
// reboot/cgroup flags, and individual command errors.
// Input: two subtests ("update available" and empty EEPROM output with failing commands).
// Expected: accurate EEPROMStatus ("UPDATE BESCHIKBAAR" / "N.v.t."), false flags on
// missing/failing checks, and "?" when a command returns an error.
func TestCheckNodeEEPROMAndCommandErrors(t *testing.T) {
	tests := []struct {
		name           string
		eeprom         fakeResult
		wantEEPROM     string
		reboot         fakeResult
		wantReboot     bool
		cgroup         fakeResult
		wantCgroup     bool
		temp           fakeResult
		wantTemp       string
	}{
		{
			name:       "eeprom update available",
			eeprom:     fakeResult{out: "BOOTLOADER: update available"},
			wantEEPROM: "UPDATE BESCHIKBAAR",
			reboot:     fakeResult{out: "NEE"},
			wantReboot: false,
			cgroup:     fakeResult{out: "cgroup_enable=memory"},
			wantCgroup: false,
			temp:       fakeResult{err: errors.New("command not found")},
			wantTemp:   "?",
		},
		{
			name:       "eeprom empty output",
			eeprom:     fakeResult{out: ""},
			wantEEPROM: "N.v.t.",
			reboot:     fakeResult{err: errors.New("boom")},
			wantReboot: false,
			cgroup:     fakeResult{err: errors.New("boom")},
			wantCgroup: false,
			temp:       fakeResult{out: "51.0'C"},
			wantTemp:   "51.0'C",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sess := &fakeSession{
				responses: map[string]fakeResult{
					"rpi-eeprom-update": tc.eeprom,
					"reboot-required":   tc.reboot,
					"cmdline.txt":       tc.cgroup,
					"vcgencmd":          tc.temp,
				},
			}
			got := CheckNode(models.Node{Name: "P03", Host: "192.168.1.12"}, 22, &fakeConnector{session: sess})

			if got.EEPROMStatus != tc.wantEEPROM {
				t.Errorf("EEPROMStatus = %q, want %q", got.EEPROMStatus, tc.wantEEPROM)
			}
			if got.RebootPending != tc.wantReboot {
				t.Errorf("RebootPending = %v, want %v", got.RebootPending, tc.wantReboot)
			}
			if got.CgroupOK != tc.wantCgroup {
				t.Errorf("CgroupOK = %v, want %v", got.CgroupOK, tc.wantCgroup)
			}
			if got.Temp != tc.wantTemp {
				t.Errorf("Temp = %q, want %q", got.Temp, tc.wantTemp)
			}
		})
	}
}

// perHostConnector is a concurrency-safe fakeConnector that returns a per-host
// session (or delay) so CheckAllNodes tests can verify parallel ordering safely.
type perHostConnector struct {
	mu      sync.Mutex
	delays  map[string]time.Duration // Address -> artificial delay before returning.
	errs    map[string]error         // Address -> connection error.
	visited []string                 // Recorded dial addresses.
}

// Connect implements sshclient.Connector with optional per-host latency.
func (p *perHostConnector) Connect(addr string) (sshclient.Session, error) {
	p.mu.Lock()
	delay := p.delays[addr]
	err := p.errs[addr]
	p.visited = append(p.visited, addr)
	p.mu.Unlock()

	if delay > 0 {
		time.Sleep(delay)
	}
	if err != nil {
		return nil, err
	}
	return &fakeSession{
		responses: map[string]fakeResult{
			"uptime -p": {out: "up 1 hour"},
		},
	}, nil
}

// TestCheckAllNodesPreservesOrderAndIsolatesErrors verifies concurrent health
// checks across multiple nodes with differing latencies and one offline node.
// Input: P01 (30ms delay), P02 (offline), P03 (0ms delay), maxParallel=3.
// Expected: returned slice stays in [P01, P02, P03] order, P02 is marked offline
// with its error message, and P01/P03 remain online.
func TestCheckAllNodesPreservesOrderAndIsolatesErrors(t *testing.T) {
	conn := &perHostConnector{
		delays: map[string]time.Duration{
			"192.168.1.10:22": 30 * time.Millisecond,
			"192.168.1.12:22": 0,
		},
		errs: map[string]error{
			"192.168.1.11:22": errors.New("timeout"),
		},
	}
	nodes := []models.Node{
		{Name: "P01", Host: "192.168.1.10"},
		{Name: "P02", Host: "192.168.1.11"},
		{Name: "P03", Host: "192.168.1.12"},
	}

	got := CheckAllNodes(context.Background(), nodes, 22, conn, 3)

	if len(got) != 3 {
		t.Fatalf("got %d results, want 3", len(got))
	}
	if got[0].Name != "P01" || !got[0].Online || got[0].Uptime != "up 1 hour" {
		t.Errorf("unexpected P01 status: %+v", got[0])
	}
	if got[1].Name != "P02" || got[1].Online || got[1].ErrorMsg != "timeout" {
		t.Errorf("unexpected P02 status: %+v", got[1])
	}
	if got[2].Name != "P03" || !got[2].Online {
		t.Errorf("unexpected P03 status: %+v", got[2])
	}
}

// TestCheckAllNodesCanceledContext verifies that nodes skipped due to an already
// canceled context are returned as offline with the context error message instead
// of empty NodeStatus structs.
// Expected: both P01 and P02 have Online=false, matching Name/Host, and non-empty ErrorMsg.
func TestCheckAllNodesCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	nodes := []models.Node{
		{Name: "P01", Host: "192.168.1.10"},
		{Name: "P02", Host: "192.168.1.11"},
	}
	got := CheckAllNodes(ctx, nodes, 22, &perHostConnector{}, 2)

	for i, n := range nodes {
		if got[i].Name != n.Name || got[i].Host != n.Host {
			t.Errorf("got[%d] identity = %s/%s, want %s/%s", i, got[i].Name, got[i].Host, n.Name, n.Host)
		}
		if got[i].Online {
			t.Errorf("got[%d] expected Online=false", i)
		}
		if got[i].ErrorMsg != context.Canceled.Error() {
			t.Errorf("got[%d] ErrorMsg = %q, want %q", i, got[i].ErrorMsg, context.Canceled.Error())
		}
	}
}

// TestCheckAllNodesStreamReportsCompletionOrderAndDuration verifies that
// DefaultMaxParallel is 5, onResult fires as soon as each node finishes (fast
// node before slow node), and DurationMs records elapsed latency.
// Input: P01 (40ms delay), P02 (0ms delay), maxParallel=5.
// Expected: callback receives P02 before P01, final slice stays [P01, P02], and
// P01 reports DurationMs >= 30.
func TestCheckAllNodesStreamReportsCompletionOrderAndDuration(t *testing.T) {
	if DefaultMaxParallel != 5 {
		t.Errorf("DefaultMaxParallel = %d, want 5", DefaultMaxParallel)
	}

	conn := &perHostConnector{
		delays: map[string]time.Duration{
			"192.168.1.10:22": 40 * time.Millisecond,
			"192.168.1.11:22": 0,
		},
	}
	nodes := []models.Node{
		{Name: "P01", Host: "192.168.1.10"},
		{Name: "P02", Host: "192.168.1.11"},
	}

	var completed []string
	got := CheckAllNodesStream(context.Background(), nodes, 22, conn, DefaultMaxParallel, func(_ int, st models.NodeStatus) {
		completed = append(completed, st.Name)
	})

	if len(completed) != 2 || completed[0] != "P02" || completed[1] != "P01" {
		t.Errorf("completion order = %v, want [P02 P01]", completed)
	}
	if got[0].Name != "P01" || got[1].Name != "P02" {
		t.Errorf("returned order = [%s %s], want [P01 P02]", got[0].Name, got[1].Name)
	}
	if got[0].DurationMs < 30 {
		t.Errorf("expected P01 DurationMs >= 30, got %d", got[0].DurationMs)
	}
	if got[0].CheckedAt.IsZero() || got[1].CheckedAt.IsZero() {
		t.Errorf("expected non-zero CheckedAt timestamps, got P01=%v P02=%v", got[0].CheckedAt, got[1].CheckedAt)
	}
}
