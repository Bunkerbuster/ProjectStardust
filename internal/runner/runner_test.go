package runner

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ProjectStardust/internal/models"
	"ProjectStardust/internal/sshclient"
)

// fakeConnector is a test double for sshclient.Connector that maps each
// "host:port" address to either a canned error or a fakeSession while recording
// every dial attempt in order.
type fakeConnector struct {
	sessions map[string]*fakeSession // Address -> fakeSession to return.
	errs     map[string]error        // Address -> connection error to return.
	connects []string                // All addresses passed to Connect, in call order.
}

// Connect implements sshclient.Connector by returning the configured error or session.
func (f *fakeConnector) Connect(addr string) (sshclient.Session, error) {
	f.connects = append(f.connects, addr)
	if err, ok := f.errs[addr]; ok {
		return nil, err
	}
	s, ok := f.sessions[addr]
	if !ok {
		return nil, errors.New("unexpected host: " + addr)
	}
	return s, nil
}

// fakeSession is a test double for sshclient.Session that records executed
// commands in order, returns canned outputs/errors, and tracks Close calls.
type fakeSession struct {
	commands []string          // Commands passed to Run, in execution order.
	outputs  map[string]string // Command -> simulated output.
	errs     map[string]error  // Command -> simulated error.
	closed   bool              // Set to true when Close is called.
}

// Run appends cmd to commands and returns its canned output and error.
func (s *fakeSession) Run(cmd string) (string, error) {
	s.commands = append(s.commands, cmd)
	return s.outputs[cmd], s.errs[cmd]
}

// Close marks the fake session as closed.
func (s *fakeSession) Close() error {
	s.closed = true
	return nil
}

// TestExecuteTemplateRunsStepsAndClosesSessions verifies the happy path for a
// single node with two steps (one with output, one empty).
// Expected: connects once (reusing the session), runs both commands in order,
// closes the session, logs step output ("hello"), and logs "OK" for empty output.
func TestExecuteTemplateRunsStepsAndClosesSessions(t *testing.T) {
	s1 := &fakeSession{outputs: map[string]string{"cmd1": "hello\n", "cmd2": ""}}
	conn := &fakeConnector{
		sessions: map[string]*fakeSession{"192.168.1.10:22": s1},
	}
	tpl := &models.Template{
		Name:      "Demo",
		OrderMode: "inventory_order",
		Steps: []models.Step{
			{Name: "Step 1", Command: "cmd1"},
			{Name: "Step 2", Command: "cmd2"},
		},
	}
	nodes := []models.Node{{Name: "P01", Host: "192.168.1.10", Role: "control-plane", Order: 1}}

	var buf bytes.Buffer
	ExecuteTemplate(tpl, nodes, 22, conn, log.New(&buf, "", 0))

	if len(conn.connects) != 1 {
		t.Fatalf("got %d connects, want 1 (reuse session per node)", len(conn.connects))
	}
	if !s1.closed {
		t.Error("expected session to be closed")
	}
	if len(s1.commands) != 2 || s1.commands[0] != "cmd1" || s1.commands[1] != "cmd2" {
		t.Errorf("unexpected commands executed: %v", s1.commands)
	}
	logs := buf.String()
	if !strings.Contains(logs, "hello") || !strings.Contains(logs, "OK") {
		t.Errorf("expected step outputs in logs, got:\n%s", logs)
	}
}

