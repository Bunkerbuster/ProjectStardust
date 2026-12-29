package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ProjectStardust/internal/models"
	"ProjectStardust/internal/sshclient"
	"ProjectStardust/internal/statuscache"
	"ProjectStardust/internal/templates"
)

// fakeConnector is a minimal concurrency-safe Connector for handler tests.
type fakeConnector struct {
	mu      sync.Mutex
	delays  map[string]time.Duration
	visited []string
}

// Connect records addr, sleeps for the configured host delay (if any), and returns a fakeSession.
func (f *fakeConnector) Connect(addr string) (sshclient.Session, error) {
	f.mu.Lock()
	d := f.delays[addr]
	f.visited = append(f.visited, addr)
	f.mu.Unlock()

	if d > 0 {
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
	if !strings.Contains(body, `"CheckedAt":"`) {
		t.Errorf("expected CheckedAt timestamp in SSE node payload, got:\n%s", body)
	}
}

// TestSelectNodes verifies allowlist filtering, duplicate removal, inventory
// ordering, and rejection of unknown node names.
// Expected: empty selection returns all nodes; ["P03","P01","P03"] returns
// [P01, P03]; ["P99"] returns an error.
func TestSelectNodes(t *testing.T) {
	inv := []models.Node{
		{Name: "P01", Host: "192.168.1.10", Role: models.RoleControlPlane},
		{Name: "P02", Host: "192.168.1.11", Role: models.RoleAgent},
		{Name: "P03", Host: "192.168.1.12", Role: models.RoleAgent},
	}

	all, err := selectNodes(inv, nil)
	if err != nil || len(all) != 3 {
		t.Fatalf("selectNodes(nil) = (%d nodes, %v), want (3, nil)", len(all), err)
	}

	subset, err := selectNodes(inv, []string{"P03", "P01", "P03"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(subset) != 2 || subset[0].Name != "P01" || subset[1].Name != "P03" {
		t.Errorf("got subset %+v, want [P01 P03]", subset)
	}

	if _, err := selectNodes(inv, []string{"P01", "P99"}); err == nil {
		t.Error("expected error for unknown node P99, got nil")
	}
}

// TestHandleNodes verifies that GET /api/nodes returns the inventory metadata
// needed to render selection checkboxes in JSON format.
// Expected: HTTP 200 and matching name/host/role entries.
func TestHandleNodes(t *testing.T) {
	srv := &Server{
		Inventory: &models.Inventory{
			Nodes: []models.Node{
				{Name: "P01", Host: "192.168.1.10", Role: models.RoleControlPlane},
				{Name: "P02", Host: "192.168.1.11", Role: models.RoleAgent},
			},
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/nodes", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var got []nodeInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(got) != 2 || got[0].Name != "P01" || got[0].Role != models.RoleControlPlane || got[1].Name != "P02" {
		t.Errorf("unexpected nodes payload: %+v", got)
	}
}

// TestHandleCheckStreamFilteredAndInvalid verifies that ?nodes= filters the SSE
// stream to the selected nodes and rejects unknown node names with HTTP 400.
// Expected: ?nodes=P02 checks only P02; ?nodes=P99 returns HTTP 400.
func TestHandleCheckStreamFilteredAndInvalid(t *testing.T) {
	settings := &models.Settings{}
	settings.SSH.Port = 22
	conn := &fakeConnector{}

	srv := &Server{
		Settings: settings,
		Inventory: &models.Inventory{
			Nodes: []models.Node{
				{Name: "P01", Host: "192.168.1.10"},
				{Name: "P02", Host: "192.168.1.11"},
			},
		},
		SSH: conn,
	}

	req := httptest.NewRequest(http.MethodGet, "/api/check/stream?nodes=P02", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("filtered status = %d, want 200", rec.Code)
	}
	if len(conn.visited) != 1 || conn.visited[0] != "192.168.1.11:22" {
		t.Errorf("visited = %v, want [192.168.1.11:22]", conn.visited)
	}

	badReq := httptest.NewRequest(http.MethodGet, "/api/check/stream?nodes=P99", nil)
	badRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(badRec, badReq)

	if badRec.Code != http.StatusBadRequest {
		t.Errorf("invalid node status = %d, want 400", badRec.Code)
	}
}

// TestHandleRunAllowlistValidation verifies that POST /api/run rejects unknown
// template IDs and unknown node names with HTTP 400, and runs valid requests
// exclusively on the selected nodes.
// Uses t.Chdir(t.TempDir()) so runtime logs created by logger.Init stay isolated.
func TestHandleRunAllowlistValidation(t *testing.T) {
	t.Chdir(t.TempDir())

	settings := &models.Settings{}
	settings.SSH.Port = 22
	conn := &fakeConnector{}

	srv := &Server{
		Settings: settings,
		Inventory: &models.Inventory{
			Nodes: []models.Node{
				{Name: "P01", Host: "192.168.1.10", Role: models.RoleControlPlane, Order: 1},
				{Name: "P02", Host: "192.168.1.11", Role: models.RoleAgent, Order: 2},
			},
		},
		SSH: conn,
	}

	// Unknown template ID -> 400
	badTplReq := httptest.NewRequest(http.MethodPost, "/api/run", strings.NewReader(`{"id":"../bad","nodes":["P02"]}`))
	badTplRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(badTplRec, badTplReq)
	if badTplRec.Code != http.StatusBadRequest {
		t.Errorf("bad template status = %d, want 400", badTplRec.Code)
	}

	// Unknown node name -> 400
	badNodeReq := httptest.NewRequest(http.MethodPost, "/api/run", strings.NewReader(`{"id":"`+templates.IDK3sUpdate+`","nodes":["P99"]}`))
	badNodeRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(badNodeRec, badNodeReq)
	if badNodeRec.Code != http.StatusBadRequest {
		t.Errorf("bad node status = %d, want 400", badNodeRec.Code)
	}

	// Valid template ID + single node -> runs only on P02
	okReq := httptest.NewRequest(http.MethodPost, "/api/run", strings.NewReader(`{"id":"`+templates.IDK3sUpdate+`","nodes":["P02"]}`))
	okRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid run status = %d, want 200 (body: %s)", okRec.Code, okRec.Body.String())
	}
	if len(conn.visited) != 1 || conn.visited[0] != "192.168.1.11:22" {
		t.Errorf("visited = %v, want [192.168.1.11:22]", conn.visited)
	}
}

// TestHandleStatusAndCacheUpdates verifies that GET /api/status serves cached
// snapshots without calling SSH, and that manual /api/check/stream runs update
// the cache for subsequent /api/status reads.
// Expected: initially empty snapshot; after streaming check of P02, /api/status
// returns P02 with no additional SSH dials.
func TestHandleStatusAndCacheUpdates(t *testing.T) {
	settings := &models.Settings{}
	settings.SSH.Port = 22
	conn := &fakeConnector{}
	cache := statuscache.New()

	srv := &Server{
		Settings: settings,
		Inventory: &models.Inventory{
			Nodes: []models.Node{
				{Name: "P01", Host: "192.168.1.10"},
				{Name: "P02", Host: "192.168.1.11"},
			},
		},
		SSH:   conn,
		Cache: cache,
	}

	// Initially empty snapshot (no SSH dials).
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var snap statuscache.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if len(snap.Statuses) != 0 || len(conn.visited) != 0 {
		t.Fatalf("expected empty snapshot and 0 SSH dials, got %d statuses and %d dials", len(snap.Statuses), len(conn.visited))
	}

	// Stream check for P02 updates the cache.
	checkReq := httptest.NewRequest(http.MethodGet, "/api/check/stream?nodes=P02", nil)
	checkRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(checkRec, checkReq)
	if checkRec.Code != http.StatusOK {
		t.Fatalf("stream status = %d, want 200", checkRec.Code)
	}
	dialsAfterCheck := len(conn.visited)

	// Subsequent /api/status returns P02 without any new SSH dials.
	req2 := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	rec2 := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec2, req2)
	if err := json.Unmarshal(rec2.Body.Bytes(), &snap); err != nil {
		t.Fatalf("unmarshal snapshot 2: %v", err)
	}
	if len(snap.Statuses) != 1 || snap.Statuses[0].Name != "P02" {
		t.Errorf("expected cached P02, got %+v", snap.Statuses)
	}
	if len(conn.visited) != dialsAfterCheck {
		t.Errorf("GET /api/status triggered SSH dial(s): got %d, want %d", len(conn.visited), dialsAfterCheck)
	}
}

// TestHandleRunStreamEmitsLiveLogEvents verifies that POST /api/run/stream
// validates allowlists before streaming, sets text/event-stream headers, emits
// "log" events containing runner output, and terminates with a "done" event.
// Uses t.Chdir(t.TempDir()) so runtime logs created by logger.Init stay isolated.
func TestHandleRunStreamEmitsLiveLogEvents(t *testing.T) {
	t.Chdir(t.TempDir())

	settings := &models.Settings{}
	settings.SSH.Port = 22
	conn := &fakeConnector{}

	srv := &Server{
		Settings: settings,
		Inventory: &models.Inventory{
			Nodes: []models.Node{
				{Name: "P01", Host: "192.168.1.10", Role: models.RoleControlPlane, Order: 1},
				{Name: "P02", Host: "192.168.1.11", Role: models.RoleAgent, Order: 2},
			},
		},
		SSH: conn,
	}

	// Reject unknown template ID with 400 before starting SSE stream.
	badReq := httptest.NewRequest(http.MethodPost, "/api/run/stream", strings.NewReader(`{"id":"nope","nodes":["P02"]}`))
	badRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Errorf("bad template status = %d, want 400", badRec.Code)
	}

	// Valid request streams log frames and finishes with event: done.
	okReq := httptest.NewRequest(http.MethodPost, "/api/run/stream", strings.NewReader(`{"id":"`+templates.IDK3sUpdate+`","nodes":["P02"]}`))
	okRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(okRec, okReq)

	if okRec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", okRec.Code, okRec.Body.String())
	}
	if ct := okRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}

	body := okRec.Body.String()
	logIdx := strings.Index(body, "event: log\n")
	nodeIdx := strings.Index(body, "P02")
	doneIdx := strings.Index(body, "event: done\n")
	if !(logIdx >= 0 && logIdx < nodeIdx && nodeIdx < doneIdx) {
		t.Errorf("expected SSE order log < P02 < done, got:\n%s", body)
	}
	if len(conn.visited) != 1 || conn.visited[0] != "192.168.1.11:22" {
		t.Errorf("visited = %v, want [192.168.1.11:22]", conn.visited)
	}
}

