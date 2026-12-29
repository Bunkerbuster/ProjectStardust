package checker

import (
	"fmt"
	"strings"
	"time"

	"ProjectStardust/internal/models"
	"ProjectStardust/internal/sshclient"
)

// isValidK8sName verifies that name contains only characters safe for a
// Kubernetes node name and shell argument (letters, digits, '.', '-', '_').
// Rejecting anything else prevents shell injection from unexpected hostname output.
func isValidK8sName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, r := range name {
		isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'
		if !isLetter && !isDigit && r != '.' && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// runRaw executes cmd on sess and returns trimmed output, falling back to fallback
// when the command fails or produces empty output.
func runRaw(sess sshclient.Session, cmd string, fallback string) string {
	out, err := sess.Run(cmd)
	trimmed := strings.TrimSpace(out)
	if err != nil {
		if trimmed != "" {
			return trimmed
		}
		return fallback
	}
	if trimmed == "" {
		return fallback
	}
	return trimmed
}

// CheckNodeDetails gathers extended OS, storage, apt, EEPROM, container, and K3s
// diagnostics for a single node detail page.
//
// K3s worker/agent nodes typically lack kubectl cluster access, so when controlPlane
// is provided and differs from node, a separate SSH session to controlPlane queries
// node status, labels, and scheduled pods across all namespaces. When node itself
// is the control-plane node, the existing SSH session is reused.
//
// Input:
//   - node: target node to inspect.
//   - controlPlane: optional control-plane node used to run kubectl queries (may be nil).
//   - port: SSH port used for connections.
//   - conn: shared sshclient.Connector.
//
// Output: populated models.NodeDetails with CheckedAt and DurationMs set. Errors on
// optional sections (such as kubectl) are captured in K3sError without failing OS checks.
func CheckNodeDetails(
	node models.Node,
	controlPlane *models.Node,
	port int,
	conn sshclient.Connector,
) models.NodeDetails {
	started := time.Now()
	details := models.NodeDetails{
		Name: node.Name,
		Host: node.Host,
		Role: node.Role,
	}

	addr := fmt.Sprintf("%s:%d", node.Host, port)
	sess, err := conn.Connect(addr)
	if err != nil {
		details.Online = false
		details.ErrorMsg = err.Error()
		details.DurationMs = time.Since(started).Milliseconds()
		details.CheckedAt = time.Now()
		return details
	}
	defer sess.Close()
	details.Online = true

	// Host & OS diagnostics.
	details.Hostname = run(sess, `hostname`)
	details.Kernel = run(sess, `uname -r`)
	details.Arch = run(sess, `uname -m`)
	details.MemoryUsage = runRaw(sess, `free -h`, "Unavailable")
	details.LoadAvg = runRaw(sess, `uptime`, "Unavailable")
	details.Disks = runRaw(sess, `df -h -x tmpfs -x devtmpfs -x squashfs -x overlay`, "Unavailable")
	details.UpgradableList = runRaw(sess, `apt list --upgradable 2>/dev/null | grep -v "^Listing"`, "No upgradable packages")
	// rpi-eeprom-update exits 1 when an update is available; append "|| true" to capture full output.
	details.EEPROMDetails = runRaw(sess, `sudo rpi-eeprom-update || true`, "Unavailable")

	// K3s systemd service and local container runtime status.
	details.K3sService = runRaw(
		sess,
		`if systemctl is-active --quiet k3s; then echo "k3s: active"; elif systemctl is-active --quiet k3s-agent; then echo "k3s-agent: active"; else echo "inactive / unknown"; fi`,
		"unknown",
	)
	details.Containers = runRaw(sess, `sudo k3s crictl ps -a 2>/dev/null`, "Unavailable")

	// Cluster-level K3s info (node status, labels, pods across all namespaces).
	queryK3sDetails(&details, node, sess, controlPlane, port, conn)

	details.DurationMs = time.Since(started).Milliseconds()
	details.CheckedAt = time.Now()
	return details
}

// queryK3sDetails fills K3sNodeInfo, K3sLabels, and K3sPods using kubectl on a
// control-plane node. Reuses targetSess when node itself is the control-plane host.
func queryK3sDetails(
	details *models.NodeDetails,
	node models.Node,
	targetSess sshclient.Session,
	controlPlane *models.Node,
	port int,
	conn sshclient.Connector,
) {
	if !isValidK8sName(details.Hostname) {
		details.K3sError = fmt.Sprintf("invalid hostname for kubectl query: %q", details.Hostname)
		return
	}

	var cpSess sshclient.Session
	if node.Role == models.RoleControlPlane {
		cpSess = targetSess
		details.K3sSource = node.Name
	} else if controlPlane != nil {
		cpAddr := fmt.Sprintf("%s:%d", controlPlane.Host, port)
		s, err := conn.Connect(cpAddr)
		if err != nil {
			details.K3sError = fmt.Sprintf("could not connect to control-plane %s: %v", controlPlane.Name, err)
			return
		}
		defer s.Close()
		cpSess = s
		details.K3sSource = controlPlane.Name
	} else {
		details.K3sError = "no control-plane node available in inventory"
		return
	}

	k8sNode := details.Hostname
	details.K3sNodeInfo = runRaw(cpSess, fmt.Sprintf(`sudo k3s kubectl get node %s -o wide`, k8sNode), "Unavailable")
	details.K3sLabels = runRaw(cpSess, fmt.Sprintf(`sudo k3s kubectl get node %s --show-labels`, k8sNode), "Unavailable")
	details.K3sPods = runRaw(
		cpSess,
		fmt.Sprintf(`sudo k3s kubectl get pods --all-namespaces --field-selector spec.nodeName=%s -o wide`, k8sNode),
		"No pods found or unavailable",
	)
}