// TestExecuteTemplateStopsNodeOnStepErrorAndContinues verifies error isolation.
// Input: P01 fails on step 1 ("apt locked"), P02 fails to connect ("unreachable"),
// and P03 succeeds on both steps.
// Expected: P01 stops after step 1 and still closes its session; P02 error is
// logged; P03 runs both steps and closes its session; errors appear in logs.
func TestExecuteTemplateStopsNodeOnStepErrorAndContinues(t *testing.T) {
	s1 := &fakeSession{
		outputs: map[string]string{"cmd1": "apt locked"},
		errs:    map[string]error{"cmd1": errors.New("exit status 1")},
	}
	s2 := &fakeSession{outputs: map[string]string{"cmd1": "done", "cmd2": "ok"}}
	conn := &fakeConnector{
		sessions: map[string]*fakeSession{
			"192.168.1.10:22": s1,
			"192.168.1.12:22": s2,
		},
		errs: map[string]error{
			"192.168.1.11:22": errors.New("unreachable"),
		},
	}
	tpl := &models.Template{
		Name:      "Update",
		OrderMode: "inventory_order",
		Steps: []models.Step{
			{Name: "Step 1", Command: "cmd1"},
			{Name: "Step 2", Command: "cmd2"},
		},
	}
	nodes := []models.Node{
		{Name: "P01", Host: "192.168.1.10", Role: "control-plane", Order: 1},
		{Name: "P02", Host: "192.168.1.11", Role: "control-plane", Order: 2},
		{Name: "P03", Host: "192.168.1.12", Role: "agent", Order: 3},
	}

	var buf bytes.Buffer
	ExecuteTemplate(tpl, nodes, 22, conn, log.New(&buf, "", 0))

	if len(s1.commands) != 1 {
		t.Errorf("expected P01 to stop after failing step 1, ran %v", s1.commands)
	}
	if !s1.closed {
		t.Error("expected P01 session to be closed even after step error")
	}
	if len(s2.commands) != 2 {
		t.Errorf("expected P03 to run both steps, ran %v", s2.commands)
	}
	if !s2.closed {
		t.Error("expected P03 session to be closed")
	}
	logs := buf.String()
	if !strings.Contains(logs, "apt locked") {
		t.Errorf("expected failure output in logs, got:\n%s", logs)
	}
	if !strings.Contains(logs, "unreachable") {
		t.Errorf("expected connect error in logs, got:\n%s", logs)
	}
}

// concurrentFakeConnector is a thread-safe test double that tracks peak
// concurrent sessions across nodes for ExecuteTemplateConcurrent tests.
type concurrentFakeConnector struct {
	active atomic.Int32
	peak   atomic.Int32
	delay  time.Duration
}

// Connect implements sshclient.Connector and updates active/peak concurrency counters.
func (c *concurrentFakeConnector) Connect(addr string) (sshclient.Session, error) {
	cur := c.active.Add(1)
	for {
		prev := c.peak.Load()
		if cur <= prev || c.peak.CompareAndSwap(prev, cur) {
			break
		}
	}
	return &concurrentFakeSession{
		parent: c,
		addr:   addr,
	}, nil
}

// concurrentFakeSession records its own delay and decrements active count on Close.
type concurrentFakeSession struct {
	parent *concurrentFakeConnector
	addr   string
}

// Run sleeps briefly to simulate remote work and returns a host-tagged output string.
func (s *concurrentFakeSession) Run(cmd string) (string, error) {
	if s.parent.delay > 0 {
		time.Sleep(s.parent.delay)
	}
	return "ok:" + s.addr + ":" + cmd, nil
}

// Close decrements the parent's active session counter.
func (s *concurrentFakeSession) Close() error {
	s.parent.active.Add(-1)
	return nil
}

// TestExecuteTemplateConcurrentBoundedAndOrdered verifies that concurrent template
// execution respects maxParallel and emits complete, non-interleaved per-node log
// blocks in sorted node order.
// Input: 4 nodes, 2 steps each, maxParallel=2, 15ms per step.
// Expected: peak concurrency is 2, every node block is contiguous, and P01..P04
// appear in order in the final log output.
func TestExecuteTemplateConcurrentBoundedAndOrdered(t *testing.T) {
	conn := &concurrentFakeConnector{delay: 15 * time.Millisecond}
	tpl := &models.Template{
		Name:      "ParallelCheck",
		OrderMode: "inventory_order",
		Steps: []models.Step{
			{Name: "Step A", Command: "cmdA"},
			{Name: "Step B", Command: "cmdB"},
		},
	}
	nodes := []models.Node{
		{Name: "P01", Host: "192.168.1.10", Role: "agent", Order: 1},
		{Name: "P02", Host: "192.168.1.11", Role: "agent", Order: 2},
		{Name: "P03", Host: "192.168.1.12", Role: "agent", Order: 3},
		{Name: "P04", Host: "192.168.1.13", Role: "agent", Order: 4},
	}

	var buf bytes.Buffer
	ExecuteTemplateConcurrent(context.Background(), tpl, nodes, 22, conn, log.New(&buf, "", 0), 2)

	if p := conn.peak.Load(); p > 2 || p < 2 {
		t.Errorf("peak concurrency = %d, want 2", p)
	}

	logs := buf.String()
	idx1 := strings.Index(logs, "--- Node: P01")
	idx2 := strings.Index(logs, "--- Node: P02")
	idx3 := strings.Index(logs, "--- Node: P03")
	idx4 := strings.Index(logs, "--- Node: P04")
	if !(idx1 >= 0 && idx1 < idx2 && idx2 < idx3 && idx3 < idx4) {
		t.Errorf("expected ordered node blocks P01 < P02 < P03 < P04, got:\n%s", logs)
	}

	// Verify each node block stays contiguous (no interleaved lines from another node).
	end1 := strings.Index(logs, "--- Klaar met P01 ---")
	if end1 <= idx1 || end1 >= idx2 {
		t.Errorf("expected P01 block to finish before P02 starts, got:\n%s", logs)
	}
}

