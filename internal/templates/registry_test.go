package templates

import (
	"testing"

	"ProjectStardust/internal/models"
)

// TestListReturnsValidTemplates verifies that every registered template satisfies
// basic structural invariants (unique non-empty ID, name, valid OrderMode, positive
// parallelism settings, and non-empty step names/commands).
// Expected: 3 templates are returned and every invariant passes.
func TestListReturnsValidTemplates(t *testing.T) {
	list := List()
	if len(list) == 0 {
		t.Fatal("expected at least one registered template")
	}

	seen := make(map[string]bool, len(list))
	for _, tpl := range list {
		if tpl.ID == "" {
			t.Error("template has empty ID")
		}
		if seen[tpl.ID] {
			t.Errorf("duplicate template ID: %q", tpl.ID)
		}
		seen[tpl.ID] = true

		if tpl.Name == "" {
			t.Errorf("template %q has empty Name", tpl.ID)
		}
		switch tpl.OrderMode {
		case models.OrderAgentsFirst, models.OrderControlPlaneFirst, models.OrderInventory:
		default:
			t.Errorf("template %q has invalid OrderMode %q", tpl.ID, tpl.OrderMode)
		}
		if tpl.AgentParallel < 1 || tpl.ControlPlaneParallel < 1 {
			t.Errorf("template %q has non-positive parallelism: agent=%d control-plane=%d",
				tpl.ID, tpl.AgentParallel, tpl.ControlPlaneParallel)
		}
		if len(tpl.Steps) == 0 {
			t.Errorf("template %q has no steps", tpl.ID)
		}
		for i, step := range tpl.Steps {
			if step.Name == "" || step.Command == "" {
				t.Errorf("template %q step %d has empty name or command", tpl.ID, i)
			}
		}
	}
}

// TestGetAllowlistAndImmutability verifies that Get resolves known IDs, rejects
// unknown or path-traversal IDs, and returns copies that cannot mutate the registry.
// Input: known IDs ("os_update", "eeprom_update", "k3s_update", "reboot"), invalid IDs
// ("", "unknown", "../os_update", "os_update.json"), and a mutation on a returned step.
// Expected: known IDs succeed, invalid IDs return (zero, false), and mutating a
// returned template's Steps does not affect subsequent Get calls.
func TestGetAllowlistAndImmutability(t *testing.T) {
	for _, id := range []string{IDOSUpdate, IDEEPROMUpdate, IDK3sUpdate, IDReboot} {
		tpl, ok := Get(id)
		if !ok {
			t.Fatalf("expected Get(%q) to succeed", id)
		}
		if tpl.ID != id {
			t.Errorf("got ID %q, want %q", tpl.ID, id)
		}
	}

	for _, badID := range []string{"", "unknown", "../os_update", "os_update.json"} {
		if _, ok := Get(badID); ok {
			t.Errorf("expected Get(%q) to fail allowlist lookup", badID)
		}
	}

	tpl, _ := Get(IDOSUpdate)
	origCmd := tpl.Steps[0].Command
	tpl.Steps[0].Command = "rm -rf /"

	fresh, _ := Get(IDOSUpdate)
	if fresh.Steps[0].Command != origCmd {
		t.Errorf("registry was mutated: got %q, want %q", fresh.Steps[0].Command, origCmd)
	}
}
