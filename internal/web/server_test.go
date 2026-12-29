package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ProjectStardust/internal/models"
	"ProjectStardust/internal/sshclient"
)

// fakeConnector is a minimal concurrency-safe Connector for SSE handler tests.
type fakeConnector struct {
	delays map[string]time.Duration
}

// Connect sleeps for the configured host delay (if any) and returns a fakeSession.
func (f *fakeConnector) Connect(addr string) (sshclient.Session, error) {
	if d := f.delays[addr]; d > 0 {
		time.Sleep(d)
	}
	return &fakeSession{}, nil
}

// fakeSession returns empty output and no error for every command.
type fakeSession struct{}

// Run simulates a successful no-op SSH command.
func (s *fakeSession) Run(string) (string, error) { return "ok", nil }

// Close simulates closing the SSH session.
func (s *fakeSession) Close() error { return nil }

// TestHandleCheckStreamEmitsSSEEvents verifies that GET /api/check/stream sets
// SSE headers and streams start, node (fast node before slow node), and done events.
// Input: P01 (35ms delay) and P02 (0ms delay).
// Expected: HTTP 200, text/event-stream content type, event: start, P02 emitted
// before P01 in event: node frames, and trailing event: done frame.
func TestHandleCheckStreamEmitsSSEEvents(t *testing.T) {
	settings := &models.Settings{}
	settings.SSH.Port = 22

	srv := &Server{
		Settings: settings,
		Inventory: &models.Inventory{
			Nodes: []models.Node{
				{Name: "P01", Host: "192.168.1.10"},
				{Name: "P02", Host: "192.168.1.11"},
			},
		},
		SSH: &fakeConnector{
			delays: map[string]time.Duration{
				"192.168.1.10:22": 35 * time.Millisecond,
				"192.168.1.11:22": 0,
			},
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/check/stream", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}

	body := rec.Body.String()
	startIdx := strings.Index(body, "event: start\n")
	p2Idx := strings.Index(body, `"Name":"P02"`)
	p1Idx := strings.Index(body, `"Name":"P01"`)
	doneIdx := strings.Index(body, "event: done\n")
	if !(startIdx >= 0 && startIdx < p2Idx && p2Idx < p1Idx && p1Idx < doneIdx) {
		t.Errorf("expected SSE order start < P02 < P01 < done, got:\n%s", body)
	}
}