// TestSortNodesRolesAndImmutability verifies that sortNodes honors the real
// "agent" and "control-plane" roles without mutating the input slice.
// Input: mixed control-plane/agent nodes out of role order.
// Expected: agents_first puts agents before control-plane; control_plane_first
// puts control-plane first; inventory_order sorts strictly by Order; original slice unchanged.
func TestSortNodesRolesAndImmutability(t *testing.T) {
	input := []models.Node{
		{Name: "P01", Role: models.RoleControlPlane, Order: 1},
		{Name: "P04", Role: models.RoleAgent, Order: 4},
		{Name: "P02", Role: models.RoleControlPlane, Order: 2},
		{Name: "P03", Role: models.RoleAgent, Order: 3},
	}

	gotAgents := sortNodes(input, models.OrderAgentsFirst)
	wantAgents := []string{"P03", "P04", "P01", "P02"}
	for i, w := range wantAgents {
		if gotAgents[i].Name != w {
			t.Errorf("agents_first[%d] = %s, want %s", i, gotAgents[i].Name, w)
		}
	}

	gotCP := sortNodes(input, models.OrderControlPlaneFirst)
	wantCP := []string{"P01", "P02", "P03", "P04"}
	for i, w := range wantCP {
		if gotCP[i].Name != w {
			t.Errorf("control_plane_first[%d] = %s, want %s", i, gotCP[i].Name, w)
		}
	}

	gotInv := sortNodes(input, models.OrderInventory)
	wantInv := []string{"P01", "P02", "P03", "P04"}
	for i, w := range wantInv {
		if gotInv[i].Name != w {
			t.Errorf("inventory_order[%d] = %s, want %s", i, gotInv[i].Name, w)
		}
	}

	// Ensure original slice was not mutated.
	if input[0].Name != "P01" || input[1].Name != "P04" {
		t.Errorf("input slice was mutated: %+v", input)
	}
}

// TestExecuteTemplatePhasedOrderAndUnknownRoles verifies that phased execution
// completes the agent phase before starting control-plane nodes, and never drops
// nodes with an unrecognized role.
// Input: 1 control-plane node, 2 agent nodes, and 1 node with role "storage",
// run with OrderAgentsFirst, AgentParallel=2, ControlPlaneParallel=1.
// Expected: agent phase appears before control-plane phase, which appears before
// the trailing "other" phase containing P99.
func TestExecuteTemplatePhasedOrderAndUnknownRoles(t *testing.T) {
	conn := &concurrentFakeConnector{delay: 10 * time.Millisecond}
	tpl := &models.Template{
		ID:                   "test_phased",
		Name:                 "Phased",
		OrderMode:            models.OrderAgentsFirst,
		AgentParallel:        2,
		ControlPlaneParallel: 1,
		Steps:                []models.Step{{Name: "Check", Command: "echo ok"}},
	}
	nodes := []models.Node{
		{Name: "P01", Host: "192.168.1.10", Role: models.RoleControlPlane, Order: 1},
		{Name: "P04", Host: "192.168.1.13", Role: models.RoleAgent, Order: 4},
		{Name: "P05", Host: "192.168.1.14", Role: models.RoleAgent, Order: 5},
		{Name: "P99", Host: "192.168.1.99", Role: "storage", Order: 99},
	}

	var buf bytes.Buffer
	ExecuteTemplatePhased(context.Background(), tpl, nodes, 22, conn, log.New(&buf, "", 0))

	logs := buf.String()
	agentIdx := strings.Index(logs, "=== Fase: agent (2 nodes, max 2 tegelijk) ===")
	cpIdx := strings.Index(logs, "=== Fase: control-plane (1 nodes, max 1 tegelijk) ===")
	otherIdx := strings.Index(logs, "=== Fase: other (1 nodes, max 1 tegelijk) ===")
	if !(agentIdx >= 0 && agentIdx < cpIdx && cpIdx < otherIdx) {
		t.Errorf("unexpected phase ordering in logs:\n%s", logs)
	}
	if !strings.Contains(logs, "P99") {
		t.Errorf("expected unknown-role node P99 to be executed, got:\n%s", logs)
	}
}
