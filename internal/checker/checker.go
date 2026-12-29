package checker

import (
	"fmt"
	"os"
	"strings"
	"time"

	"ProjectStardust/internal/models"

	"golang.org/x/crypto/ssh"
)

func CreateSSHConfig(s *models.Settings) (*ssh.ClientConfig, error) {
	key, err := os.ReadFile(s.SSH.KeyPath)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &ssh.ClientConfig{
		User:            s.SSH.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         time.Duration(s.SSH.TimeoutSeconds) * time.Second,
	}, nil
}

func CheckNode(node models.Node, port int, cfg *ssh.ClientConfig) models.NodeStatus {
	status := models.NodeStatus{
		Name: node.Name,
		Host: node.Host,
	}

	addr := fmt.Sprintf("%s:%d", node.Host, port)

	client, err := ssh.Dial("tcp", addr, cfg)

	if err != nil {
		status.Online = false
		status.ErrorMsg = err.Error() // <-- Toont nu de exacte reden
		return status
	}
	defer client.Close()
	status.Online = true

	// 1. OS versie (bijv. Debian 12)
	status.OSVersion = run(client, `grep PRETTY_NAME /etc/os-release | cut -d '"' -f 2`)

	// 2. Aantal beschikbare OS updates (leest huidige apt cache)
	status.OSUpdates = run(client, `apt list --upgradable 2>/dev/null | grep -v "Listing..." | wc -l`) + " updates"

	// 3. EEPROM versie & check of er een update is
	eepromRaw := run(client, `sudo rpi-eeprom-update | grep -E "BOOTLOADER:|CURRENT:" | tr '\n' ' '`)
	if strings.Contains(eepromRaw, "update available") {
		status.EEPROMStatus = "UPDATE BESCHIKBAAR"
	} else if eepromRaw != "" {
		status.EEPROMStatus = "Up-to-date"
	} else {
		status.EEPROMStatus = "N.v.t."
	}

	// 4. k3s versie
	status.K3sVersion = run(client, `k3s --version | head -n 1 | awk '{print $3}'`)

	// 5. Reboot check
	reboot := run(client, `test -f /var/run/reboot-required && echo "JA" || echo "NEE"`)
	status.RebootPending = (reboot == "JA")

	// 6. Schijfruimte percentage van /
	status.DiskUsage = run(client, `df -h / | awk 'NR==2 {print $5}'`)

	// 7. Cgroup memory check (voor k3s)
	cgroupOut := run(client, `cat /boot/firmware/cmdline.txt /boot/cmdline.txt 2>/dev/null`)
	status.CgroupOK = strings.Contains(cgroupOut, "cgroup_enable=memory") && strings.Contains(cgroupOut, "cgroup_memory=1")

	// 8. Temperatuur
	status.Temp = run(client, `vcgencmd measure_temp | cut -d '=' -f 2`)

	// 9. Uptime
	status.Uptime = run(client, `uptime -p`)

	return status
}

func run(client *ssh.Client, cmd string) string {
	session, err := client.NewSession()
	if err != nil {
		return "?"
	}
	defer session.Close()

	out, err := session.CombinedOutput(cmd)
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(out))
}
