package models

type Settings struct {
	SSH struct {
		User           string
		Port           int
		KeyPath        string
		TimeoutSeconds int
	}
}

type Inventory struct {
	Nodes []Node `json:"nodes"`
}

type Node struct {
	Name  string `json:"name"`
	Host  string `json:"host"`
	Role  string `json:"role"`
	Order int    `json:"order"`
}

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
	ErrorMsg      string
}

type Template struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	OrderMode   string `json:"order_mode"` // "workers_first", "masters_first" of "inventory_order"
	Steps       []Step `json:"steps"`
}

type Step struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}
