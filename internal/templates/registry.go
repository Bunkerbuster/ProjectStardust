package templates

import "ProjectStardust/internal/models"

// Built-in template identifiers used as allowlist keys across the CLI and Web UI.
const (
	IDOSUpdate     = "os_update"
	IDEEPROMUpdate = "eeprom_update"
	IDK3sUpdate    = "k3s_update"
	IDReboot       = "reboot"
)

// registry holds all compiled-in maintenance templates in deterministic display order.
// Defining templates in Go code instead of mutable JSON files prevents untrusted
// disk edits or path-traversal attempts from executing arbitrary shell commands.
var registry = []models.Template{
	{
		ID:                   IDOSUpdate,
		Name:                 "OS Update (gefaseerd)",
		Description:          "Ververst pakketlijsten, voert upgrade uit en checkt of een reboot nodig is.",
		OrderMode:            models.OrderAgentsFirst,
		AgentParallel:        3,
		ControlPlaneParallel: 1, // Keep control-plane sequential to protect K3s quorum.
		Steps: []models.Step{
			{
				Name:    "Pakketlijst verversen",
				Command: "sudo apt-get update -y",
			},
			{
				Name:    "Systeem upgraden",
				Command: "sudo DEBIAN_FRONTEND=noninteractive apt-get upgrade -y",
			},
			{
				Name:    "Oude pakketten opruimen",
				Command: "sudo apt-get autoremove -y",
			},
			{
				Name:    "Check reboot nodig",
				Command: "if [ -f /var/run/reboot-required ]; then echo 'REBOOT NODIG'; else echo 'Geen reboot nodig'; fi",
			},
		},
	},
	{
		ID:                   IDEEPROMUpdate,
		Name:                 "EEPROM Update",
		Description:          "Controleert en past beschikbare Raspberry Pi bootloader/EEPROM updates toe.",
		OrderMode:            models.OrderAgentsFirst,
		AgentParallel:        3,
		ControlPlaneParallel: 1,
		Steps: []models.Step{
			{
				Name:    "EEPROM status controleren",
				// rpi-eeprom-update exits with status 1 when an update IS available;
				// append "|| true" so the runner continues to step 2 instead of aborting.
				Command: "sudo rpi-eeprom-update || true",
			},
			{
				Name:    "EEPROM update klaarzetten",
				Command: "sudo rpi-eeprom-update -a",
			},
		},
	},
	{
		ID:                   IDK3sUpdate,
		Name:                 "K3s Update (masters eerst)",
		Description:          "Toont huidige k3s versie. Pas de versie in het commando aan voordat je uitvoert.",
		OrderMode:            models.OrderControlPlaneFirst,
		AgentParallel:        1,
		ControlPlaneParallel: 1,
		Steps: []models.Step{
			{
				Name:    "Huidige k3s versie",
				Command: "k3s --version | head -n 1",
			},
		},
	},
	{
		ID:                   IDReboot,
		Name:                 "Reboot Nodes",
		Description:          "Schedules a graceful reboot (2s delay) on the selected nodes. Runs sequentially (agents first, then control-plane) to keep the cluster safe.",
		OrderMode:            models.OrderAgentsFirst,
		AgentParallel:        1, // Sequential so workloads can settle and logs stream live.
		ControlPlaneParallel: 1, // Keep control-plane sequential to protect K3s quorum.
		Steps: []models.Step{
			{
				Name:    "Schedule reboot",
				Command: "sudo systemd-run --on-active=2s systemctl reboot && echo 'Reboot scheduled in 2s'",
			},
		},
	},
}

// cloneTemplate returns a copy of tpl including a freshly allocated Steps slice
// so callers cannot accidentally mutate the package-level registry.
func cloneTemplate(tpl models.Template) models.Template {
	steps := make([]models.Step, len(tpl.Steps))
	copy(steps, tpl.Steps)
	tpl.Steps = steps
	return tpl
}

// List returns copies of all registered maintenance templates in display order.
// Output: a new slice of models.Template safe for callers to read or modify.
func List() []models.Template {
	out := make([]models.Template, len(registry))
	for i, tpl := range registry {
		out[i] = cloneTemplate(tpl)
	}
	return out
}

// Get looks up a compiled-in template by its allowlisted ID.
// Input: template identifier (for example "os_update").
// Output: a deep copy of the matching models.Template and true, or a zero value
// and false if the ID is not present in the registry.
func Get(id string) (models.Template, bool) {
	for _, tpl := range registry {
		if tpl.ID == id {
			return cloneTemplate(tpl), true
		}
	}
	return models.Template{}, false
}