// TestHandleNodePageAndDetails verifies allowlist checks and responses for
// GET /node/{name} and GET /api/node/details?name={name}.
// Expected: known node serves HTTP 200 HTML page and JSON details; unknown or
// missing node names return 404 (page) and 400 (API).
func TestHandleNodePageAndDetails(t *testing.T) {
	settings := &models.Settings{}
	settings.SSH.Port = 22
	conn := &fakeConnector{}

	srv := &Server{
		Settings: settings,
		Inventory: &models.Inventory{
			Nodes: []models.Node{
				{Name: "P01", Host: "192.168.1.10", Role: models.RoleControlPlane},
				{Name: "P07", Host: "192.168.1.17", Role: models.RoleAgent},
			},
		},
		SSH: conn,
	}

	// Detail HTML page for known node -> 200
	pageReq := httptest.NewRequest(http.MethodGet, "/node/P07", nil)
	pageRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(pageRec, pageReq)
	if pageRec.Code != http.StatusOK || !strings.Contains(pageRec.Body.String(), "Node Details") {
		t.Errorf("GET /node/P07 status=%d", pageRec.Code)
	}

	// Detail HTML page for unknown node -> 404
	badPageReq := httptest.NewRequest(http.MethodGet, "/node/P99", nil)
	badPageRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(badPageRec, badPageReq)
	if badPageRec.Code != http.StatusNotFound {
		t.Errorf("GET /node/P99 status=%d, want 404", badPageRec.Code)
	}

	// Details API missing/unknown -> 400
	for _, target := range []string{"/api/node/details", "/api/node/details?name=P99"} {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		w := httptest.NewRecorder()
		srv.routes().ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("GET %s status=%d, want 400", target, w.Code)
		}
	}

	// Details API valid node -> 200 JSON NodeDetails
	apiReq := httptest.NewRequest(http.MethodGet, "/api/node/details?name=P07", nil)
	apiRec := httptest.NewRecorder()
	srv.routes().ServeHTTP(apiRec, apiReq)
	if apiRec.Code != http.StatusOK {
		t.Fatalf("GET /api/node/details?name=P07 status=%d", apiRec.Code)
	}
	var got models.NodeDetails
	if err := json.Unmarshal(apiRec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal NodeDetails: %v", err)
	}
	if got.Name != "P07" || !got.Online || got.CheckedAt.IsZero() {
		t.Errorf("unexpected NodeDetails: %+v", got)
	}
}
