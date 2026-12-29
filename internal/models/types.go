package models

import "time"

// Supported node role values matching config/inventory.json.
const (
	RoleControlPlane = "control-plane"
	RoleAgent        = "agent"
)

// Supported template execution ordering modes.
const (
	OrderAgentsFirst       = "agents_first"
	OrderControlPlaneFirst = "control_plane_first"
	OrderInventory         = "inventory_order"
)

// Settings holds runtime configuration loaded from config/settings.cfg.
type Settings struct {
	SSH struct {
		User           string // SSH login username.
		Port           int    // TCP port used for SSH connections.
		KeyPath        string // Filesystem path to the private key.
		TimeoutSeconds int    // Connection timeout in seconds.
	}
}

// Inventory represents the cluster node list loaded from config/inventory.json.
type Inventory struct {
	Nodes []Node `json:"nodes"`
}

// Node describes a single target host in the K3s cluster.
type Node struct {
	Name  string `json:"name"`  // Short display name (e.g. "P01").
	Host  string `json:"host"`  // IP address or hostname.
	Role  string `json:"role"`  // RoleControlPlane ("control-plane") or RoleAgent ("agent").
	Order int    `json:"order"` // Deterministic sort order within a role or inventory run.
}

// NodeStatus holds the result of a single health check performed on a Node.
type NodeStatus struct {
	Name          string
	Host          string
	Online        bool
	OSVersion     string
	OSUpdates     string
	EEPROMStatus  string
	K3sVersion    string
	RebootPending bool
	DiskUsage     string
	CgroupOK      bool
	Temp          string
	Uptime        string
	DurationMs    int64     // Total wall-clock duration of the check in milliseconds.
	CheckedAt     time.Time // Timestamp when this check completed.
	ErrorMsg      string
}

// NodeDetails holds extended diagnostic information displayed on a node's
// dedicated detail page (/node/{name}).
type NodeDetails struct {
	Name           string    `json:"name"`
	Host           string    `json:"host"`
	Role           string    `json:"role"`
	Hostname       string    `json:"hostname,omitempty"`
	Online         bool      `json:"online"`
	ErrorMsg       string    `json:"error_msg,omitempty"`
	CheckedAt      time.Time `json:"checked_at"`
	DurationMs     int64     `json:"duration_ms"`
	Kernel         string    `json:"kernel"`
	Arch           string    `json:"arch"`
	MemoryUsage    string    `json:"memory_usage"`
	LoadAvg        string    `json:"load_avg"`
	Disks          string    `json:"disks"`
	UpgradableList string    `json:"upgradable_list"`
	EEPROMDetails  string    `json:"eeprom_details"`
	K3sService     string    `json:"k3s_service"`
	K3sNodeInfo    string    `json:"k3s_node_info"`
	K3sLabels      string    `json:"k3s_labels"`
	K3sPods        string    `json:"k3s_pods"`
	Containers     string    `json:"containers"`
	K3sSource      string    `json:"k3s_source,omitempty"`
	K3sError       string    `json:"k3s_error,omitempty"`
}

// Template defines an allowlisted maintenance workflow compiled into the binary.
type Template struct {
	ID                   string `json:"id"`                     // Stable lookup identifier (allowlist key).
	Name                 string `json:"name"`                   // Human-readable display name.
	Description          string `json:"description"`            // Short explanation shown in the UI.
	OrderMode            string `json:"order_mode"`             // OrderAgentsFirst, OrderControlPlaneFirst, or OrderInventory.
	AgentParallel        int    `json:"agent_parallel"`         // Max concurrent agent nodes per phase (<= 0 defaults to 1).
	ControlPlaneParallel int    `json:"control_plane_parallel"` // Max concurrent control-plane nodes per phase (<= 0 defaults to 1).
	Steps                []Step `json:"steps"`                  // Ordered shell commands run on each node.
}

// Step represents a single named shell command within a Template.
type Step struct {
	Name    string `json:"name"`    // Human-readable step label for logs.
	Command string `json:"command"` // Fixed shell command executed over SSH.
}
