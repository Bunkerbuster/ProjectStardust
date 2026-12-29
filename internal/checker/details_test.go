package checker

import (
	"errors"
	"strings"
	"testing"

	"ProjectStardust/internal/models"
	"ProjectStardust/internal/sshclient"
)

// detailsConnector routes Connect calls by address to canned fakeSessions or errors,
// recording every dialed address so tests can verify session reuse.
type detailsConnector struct {
	sessions map[string]*fakeSession
	errs     map[string]error
	dials    []string
}

// Connect implements sshclient.Connector for CheckNodeDetails tests.
func (d *detailsConnector) Connect(addr string) (sshclient.Session, error) {
	d.dials = append(d.dials, addr)
	if err, ok := d.errs[addr]; ok {
		return nil, err
	}
	s, ok := d.sessions[addr]
	if !ok {
		return nil, errors.New("unexpected addr: " + addr)
	}
	return s, nil
}

// TestIsValidK8sName verifies that safe hostnames are accepted and shell
// metacharacters or empty/oversized names are rejected.
// Expected: "p07", "pi-node.local", "node_1" pass; "", "p07; id", "p07$(whoami)" fail.
func TestIsValidK8sName(t *testing.T) {
	for _, valid := range []string{"p07", "pi-node.local", "node_1", "P01"} {
		if !isValidK8sName(valid) {
			t.Errorf("expected %q to be valid", valid)
		}
	}
	for _, invalid := range []string{"", "p07; id", "p07$(whoami)", "a/b", "has space"} {
		if isValidK8sName(invalid) {
			t.Errorf("expected %q to be rejected", invalid)
		}
	}
}

// TestCheckNodeDetailsAgentQueriesControlPlane verifies that checking an agent
// node collects local OS/disk/apt/EEPROM/container info from the agent and queries
// K3s node status, labels, and pods from the control-plane node.
// Expected: dials both agent and control-plane, closes both sessions, sets
// K3sSource="P01", and populates all sections accurately.
func TestCheckNodeDetailsAgentQueriesControlPlane(t *testing.T) {
	agentSess := &fakeSession{
		responses: map[string]fakeResult{
			"hostname":          {out: "p07\n"},
			"uname -r":          {out: "6.12.25-v8+\n"},
			"uname -m":          {out: "aarch64\n"},
			"free -h":           {out: "Mem: 4Gi total\n"},
			"uptime":            {out: "up 10 minutes\n"},
			"df -h":             {out: "/dev/mmcblk0p2 30G 8G 22G 28% /\n"},
			"apt list":          {out: "linux-image-rpi-v8/trixie\n"},
			"rpi-eeprom-update": {out: "BOOTLOADER: update available\n"},
			"systemctl":         {out: "k3s-agent: active\n"},
			"crictl ps":         {out: "CONTAINER ID\nabc123\n"},
		},
	}
	cpSess := &fakeSession{
		responses: map[string]fakeResult{
			"--show-labels": {out: "p07 Ready role=agent\n"},
			"get node p07":  {out: "p07 Ready 10d v1.36.5+k3s1\n"},
			"get pods":      {out: "kube-system coredns-xyz Running\n"},
		},
	}
	conn := &detailsConnector{
		sessions: map[string]*fakeSession{
			"192.168.1.17:22": agentSess,
			"192.168.1.10:22": cpSess,
		},
	}

	cp := models.Node{Name: "P01", Host: "192.168.1.10", Role: models.RoleControlPlane}
	agent := models.Node{Name: "P07", Host: "192.168.1.17", Role: models.RoleAgent}

	got := CheckNodeDetails(agent, &cp, 22, conn)

	if !got.Online || got.CheckedAt.IsZero() {
		t.Fatalf("expected online with CheckedAt set, got %+v", got)
	}
	if !agentSess.closed || !cpSess.closed {
		t.Errorf("expected both sessions closed (agent=%v cp=%v)", agentSess.closed, cpSess.closed)
	}
	if got.K3sSource != "P01" || got.K3sError != "" {
		t.Errorf("unexpected K3s source/error: source=%q err=%q", got.K3sSource, got.K3sError)
	}
	if !strings.Contains(got.UpgradableList, "linux-image-rpi-v8") {
		t.Errorf("UpgradableList = %q", got.UpgradableList)
	}
	if !strings.Contains(got.K3sPods, "coredns-xyz") {
		t.Errorf("K3sPods = %q", got.K3sPods)
	}
	if !strings.Contains(got.K3sLabels, "role=agent") {
		t.Errorf("K3sLabels = %q", got.K3sLabels)
	}
	if !strings.Contains(got.Containers, "abc123") {
		t.Errorf("Containers = %q", got.Containers)
	}
}

// TestCheckNodeDetailsControlPlaneReusesSession verifies that checking a
// control-plane node opens only a single SSH session and reuses it for kubectl.
// Expected: len(conn.dials) == 1, K3sSource == "P01", session closed.
func TestCheckNodeDetailsControlPlaneReusesSession(t *testing.T) {
	cpSess := &fakeSession{
		responses: map[string]fakeResult{
			"hostname":     {out: "p01\n"},
			"get node p01": {out: "p01 Ready\n"},
			"get pods":     {out: "default app-1 Running\n"},
		},
	}
	conn := &detailsConnector{
		sessions: map[string]*fakeSession{"192.168.1.10:22": cpSess},
	}
	cp := models.Node{Name: "P01", Host: "192.168.1.10", Role: models.RoleControlPlane}

	got := CheckNodeDetails(cp, &cp, 22, conn)

	if len(conn.dials) != 1 {
		t.Errorf("expected 1 SSH dial (session reuse), got %d: %v", len(conn.dials), conn.dials)
	}
	if !cpSess.closed {
		t.Error("expected session to be closed")
	}
	if got.K3sSource != "P01" {
		t.Errorf("K3sSource = %q, want P01", got.K3sSource)
	}
}

// TestCheckNodeDetailsRejectsUnsafeHostname verifies that a hostname containing
// shell metacharacters is never passed to kubectl on the control-plane node.
// Expected: K3sError is populated and control-plane is never dialed.
func TestCheckNodeDetailsRejectsUnsafeHostname(t *testing.T) {
	agentSess := &fakeSession{
		responses: map[string]fakeResult{
			"hostname": {out: "p07; rm -rf /\n"},
		},
	}
	conn := &detailsConnector{
		sessions: map[string]*fakeSession{"192.168.1.17:22": agentSess},
	}
	cp := models.Node{Name: "P01", Host: "192.168.1.10", Role: models.RoleControlPlane}
	agent := models.Node{Name: "P07", Host: "192.168.1.17", Role: models.RoleAgent}

	got := CheckNodeDetails(agent, &cp, 22, conn)

	if got.K3sError == "" {
		t.Error("expected K3sError for unsafe hostname, got empty string")
	}
	if len(conn.dials) != 1 {
		t.Errorf("expected control-plane NOT to be dialed, got dials=%v", conn.dials)
	}
}
