package runner

import (
	"bytes"
	"errors"
	"log"
	"strings"
	"testing"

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
