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

	"golang.org/x/crypto/ssh"
	"ProjectStardust/internal/checker"
	"ProjectStardust/internal/loader"
	"ProjectStardust/internal/logger"
	"ProjectStardust/internal/models"
	"ProjectStardust/internal/runner"
)

//go:embed index.html
var indexHTML []byte

type Server struct {
	Settings  *models.Settings
	Inventory *models.Inventory
	SSHCfg    *ssh.ClientConfig
}

type templateInfo struct {
	File        string `json:"file"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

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

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(indexHTML)
}

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	results := make([]models.NodeStatus, 0, len(s.Inventory.Nodes))
	for _, node := range s.Inventory.Nodes {
		st := checker.CheckNode(node, s.Settings.SSH.Port, s.SSHCfg)
		results = append(results, st)
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(results)
}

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

	runner.ExecuteTemplate(tpl, s.Inventory.Nodes, s.Settings.SSH.Port, s.SSHCfg, webLog)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"output": buf.String(),
	})
}