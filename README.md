# Project Stardust

> *"Stardust"* — in *Star Wars: Rogue One* de geheime codenaam van de Death Star (vernoemd door Galen Erso naar zijn dochter Jyn).
> In deze repo is **Project Stardust** de codenaam voor een lokaal Raspberry Pi K3s-clusterbeheertooltje in Go — zonder bewust ingebouwde thermische uitlaatschacht.

Een lichtgewicht Go-tool (CLI + lokale Web UI) om een K3s-cluster op Raspberry Pi's via SSH te controleren en onderhoudstemplates uit te voeren.

## Huidige mogelijkheden

- **CLI-menu** (`main.go`):
  1. Health check op alle nodes (OS-versie, beschikbare apt-updates, EEPROM-status, K3s-versie, schijfruimte, cgroup-check, reboot-check)
  2. OS Update template uitvoeren
  3. EEPROM Update template uitvoeren
  4. K3s Update template uitvoeren
  5. Lokale Web UI starten op `http://127.0.0.1:8080`
- **Web UI** (`internal/web/`):
  - Overzichtstabel met health checks (inclusief temperatuur en uptime)
  - Uitvoeren van templates met directe logweergave in de browser
- **Logging** (`internal/logger/`): schrijft uitvoeringen tegelijk naar stdout en naar een logbestand in `logs/`

## Projectstructuur

```text
.
├── config/
│   ├── inventory.json   # Lijst met cluster-nodes (naam, host, role, order)
│   └── settings.cfg     # SSH-instellingen (user, port, key path, timeout)
├── internal/
│   ├── checker/         # SSH-config en health checks per node
│   ├── loader/          # Inlezen van settings, inventory en templates
│   ├── logger/          # Logbestand + console-uitvoer
│   ├── models/          # Gedeelde Go structs
│   ├── runner/          # Uitvoeren van template-stappen per node
│   └── web/             # Lokale HTTP-server en embedded HTML UI
├── templates/           # JSON-templates voor onderhoudstaken
└── main.go              # CLI-startpunt
```

## Configuratie

Controleer vóór gebruik:

- `config/settings.cfg` — `ssh_user`, `ssh_port`, `ssh_key_path` (bijv. `~/.ssh/id_ed25519`), `ssh_timeout_seconds`
- `config/inventory.json` — de nodes met `name`, `host`, `role` (`control-plane` / `agent`) en `order`

> **Let op bij een publieke repo:** `config/settings.cfg` en `config/inventory.json` staan nu uitgecommentarieerd in `.gitignore`. Verwijder de `#` als je lokale IP-adressen en gebruikersnamen niet naar Git wilt pushen.

## Starten

Vereisten: Go (zie `go.mod`) en SSH-sleuteltoegang tot de nodes.

```powershell
go run .
```

Kies daarna in het menu een actie (1–5).

## Roadmap (stapsgewijs)

- [ ] Centrale, herbruikbare `sshclient` (met interface voor eenvoudig mocken)
- [ ] Bounded concurrency voor health checks en node-acties
- [ ] Unit tests (`go test ./...` en `go test -race ./...`)
- [ ] *Later:* templates herzien (eventueel in Go i.p.v. losse JSON-bestanden) en `role`-sortering opschonen (`control-plane` / `agent`)
- [ ] *Later:* node-selectie (checkboxes), 2-traps snelle check, achtergrond-polling en detailpagina
- [ ] *Later:* aparte K8s/Trino-console via `P01`
