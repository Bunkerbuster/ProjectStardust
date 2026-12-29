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
	"path/filepath"
	"strings"

	"ProjectStardust/internal/checker"
	"ProjectStardust/internal/loader"
	"ProjectStardust/internal/logger"
	"ProjectStardust/internal/models"
	"ProjectStardust/internal/runner"
	"ProjectStardust/internal/sshclient"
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
	File        string `json:"file"`        // Filename inside templates/.
	Name        string `json:"name"`        // Display name shown on the button.
	Description string `json:"description"` // Tooltip description for the UI.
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

// handleCheck runs checker.CheckNode for every node in Inventory and returns
// the resulting slice of models.NodeStatus as JSON.
func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	results := make([]models.NodeStatus, 0, len(s.Inventory.Nodes))
	for _, node := range s.Inventory.Nodes {
		st := checker.CheckNode(node, s.Settings.SSH.Port, s.SSH)
		results = append(results, st)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(results)
}

// handleTemplates reads all valid *.json files in templates/ and returns their
// metadata as a JSON array of templateInfo objects.
func (s *Server) handleTemplates(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir("templates")
	if err != nil {
		http.Error(w, "Kan templates map niet lezen: "+err.Error(), http.StatusInternalServerError)
		return
	}

	var list []templateInfo
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join("templates", entry.Name())
		tpl, err := loader.LoadTemplate(path)
		if err != nil {
			continue
		}
		list = append(list, templateInfo{
			File:        entry.Name(),
			Name:        tpl.Name,
			Description: tpl.Description,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(list)
}

// handleRun accepts POST {"file":"<name>.json"}, executes that template from
// templates/ across Inventory, logs to stdout + log file + response buffer, and
// returns JSON {"output":"..."}. Only base filenames within templates/ are allowed.
func (s *Server) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Alleen POST toegestaan", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		File string `json:"file"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Ongeldig verzoek", http.StatusBadRequest)
		return
	}

	// Veiligheidscheck: alleen bestandsnamen binnen templates/ toestaan
	cleanName := filepath.Base(req.File)
	path := filepath.Join("templates", cleanName)

	tpl, err := loader.LoadTemplate(path)
	if err != nil {
		http.Error(w, "Kan template niet laden: "+err.Error(), http.StatusBadRequest)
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

	runner.ExecuteTemplate(tpl, s.Inventory.Nodes, s.Settings.SSH.Port, s.SSH, webLog)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"output": buf.String(),
	})
}