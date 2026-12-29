package runner

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"sort"
	"strings"

	"ProjectStardust/internal/models"
	"ProjectStardust/internal/pool"
	"ProjectStardust/internal/sshclient"
)

// ExecuteTemplate sorts nodes according to tpl.OrderMode and executes every step
// of tpl on each node sequentially (maxParallel=1), streaming progress to logger.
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
	ExecuteTemplateConcurrent(context.Background(), tpl, nodes, port, conn, logger, 1)
}

// ExecuteTemplateConcurrent sorts nodes according to tpl.OrderMode and executes tpl
// across them with at most maxParallel nodes running simultaneously.
//
// When maxParallel <= 1, nodes run sequentially and log output streams live.
// When maxParallel > 1, each node buffers its own log lines via runNodeBuffered and
// the completed blocks are written atomically in sorted node order so output never
// interleaves across concurrent nodes.
//
// Input:
//   - ctx: cancellation context; if nil, context.Background() is used.
//   - tpl: template containing steps and OrderMode.
//   - nodes: slice of target nodes (never mutated).
//   - port: SSH port used for all nodes.
//   - conn: shared sshclient.Connector (safe for concurrent use).
//   - logger: destination logger for progress and step output.
//   - maxParallel: maximum simultaneous nodes; values <= 0 default to 1 (sequential).
//
// Output: no return value; all output is written to logger.
func ExecuteTemplateConcurrent(
	ctx context.Context,
	tpl *models.Template,
	nodes []models.Node,
	port int,
	conn sshclient.Connector,
	logger *log.Logger,
	maxParallel int,
) {
	if ctx == nil {
		ctx = context.Background()
	}

	sorted := sortNodes(nodes, tpl.OrderMode)

	logger.Printf("=== Start template: %s ===", tpl.Name)
	logger.Printf("Volgorde modus: %s (%d nodes)", tpl.OrderMode, len(sorted))

	runPhase(ctx, tpl, sorted, port, conn, logger, maxParallel)

	logger.Printf("\n=== Template '%s' afgerond ===", tpl.Name)
}

// ExecuteTemplatePhased runs tpl in role-based phases using the concurrency limits
// configured on tpl (AgentParallel and ControlPlaneParallel).
//
// Phase order:
//   - models.OrderAgentsFirst: agent nodes first, then control-plane nodes.
//   - models.OrderControlPlaneFirst: control-plane nodes first, then agent nodes.
//   - models.OrderInventory (or unknown): all nodes in a single sequential phase.
//
// Nodes with any other role are never silently skipped; they run in a final
// sequential phase ordered by Node.Order.
//
// Input: context, template definition, node list, SSH port, Connector, and logger.
// Output: no return value; progress, per-phase headers, and node outputs are logged.
func ExecuteTemplatePhased(
	ctx context.Context,
	tpl *models.Template,
	nodes []models.Node,
	port int,
	conn sshclient.Connector,
	logger *log.Logger,
) {
	if ctx == nil {
		ctx = context.Background()
	}

	logger.Printf("=== Start template: %s ===", tpl.Name)
	logger.Printf("Volgorde modus: %s (%d nodes)", tpl.OrderMode, len(nodes))

	phases := buildPhases(nodes, tpl)
	for _, p := range phases {
		if len(p.nodes) == 0 {
			continue
		}
		if ctx.Err() != nil {
			logger.Printf("Afgebroken vóór fase '%s': %v", p.name, ctx.Err())
			break
		}
		logger.Printf("\n=== Fase: %s (%d nodes, max %d tegelijk) ===", p.name, len(p.nodes), p.maxParallel)
		runPhase(ctx, tpl, p.nodes, port, conn, logger, p.maxParallel)
	}

	logger.Printf("\n=== Template '%s' afgerond ===", tpl.Name)
}

// phase groups a subset of nodes sharing the same role and concurrency limit.
type phase struct {
	name        string
	nodes       []models.Node
	maxParallel int
}

// normalizeParallel clamps non-positive concurrency settings to 1 (sequential).
func normalizeParallel(n int) int {
	if n <= 0 {
		return 1
	}
	return n
}

