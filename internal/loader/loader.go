package loader

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"ProjectStardust/internal/models"
)

func LoadSettings(path string) (*models.Settings, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	s := &models.Settings{}
	// Standaardwaarden voor het geval iets mist in het .cfg bestand
	s.SSH.Port = 22
	s.SSH.TimeoutSeconds = 15

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		// Sla lege regels en commentaar (# of ;) over
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}

		key := strings.TrimSpace(parts[0])
		val := strings.Trim(strings.TrimSpace(parts[1]), `"'`)

		switch key {
		case "ssh_user":
			s.SSH.User = val
		case "ssh_port":
			if p, err := strconv.Atoi(val); err == nil {
				s.SSH.Port = p
			}
		case "ssh_key_path":
			s.SSH.KeyPath = val
		case "ssh_timeout_seconds":
			if t, err := strconv.Atoi(val); err == nil {
				s.SSH.TimeoutSeconds = t
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}

	// ~ vervangen door echte home directory
	if strings.HasPrefix(s.SSH.KeyPath, "~/") {
		home, _ := os.UserHomeDir()
		s.SSH.KeyPath = filepath.Join(home, s.SSH.KeyPath[2:])
	}

	return s, nil
}

func LoadInventory(path string) (*models.Inventory, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var inv models.Inventory
	if err := json.Unmarshal(data, &inv); err != nil {
		return nil, err
	}
	return &inv, nil
}

func LoadTemplate(path string) (*models.Template, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tpl models.Template
	if err := json.Unmarshal(data, &tpl); err != nil {
		return nil, err
	}
	return &tpl, nil
}