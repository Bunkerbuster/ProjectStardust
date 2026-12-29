package main

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"ProjectStardust/internal/checker"
	"ProjectStardust/internal/loader"
	"ProjectStardust/internal/logger"
	"ProjectStardust/internal/models"
	"ProjectStardust/internal/runner"
	"ProjectStardust/internal/sshclient"
	"ProjectStardust/internal/statuscache"
	"ProjectStardust/internal/templates"
	"ProjectStardust/internal/web"
)

// main loads configuration and inventory, initializes the shared SSH connector,
// and dispatches the selected CLI menu action (health check, template run, or Web UI).
func main() {
	settings, err := loader.LoadSettings("config/settings.cfg")
	if err != nil {
		log.Fatalf("Fout bij laden settings.cfg: %v", err)
	}
	inventory, err := loader.LoadInventory("config/inventory.json")
	if err != nil {
		log.Fatalf("Fout bij laden inventory.json: %v", err)
	}

	sshCfg, err := sshclient.NewClientConfig(sshclient.Config{
		User:    settings.SSH.User,
		KeyPath: settings.SSH.KeyPath,
		Timeout: time.Duration(settings.SSH.TimeoutSeconds) * time.Second,
	})
	if err != nil {
		log.Fatalf("Fout bij laden SSH key: %v", err)
	}
	sshConn := sshclient.NewClient(sshCfg)

	fmt.Println("\n=== Project Stardust - K3s Cluster Tool ===")
	fmt.Println("1. Health check (alle nodes controleren)")
	fmt.Println("2. OS Update template uitvoeren")
	fmt.Println("3. EEPROM Update template uitvoeren")
	fmt.Println("4. K3s Update template uitvoeren")
	fmt.Println("5. Lokale Web UI starten (http://127.0.0.1:8080)")
	fmt.Println("0. Afsluiten")
	fmt.Print("\nMaak een keuze (0-4): ")

	reader := bufio.NewReader(os.Stdin)
	choice, _ := reader.ReadString('\n')
	choice = strings.TrimSpace(choice)

	switch choice {
	case "1":
		runHealthCheck(inventory, settings, sshConn)
	case "2":
		runTemplate(templates.IDOSUpdate, inventory, settings, sshConn)
	case "3":
		runTemplate(templates.IDEEPROMUpdate, inventory, settings, sshConn)
	case "4":
		runTemplate(templates.IDK3sUpdate, inventory, settings, sshConn)
	case "5":
		srv := &web.Server{
			Settings:     settings,
			Inventory:    inventory,
			SSH:          sshConn,
			Cache:        statuscache.New(),
			PollInterval: statuscache.DefaultPollInterval,
		}
		log.Fatal(srv.Start("127.0.0.1:8080"))

	case "0":
		fmt.Println("Tot ziens!")
	default:
		fmt.Println("Ongeldige keuze.")
	}
}

// runHealthCheck checks every node in inventory concurrently via sshConn, prints
// each node as soon as it finishes for live progress, and then prints the final
// ordered status table with per-node and total durations.
func runHealthCheck(inventory *models.Inventory, settings *models.Settings, sshConn sshclient.Connector) {
	total := len(inventory.Nodes)
	fmt.Printf("\nCluster controleren (%d nodes, max %d tegelijk)...\n\n", total, checker.DefaultMaxParallel)

	started := time.Now()
	done := 0
	statuses := checker.CheckAllNodesStream(
		context.Background(),
		inventory.Nodes,
		settings.SSH.Port,
		sshConn,
		checker.DefaultMaxParallel,
		func(_ int, st models.NodeStatus) {
			done++
			state := "ONLINE"
			if !st.Online {
				state = "OFFLINE (" + st.ErrorMsg + ")"
			}
			fmt.Printf("  [%d/%d] %s (%s) %s - %s\n",
				done, total, st.Name, st.Host, state, formatDurationMs(st.DurationMs))
		},
	)

	fmt.Printf("\nOverzicht (totaal: %s):\n", formatDurationMs(time.Since(started).Milliseconds()))
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "NODE\tHOST\tSTATUS\tOS VERSIE\tUPDATES\tEEPROM\tK3S\tDISK\tCGROUP\tREBOOT\tDUUR\tLAATST")
	fmt.Fprintln(w, "----\t----\t------\t---------\t-------\t------\t---\t----\t------\t------\t----\t------")

	for _, st := range statuses {
		durTxt := formatDurationMs(st.DurationMs)
		checkedTxt := "-"
		if !st.CheckedAt.IsZero() {
			checkedTxt = st.CheckedAt.Local().Format("15:04:05")
		}
		if !st.Online {
			fmt.Fprintf(w, "%s\t%s\tOFFLINE\t%s\t\t\t\t\t\t\t%s\t%s\n", st.Name, st.Host, st.ErrorMsg, durTxt, checkedTxt)
			continue
		}
		rebootTxt := "Nee"
		if st.RebootPending {
			rebootTxt = "JA!"
		}
		cgroupTxt := "OK"
		if !st.CgroupOK {
			cgroupTxt = "ONTBREEKT!"
		}
		fmt.Fprintf(w, "%s\t%s\tOnline\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			st.Name, st.Host, st.OSVersion, st.OSUpdates, st.EEPROMStatus, st.K3sVersion, st.DiskUsage, cgroupTxt, rebootTxt, durTxt, checkedTxt)
	}

	w.Flush()
}

// formatDurationMs formats a duration in milliseconds as a concise seconds string (e.g. "1.2s").
func formatDurationMs(ms int64) string {
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

// runTemplate looks up the allowlisted template by id, initializes a timestamped
// log file in logs/, and executes the template in role-based phases using sshConn.
func runTemplate(id string, inventory *models.Inventory, settings *models.Settings, sshConn sshclient.Connector) {
	tpl, ok := templates.Get(id)
	if !ok {
		log.Fatalf("Onbekend template ID: %s", id)
	}

	appLog, logFile, err := logger.Init("logs", strings.ReplaceAll(strings.ToLower(tpl.Name), " ", "_"))
	if err != nil {
		log.Fatalf("Fout bij aanmaken logbestand: %v", err)
	}
	defer logFile.Close()

	runner.ExecuteTemplatePhased(context.Background(), &tpl, inventory.Nodes, settings.SSH.Port, sshConn, appLog)
}