// buildPhases partitions nodes into ordered execution phases according to tpl.OrderMode.
// Within each phase, nodes are sorted by ascending Node.Order.
func buildPhases(nodes []models.Node, tpl *models.Template) []phase {
	if tpl.OrderMode != models.OrderAgentsFirst && tpl.OrderMode != models.OrderControlPlaneFirst {
		return []phase{{
			name:        models.OrderInventory,
			nodes:       sortNodes(nodes, models.OrderInventory),
			maxParallel: 1,
		}}
	}

	var agents, controlPlane, other []models.Node
	for _, n := range nodes {
		switch n.Role {
		case models.RoleAgent:
			agents = append(agents, n)
		case models.RoleControlPlane:
			controlPlane = append(controlPlane, n)
		default:
			other = append(other, n)
		}
	}

	agentPhase := phase{
		name:        models.RoleAgent,
		nodes:       sortNodes(agents, models.OrderInventory),
		maxParallel: normalizeParallel(tpl.AgentParallel),
	}
	cpPhase := phase{
		name:        models.RoleControlPlane,
		nodes:       sortNodes(controlPlane, models.OrderInventory),
		maxParallel: normalizeParallel(tpl.ControlPlaneParallel),
	}

	var phases []phase
	if tpl.OrderMode == models.OrderAgentsFirst {
		phases = []phase{agentPhase, cpPhase}
	} else {
		phases = []phase{cpPhase, agentPhase}
	}
	if len(other) > 0 {
		phases = append(phases, phase{
			name:        "other",
			nodes:       sortNodes(other, models.OrderInventory),
			maxParallel: 1,
		})
	}
	return phases
}

// runPhase executes tpl across nodes either sequentially (live streaming logs)
// or concurrently using pool.Map with buffered per-node log blocks.
func runPhase(
	ctx context.Context,
	tpl *models.Template,
	nodes []models.Node,
	port int,
	conn sshclient.Connector,
	logger *log.Logger,
	maxParallel int,
) {
	if maxParallel <= 1 {
		for _, node := range nodes {
			if ctx.Err() != nil {
				logger.Printf("Afgebroken vóór %s: %v", node.Name, ctx.Err())
				break
			}
			runNode(tpl, node, port, conn, logger)
		}
		return
	}

	blocks := pool.Map(ctx, nodes, maxParallel, func(_ context.Context, node models.Node) string {
		return runNodeBuffered(tpl, node, port, conn)
	})
	for i, block := range blocks {
		if block == "" {
			if ctx.Err() != nil {
				logger.Printf("Overgeslagen (%s): %v", nodes[i].Name, ctx.Err())
			}
			continue
		}
		logger.Print(block)
	}
}

// runNodeBuffered runs runNode against an isolated in-memory buffer so concurrent
// executions produce non-interleaved log blocks per node.
func runNodeBuffered(
	tpl *models.Template,
	node models.Node,
	port int,
	conn sshclient.Connector,
) string {
	var buf bytes.Buffer
	nodeLog := log.New(&buf, "", 0)
	runNode(tpl, node, port, conn, nodeLog)
	return strings.TrimRight(buf.String(), "\n")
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

// sortNodes returns a copy of nodes ordered by mode (models.OrderAgentsFirst,
// models.OrderControlPlaneFirst, or fallback to ascending Node.Order).
// The input slice is never mutated.
func sortNodes(nodes []models.Node, mode string) []models.Node {
	result := make([]models.Node, len(nodes))
	copy(result, nodes)

	sort.SliceStable(result, func(i, j int) bool {
		if mode == models.OrderAgentsFirst && result[i].Role != result[j].Role {
			if result[i].Role == models.RoleAgent {
				return true
			}
			if result[j].Role == models.RoleAgent {
				return false
			}
		}
		if mode == models.OrderControlPlaneFirst && result[i].Role != result[j].Role {
			if result[i].Role == models.RoleControlPlane {
				return true
			}
			if result[j].Role == models.RoleControlPlane {
				return false
			}
		}
		return result[i].Order < result[j].Order
	})
	return result
}
