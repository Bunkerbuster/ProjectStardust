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

// Start registers all HTTP routes and listens on addr until the process exits
// or the server returns an error.
func (s *Server) Start(addr string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/check", s.handleCheck)
	mux.HandleFunc("/api/templates", s.handleTemplates)
	mux.HandleFunc("/api/run", s.handleRun)

	fmt.Printf("\nWeb UI gestart op http://%s\n", addr)
	fmt.Println("Druk op Ctrl+C in de terminal om te stoppen.")
	return http.ListenAndServe(addr, mux)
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