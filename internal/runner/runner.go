package runner

import (
	"fmt"
	"log"
	"sort"
	"strings"

	"ProjectStardust/internal/models"
	"ProjectStardust/internal/sshclient"
)

// ExecuteTemplate sorts nodes according to tpl.OrderMode and executes every step
// of tpl on each node sequentially, writing progress and command output to logger.
//
// Input: template definition, node list, SSH port, sshclient.Connector, and target logger.
// Output: no return value; progress, step outputs, and errors are written to logger.
// A connection error or failing step stops only that node and moves on to the next.
func ExecuteTemplate(
	tpl *models.Template,
	nodes []models.Node,
	port int,
	conn sshclient.Connector,
	logger *log.Logger,
) {
	sorted := sortNodes(nodes, tpl.OrderMode)

	logger.Printf("=== Start template: %s ===", tpl.Name)
	logger.Printf("Volgorde modus: %s (%d nodes)", tpl.OrderMode, len(sorted))

	for _, node := range sorted {
		runNode(tpl, node, port, conn, logger)
	}

	logger.Printf("\n=== Template '%s' afgerond ===", tpl.Name)
}

// runNode opens a single SSH session for node, executes tpl.Steps in order, and
// guarantees the session is closed when the function returns.
// If a step returns an error, remaining steps for this node are skipped.
func runNode(
	tpl *models.Template,
	node models.Node,
	port int,
	conn sshclient.Connector,
	logger *log.Logger,
) {
	logger.Printf("\n--- Node: %s (%s | %s) ---", node.Name, node.Host, node.Role)

	addr := fmt.Sprintf("%s:%d", node.Host, port)

	sess, err := conn.Connect(addr)
	if err != nil {
		logger.Printf("FOUT: Kan niet verbinden met %s: %v", node.Name, err)
		return
	}
	defer sess.Close()

	for i, step := range tpl.Steps {
		logger.Printf("  [%d/%d] %s...", i+1, len(tpl.Steps), step.Name)
		output, err := sess.Run(step.Command)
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

	logger.Printf("--- Klaar met %s ---", node.Name)
}

// sortNodes returns a copy of nodes ordered by mode ("workers_first",
// "masters_first", or fallback to ascending Order).
// Note: currently checks "worker"/"master" roles; align with "agent"/"control-plane"
// when templates and sorting are revisited.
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
