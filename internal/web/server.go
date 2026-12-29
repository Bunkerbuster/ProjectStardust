package web

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"ProjectStardust/internal/checker"
	"ProjectStardust/internal/logger"
	"ProjectStardust/internal/models"
	"ProjectStardust/internal/runner"
	"ProjectStardust/internal/sshclient"
	"ProjectStardust/internal/templates"
)

//go:embed index.html
var indexHTML []byte

// Server exposes the local HTTP dashboard and JSON API for health checks and
// template execution. It delegates all SSH operations to the injected Connector.
type Server struct {
	Settings  *models.Settings    // Loaded SSH port and connection settings.
	Inventory *models.Inventory   // Cluster nodes to inspect or update.
	SSH       sshclient.Connector // Shared SSH connector (real client or test mock).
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

// routes builds the HTTP router for the dashboard and API endpoints.
// Extracting route registration lets unit tests exercise handlers via httptest.
func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/check", s.handleCheck)
	mux.HandleFunc("/api/check/stream", s.handleCheckStream)
	mux.HandleFunc("/api/templates", s.handleTemplates)
	mux.HandleFunc("/api/run", s.handleRun)
	return mux
}

// Start registers all HTTP routes and listens on addr until the process exits
// or the server returns an error.
func (s *Server) Start(addr string) error {
	fmt.Printf("\nWeb UI gestart op http://%s\n", addr)
	fmt.Println("Druk op Ctrl+C in de terminal om te stoppen.")
	return http.ListenAndServe(addr, s.routes())
}

// handleIndex serves the embedded index.html page as UTF-8 HTML.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(indexHTML)
}

// handleCheck runs checker.CheckAllNodes concurrently for every node in Inventory
// (canceled if the HTTP client disconnects) and returns the ordered NodeStatus slice as JSON.
func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	results := checker.CheckAllNodes(r.Context(), s.Inventory.Nodes, s.Settings.SSH.Port, s.SSH, checker.DefaultMaxParallel)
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
// as each node completes, so the Web UI updates rows live instead of waiting
// for the slowest node.
//
// Events emitted:
//   - "start": {"total": N, "max_parallel": M, "nodes": [{"name": ..., "host": ...}]}
//   - "node":  {"index": i, "status": <models.NodeStatus>} (in completion order)
//   - "done":  {"total_ms": D}
func (s *Server) handleCheckStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming wordt niet ondersteund", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	type nodeSummary struct {
		Name string `json:"name"`
		Host string `json:"host"`
	}
	summaries := make([]nodeSummary, len(s.Inventory.Nodes))
	for i, n := range s.Inventory.Nodes {
		summaries[i] = nodeSummary{Name: n.Name, Host: n.Host}
	}

	started := time.Now()
	writeSSE(w, flusher, "start", map[string]any{
		"total":        len(s.Inventory.Nodes),
		"max_parallel": checker.DefaultMaxParallel,
		"nodes":        summaries,
	})

	checker.CheckAllNodesStream(
		r.Context(),
		s.Inventory.Nodes,
		s.Settings.SSH.Port,
		s.SSH,
		checker.DefaultMaxParallel,
		func(index int, st models.NodeStatus) {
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

// handleRun accepts POST {"id":"<template-id>"}, validates the ID against the
// compiled-in templates registry (allowlist), runs the template in role-based
// phases across Inventory, logs to stdout + log file + response buffer, and
// returns JSON {"output":"..."}.
func (s *Server) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Alleen POST toegestaan", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Ongeldig verzoek", http.StatusBadRequest)
		return
	}

	tpl, ok := templates.Get(req.ID)
	if !ok {
		http.Error(w, "Onbekend template ID", http.StatusBadRequest)
		return
	}

	// Log naar bestand, console én een buffer voor de browser
	prefix := strings.ReplaceAll(strings.ToLower(tpl.Name), " ", "_")
	_, logFile, err := logger.Init("logs", prefix)
	if err != nil {
		http.Error(w, "Kan logbestand niet aanmaken: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer logFile.Close()

	var buf bytes.Buffer
	multiWriter := io.MultiWriter(os.Stdout, logFile, &buf)
	webLog := log.New(multiWriter, "", log.Ldate|log.Ltime)

	runner.ExecuteTemplatePhased(r.Context(), &tpl, s.Inventory.Nodes, s.Settings.SSH.Port, s.SSH, webLog)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"output": buf.String(),
	})
}