package checker

import (
	"context"
	"fmt"
	"strings"

	"ProjectStardust/internal/models"
	"ProjectStardust/internal/pool"
	"ProjectStardust/internal/sshclient"
)

// DefaultMaxParallel is the default upper bound on concurrent node health checks.
const DefaultMaxParallel = 10

// CheckAllNodes runs CheckNode across all nodes concurrently using a bounded worker
// pool and returns the statuses in the exact same order as nodes.
//
// Input:
//   - ctx: cancellation context; if canceled, pending nodes are marked offline with ctx.Err().
//   - nodes: slice of cluster nodes to inspect.
//   - port: SSH port used for all nodes.
//   - conn: shared sshclient.Connector (safe for concurrent use).
//   - maxParallel: maximum simultaneous checks; values <= 0 default to 1 (sequential).
//
// Output: a slice of models.NodeStatus aligned 1-to-1 with nodes.
func CheckAllNodes(
	ctx context.Context,
	nodes []models.Node,
	port int,
	conn sshclient.Connector,
	maxParallel int,
) []models.NodeStatus {
	if ctx == nil {
		ctx = context.Background()
	}

	results := pool.Map(ctx, nodes, maxParallel, func(_ context.Context, node models.Node) models.NodeStatus {
		return CheckNode(node, port, conn)
	})

	// Populate identity and reason for any nodes skipped due to context cancellation.
	if err := ctx.Err(); err != nil {
		for i, node := range nodes {
			if results[i].Name == "" {
				results[i] = models.NodeStatus{
					Name:     node.Name,
					Host:     node.Host,
					Online:   false,
					ErrorMsg: err.Error(),
				}
			}
		}
	}

	return results
}

// CheckNode opens an SSH session to node on the given port using conn and runs
// a fixed set of read-only health checks over that single session.
//
// Input: target node, SSH port, and an sshclient.Connector (real client or test mock).
// Output: a models.NodeStatus populated with Name, Host, Online, and either ErrorMsg
// (when connecting fails) or the collected OS, apt, EEPROM, K3s, reboot, disk, cgroup,
// temperature, and uptime fields. Individual command errors are reported as "?" rather
// than aborting the entire node check.
func CheckNode(node models.Node, port int, conn sshclient.Connector) models.NodeStatus {
	status := models.NodeStatus{
		Name: node.Name,
		Host: node.Host,
	}

	addr := fmt.Sprintf("%s:%d", node.Host, port)

	sess, err := conn.Connect(addr)
	if err != nil {
		status.Online = false
		status.ErrorMsg = err.Error() // <-- Toont nu de exacte reden
		return status
	}
	defer sess.Close()
	status.Online = true

	// 1. OS versie (bijv. Debian 12)
	status.OSVersion = run(sess, `grep PRETTY_NAME /etc/os-release | cut -d '"' -f 2`)

	// 2. Aantal beschikbare OS updates (leest huidige apt cache)
	status.OSUpdates = run(sess, `apt list --upgradable 2>/dev/null | grep -v "Listing..." | wc -l`) + " updates"

	// 3. EEPROM versie & check of er een update is
	eepromRaw := run(sess, `sudo rpi-eeprom-update | grep -E "BOOTLOADER:|CURRENT:" | tr '\n' ' '`)
	if strings.Contains(eepromRaw, "update available") {
		status.EEPROMStatus = "UPDATE BESCHIKBAAR"
	} else if eepromRaw != "" {
		status.EEPROMStatus = "Up-to-date"
	} else {
		status.EEPROMStatus = "N.v.t."
	}

	// 4. k3s versie
	status.K3sVersion = run(sess, `k3s --version | head -n 1 | awk '{print $3}'`)

	// 5. Reboot check
	reboot := run(sess, `test -f /var/run/reboot-required && echo "JA" || echo "NEE"`)
	status.RebootPending = (reboot == "JA")

	// 6. Schijfruimte percentage van /
	status.DiskUsage = run(sess, `df -h / | awk 'NR==2 {print $5}'`)

	// 7. Cgroup memory check (voor k3s)
	cgroupOut := run(sess, `cat /boot/firmware/cmdline.txt /boot/cmdline.txt 2>/dev/null`)
	status.CgroupOK = strings.Contains(cgroupOut, "cgroup_enable=memory") && strings.Contains(cgroupOut, "cgroup_memory=1")

	// 8. Temperatuur
	status.Temp = run(sess, `vcgencmd measure_temp | cut -d '=' -f 2`)

	// 9. Uptime
	status.Uptime = run(sess, `uptime -p`)

	return status
}

// run executes cmd on sess and returns trimmed output, or "?" if execution fails.
func run(sess sshclient.Session, cmd string) string {
	out, err := sess.Run(cmd)
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(out)
}
