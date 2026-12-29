package web

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"ProjectStardust/internal/checker"
	"ProjectStardust/internal/logger"
	"ProjectStardust/internal/models"
	"ProjectStardust/internal/runner"
	"ProjectStardust/internal/sshclient"
	"ProjectStardust/internal/statuscache"
	"ProjectStardust/internal/templates"
)

//go:embed index.html
var indexHTML []byte

//go:embed node.html
var nodeHTML []byte

// Server exposes the local HTTP dashboard and JSON API for health checks and
// template execution. It delegates all SSH operations to the injected Connector.
type Server struct {
	Settings     *models.Settings    // Loaded SSH port and connection settings.
	Inventory    *models.Inventory   // Cluster nodes to inspect or update.
	SSH          sshclient.Connector // Shared SSH connector (real client or test mock).
	Cache        *statuscache.Cache  // Optional in-memory snapshot cache shared with background polling.
	PollInterval time.Duration       // Background poll interval; 0 disables automatic polling.
}

// templateInfo is the JSON DTO returned by GET /api/templates for the UI buttons.
type templateInfo struct {
	ID                   string `json:"id"`                     // Allowlisted template identifier.
	Name                 string `json:"name"`                   // Display name shown on the button.
	Description          string `json:"description"`            // Tooltip description for the UI.
	OrderMode            string `json:"order_mode"`             // Phase order mode.
	AgentParallel        int    `json:"agent_parallel"`         // Max concurrent agent nodes.
	ControlPlaneParallel int    `json:"control_plane_parallel"` // Max concurrent control-plane nodes.
}

// nodeInfo is the lightweight JSON DTO returned by GET /api/nodes so the UI can
// render selection checkboxes before running any SSH check.
type nodeInfo struct {
	Name string `json:"name"` // Display identifier (e.g. "P01").
	Host string `json:"host"` // IP address or hostname.
	Role string `json:"role"` // "control-plane" or "agent".
}

// selectNodes filters inventory down to the requested node names while preserving
// inventory order and removing duplicates.
//
// Security: every requested name must exist in inventory (allowlist check).
// Input:
//   - inventory: full slice of known cluster nodes.
//   - names: requested node names; if empty, all inventory nodes are returned.
//
// Output: a new slice of matching models.Node, or an error listing any unknown node name.
func selectNodes(inventory []models.Node, names []string) ([]models.Node, error) {
	if len(names) == 0 {
		out := make([]models.Node, len(inventory))
		copy(out, inventory)
		return out, nil
	}

	known := make(map[string]bool, len(inventory))
	for _, n := range inventory {
		known[n.Name] = true
	}

	requested := make(map[string]bool, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if !known[name] {
			return nil, fmt.Errorf("unknown node: %s", name)
		}
		requested[name] = true
	}

	if len(requested) == 0 {
		out := make([]models.Node, len(inventory))
		copy(out, inventory)
		return out, nil
	}

	var out []models.Node
	for _, n := range inventory {
		if requested[n.Name] {
			out = append(out, n)
		}
	}
	return out, nil
}

// parseNodesQuery parses a comma-separated "nodes" query parameter into individual
// trimmed names, ignoring blank entries.
func parseNodesQuery(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	names := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			names = append(names, trimmed)
		}
	}
	return names
}

// routes builds the HTTP router for the dashboard and API endpoints.
// Extracting route registration lets unit tests exercise handlers via httptest.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/node/", s.handleNodePage)
	mux.HandleFunc("/api/nodes", s.handleNodes)
	mux.HandleFunc("/api/node/details", s.handleNodeDetails)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/check", s.handleCheck)
	mux.HandleFunc("/api/check/stream", s.handleCheckStream)
	mux.HandleFunc("/api/templates", s.handleTemplates)
	mux.HandleFunc("/api/run", s.handleRun)
	mux.HandleFunc("/api/run/stream", s.handleRunStream)
	return mux
}

// findNode looks up a node by exact name in s.Inventory.Nodes.
func (s *Server) findNode(name string) (models.Node, bool) {
	for _, n := range s.Inventory.Nodes {
		if n.Name == name {
			return n, true
		}
	}
	return models.Node{}, false
}

// findControlPlane returns a pointer to the first control-plane node in Inventory,
// or nil if none is configured.
func (s *Server) findControlPlane() *models.Node {
	for i := range s.Inventory.Nodes {
		if s.Inventory.Nodes[i].Role == models.RoleControlPlane {
			return &s.Inventory.Nodes[i]
		}
	}
	return nil
}

