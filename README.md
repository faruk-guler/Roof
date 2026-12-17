![ROOF](logo.svg)

# ROOF

ROOF is a simple and powerful IP address management (IPAM) and rack topology monitor.
It ships as a single Go binary with an embedded web UI and a SQLite database.
Current version: v1.2.0 (Stable).

## Features

- Subnet and IP address management with bulk operations.
- Automatic network discovery via ping, port scans and SNMP ARP walks.
- Hostname discovery over mDNS, NetBIOS and SNMP.
- Rack and cabling topology with LLDP neighbor refresh.
- Locations and tags for inventory grouping.
- Audit log, task/alarm tray and notification bell.
- Admin and read-only roles with session management.
- Live UI updates over server-sent events.
- VMware vSphere Client style interface with light and dark themes.

## Requirements

- Go 1.26 or newer to build.
- No runtime dependencies; the binary embeds the UI and serves itself over HTTP.

## Build and Run

```
go build -o ROOF.exe .
ROOF.exe -addr :8080 -db db.sqlite
```

Then open http://127.0.0.1:8080 in a browser.

## Flags

- `-addr` listen address, default `:8080`.
- `-db` SQLite database file, default `db.sqlite`.

## First Login

- `root` / `admin` for full access; the factory password must be changed on first login.
- `readonly` / `readonly` for read-only access.
- Accounts are managed under Menu > Users & Roles.

## API

- `/api.php?action=...` serves the JSON endpoints used by the web UI.
- `/api/events` streams live events as server-sent events.

## Project Layout

- `main.go` and `web.go` wire the HTTP server and the embedded frontend.
- `internal/api` holds the JSON action handlers.
- `internal/auth`, `internal/db`, `internal/events` cover sessions, storage and the event hub.
- `internal/poller`, `internal/netutil`, `internal/snmpx` run background scans and discovery.
- `index.html`, `css/` and `js/` are the vanilla JavaScript single-page UI.

## Notes

- The background poller scans subnets at the interval configured in Settings.
- The same `db.sqlite` file can be opened by older installs; schema migrations run at startup.
- Build and verification history is recorded in `tasks/todo-go.md`.
