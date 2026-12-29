package runner

import (
	"fmt"
	"log"
	"sort"
	"strings"

	"ProjectStardust/internal/models"

	"golang.org/x/crypto/ssh"
)

func ExecuteTemplate(
	tpl *models.Template,
	nodes []models.Node,
	port int,
	sshCfg *ssh.ClientConfig,
	logger *log.Logger) {
	sorted := sortNodes(nodes, tpl.OrderMode)

	logger.Printf("=== Start template: %s ===", tpl.Name)
	logger.Printf("Volgorde modus: %s (%d nodes)", tpl.OrderMode, len(sorted))

	for _, node := range sorted {
		logger.Printf("\n--- Node: %s (%s | %s) ---", node.Name, node.Host, node.Role)

		addr := fmt.Sprintf("%s:%d", node.Host, port)

		client, err := ssh.Dial("tcp", addr, sshCfg)

		if err != nil {
			logger.Printf("FOUT: Kan niet verbinden met %s: %v", node.Name, err)
			continue
		}

		for i, step := range tpl.Steps {
			logger.Printf("  [%d/%d] %s...", i+1, len(tpl.Steps), step.Name)
			output, err := runCommand(client, step.Command)
			if err != nil {
				logger.Printf("  FOUT bij '%s': %v", step.Name, err)
				if output != "" {
					logger.Printf("  Output: %s", strings.TrimSpace(output))
				}
				break // Stop met vervolgstappen op deze node bij een fout
			}

			trimmed := strings.TrimSpace(output)
			if trimmed != "" {
				logger.Printf("  Output:\n%s", trimmed)
			} else {
				logger.Printf("  OK")
			}
		}

		client.Close()
		logger.Printf("--- Klaar met %s ---", node.Name)
	}

	logger.Printf("\n=== Template '%s' afgerond ===", tpl.Name)
}

func sortNodes(nodes []models.Node, mode string) []models.Node {
	// Kopie maken zodat de originele slice niet verandert
	result := make([]models.Node, len(nodes))
	copy(result, nodes)

	sort.SliceStable(result, func(i, j int) bool {
		if mode == "workers_first" && result[i].Role != result[j].Role {
			return result[i].Role == "worker"
		}
		if mode == "masters_first" && result[i].Role != result[j].Role {
			return result[i].Role == "master"
		}
		return result[i].Order < result[j].Order
	})
	return result
}

func runCommand(client *ssh.Client, cmd string) (string, error) {
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()

	out, err := session.CombinedOutput(cmd)
	return string(out), err
}