// handleNodePage serves the embedded node.html detail page for /node/{name}.
// Returns HTTP 404 when the requested node name is not in Inventory.
func (s *Server) handleNodePage(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/node/")
	if name == "" || strings.Contains(name, "/") {
		http.NotFound(w, r)
		return
	}
	if _, ok := s.findNode(name); !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(nodeHTML)
}

// handleNodeDetails runs checker.CheckNodeDetails for the requested node
// (?name=P07) and returns extended OS, storage, apt, EEPROM, container, and K3s
// diagnostics as JSON. Returns HTTP 400 when name is missing or unknown.
func (s *Server) handleNodeDetails(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	if name == "" {
		http.Error(w, "missing node name", http.StatusBadRequest)
		return
	}
	node, ok := s.findNode(name)
	if !ok {
		http.Error(w, "unknown node: "+name, http.StatusBadRequest)
		return
	}

	details := checker.CheckNodeDetails(node, s.findControlPlane(), s.Settings.SSH.Port, s.SSH)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(details)
}

// handleStatus returns the latest cached Snapshot immediately without making any
// SSH calls. Nodes that have never been checked are omitted.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	snap := s.Cache.Snapshot(s.Inventory.Nodes)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(snap)
}

// handleNodes returns all nodes from Inventory as a JSON array of nodeInfo so
// the Web UI can populate selection checkboxes immediately on load.
func (s *Server) handleNodes(w http.ResponseWriter, r *http.Request) {
	list := make([]nodeInfo, 0, len(s.Inventory.Nodes))
	for _, n := range s.Inventory.Nodes {
		list = append(list, nodeInfo{
			Name: n.Name,
			Host: n.Host,
			Role: n.Role,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(list)
}

// Start registers all HTTP routes, launches optional background polling when both
// Cache and PollInterval are configured, and listens on addr until the server stops.
func (s *Server) Start(addr string) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if s.Cache != nil && s.PollInterval > 0 {
		poller := statuscache.NewPoller(s.PollInterval, func(pollCtx context.Context) {
			checker.CheckAllNodesStream(
				pollCtx,
				s.Inventory.Nodes,
				s.Settings.SSH.Port,
				s.SSH,
				checker.DefaultMaxParallel,
				func(_ int, st models.NodeStatus) {
					s.Cache.Update(st)
				},
			)
			if pollCtx.Err() == nil {
				s.Cache.SetLastPollAt(time.Now())
			}
		})
		go func() {
			poller.RunOnce(ctx)
			poller.Start(ctx)
		}()
		fmt.Printf("Background health polling enabled (every %s).\n", s.PollInterval)
	}

	fmt.Printf("\nWeb UI started at http://%s\n", addr)
	fmt.Println("Press Ctrl+C in the terminal to stop.")
	return http.ListenAndServe(addr, s.routes())
}

// handleIndex serves the embedded index.html page as UTF-8 HTML.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(indexHTML)
}

// handleCheck runs checker.CheckAllNodes concurrently for the selected nodes
// (optional ?nodes=P01,P04; defaults to all nodes), updates Cache for each node,
// and returns JSON NodeStatus rows. Returns HTTP 400 if any requested node name
// is not in Inventory.
func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	nodes, err := selectNodes(s.Inventory.Nodes, parseNodesQuery(r.URL.Query().Get("nodes")))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	results := checker.CheckAllNodes(r.Context(), nodes, s.Settings.SSH.Port, s.SSH, checker.DefaultMaxParallel)
	for _, st := range results {
		s.Cache.Update(st)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(results)
}

// writeSSE writes a single Server-Sent Event frame and flushes it immediately.
func writeSSE(w http.ResponseWriter, flusher http.Flusher, event string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
	flusher.Flush()
}

// handleCheckStream streams health check results over Server-Sent Events (SSE)
// as each selected node completes (optional ?nodes=P01,P04; defaults to all nodes).
// Returns HTTP 400 if any requested node name is not in Inventory.
//
// Events emitted:
//   - "start": {"total": N, "max_parallel": M, "nodes": [{"name": ..., "host": ...}]}
//   - "node":  {"index": i, "status": <models.NodeStatus>} (in completion order)
//   - "done":  {"total_ms": D}
func (s *Server) handleCheckStream(w http.ResponseWriter, r *http.Request) {
	nodes, err := selectNodes(s.Inventory.Nodes, parseNodesQuery(r.URL.Query().Get("nodes")))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming is not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	type nodeSummary struct {
		Name string `json:"name"`
		Host string `json:"host"`
	}
	summaries := make([]nodeSummary, len(nodes))
	for i, n := range nodes {
		summaries[i] = nodeSummary{Name: n.Name, Host: n.Host}
	}

	started := time.Now()
	writeSSE(w, flusher, "start", map[string]any{
		"total":        len(nodes),
		"max_parallel": checker.DefaultMaxParallel,
		"nodes":        summaries,
	})

	checker.CheckAllNodesStream(
		r.Context(),
		nodes,
		s.Settings.SSH.Port,
		s.SSH,
		checker.DefaultMaxParallel,
		func(index int, st models.NodeStatus) {
			s.Cache.Update(st)
			writeSSE(w, flusher, "node", map[string]any{
				"index":  index,
				"status": st,
			})
		},
	)

	writeSSE(w, flusher, "done", map[string]any{
		"total_ms": time.Since(started).Milliseconds(),
	})
}

// handleTemplates returns metadata for all compiled-in templates from the
// templates registry as a JSON array of templateInfo objects.
func (s *Server) handleTemplates(w http.ResponseWriter, r *http.Request) {
	registered := templates.List()
	list := make([]templateInfo, 0, len(registered))
	for _, tpl := range registered {
		list = append(list, templateInfo{
			ID:                   tpl.ID,
			Name:                 tpl.Name,
			Description:          tpl.Description,
			OrderMode:            tpl.OrderMode,
			AgentParallel:        tpl.AgentParallel,
			ControlPlaneParallel: tpl.ControlPlaneParallel,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(list)
}

// handleRun accepts POST {"id":"<template-id>","nodes":["P04",...]}, validates
// both the template ID and every node name against allowlists, runs the template
// in role-based phases across the selected nodes (or all nodes when omitted), logs
// to stdout + log file + response buffer, and returns JSON {"output":"..."}.
func (s *Server) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Only POST is allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		ID    string   `json:"id"`
		Nodes []string `json:"nodes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	tpl, ok := templates.Get(req.ID)
	if !ok {
		http.Error(w, "Unknown template ID", http.StatusBadRequest)
		return
	}

	nodes, err := selectNodes(s.Inventory.Nodes, req.Nodes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Log to file, stdout, and a response buffer for the browser
	prefix := strings.ReplaceAll(strings.ToLower(tpl.Name), " ", "_")
	_, logFile, err := logger.Init("logs", prefix)
	if err != nil {
		http.Error(w, "Failed to create log file: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer logFile.Close()

	var buf bytes.Buffer
	multiWriter := io.MultiWriter(os.Stdout, logFile, &buf)
	webLog := log.New(multiWriter, "", log.Ldate|log.Ltime)

	runner.ExecuteTemplatePhased(r.Context(), &tpl, nodes, s.Settings.SSH.Port, s.SSH, webLog)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"output": buf.String(),
	})
}

// sseLogWriter adapts an http.ResponseWriter + http.Flusher to io.Writer so
// log.Logger output is pushed immediately to the browser as SSE "log" events.
// A mutex serializes concurrent Write calls safely.
type sseLogWriter struct {
	mu      sync.Mutex
	w       http.ResponseWriter
	flusher http.Flusher
}

// Write forwards p as an SSE "log" event frame and flushes immediately.
func (sw *sseLogWriter) Write(p []byte) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	writeSSE(sw.w, sw.flusher, "log", map[string]string{"text": string(p)})
	return len(p), nil
}

// handleRunStream accepts POST {"id":"<template-id>","nodes":["P04",...]},
// validates both allowlists before starting the stream (returning HTTP 400 on
// invalid input), and streams template log output live over SSE while also
// writing to stdout and the timestamped log file in logs/.
//
// Events emitted:
//   - "log":  {"text": "<log chunk>"}
//   - "done": {"status": "completed"}
func (s *Server) handleRunStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Only POST is allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		ID    string   `json:"id"`
		Nodes []string `json:"nodes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	tpl, ok := templates.Get(req.ID)
	if !ok {
		http.Error(w, "Unknown template ID", http.StatusBadRequest)
		return
	}

	nodes, err := selectNodes(s.Inventory.Nodes, req.Nodes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming is not supported", http.StatusInternalServerError)
		return
	}

	prefix := strings.ReplaceAll(strings.ToLower(tpl.Name), " ", "_")
	_, logFile, err := logger.Init("logs", prefix)
	if err != nil {
		http.Error(w, "Failed to create log file: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer logFile.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	sseWriter := &sseLogWriter{w: w, flusher: flusher}
	multiWriter := io.MultiWriter(os.Stdout, logFile, sseWriter)
	webLog := log.New(multiWriter, "", log.Ldate|log.Ltime)

	runner.ExecuteTemplatePhased(r.Context(), &tpl, nodes, s.Settings.SSH.Port, s.SSH, webLog)

	sseWriter.mu.Lock()
	writeSSE(w, flusher, "done", map[string]string{"status": "completed"})
	sseWriter.mu.Unlock()
}