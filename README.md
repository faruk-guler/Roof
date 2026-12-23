<img src="favicon.svg" width="72" alt="ROOF">

# ROOF

ROOF is a simple and powerful IP address management (IPAM) and rack topology monitor.
It ships as a single Go binary with an embedded web UI and a SQLite database.
Current version: v1.2.0 (Stable).

## Features

- Subnet and IP address management with bulk operations.
- Automatic network discovery via ping, port scans and SNMP ARP walks, for internal and public subnets.
- Watched addresses: checked every minute, with a warning when one stops answering.
- Monitoring: checks internal and public sites, servers, ports, ping, DNS answers and TLS certificates every minute and domain registrations once a day, in one list for addresses and servers (watched subnet addresses included) and one for websites and domains; warns 30, 14, 7 and 1 day before a certificate or domain expires, and when it has.
- Hostname discovery over reverse DNS, mDNS, NetBIOS and SNMP; the domain in the TLS certificate is shown where there is no name.
- DNS lookup in the search box, like nslookup: a name shows its addresses, an address its name, and where each one is in ROOF. The DNS server of the machine ROOF runs on answers; nothing else is asked.
- Monitored sites and names show the IP address behind them, linked to its inventory record; the record lists what is monitored on that address.
- SNMP v1, v2c and v3 (MD5, SHA-1, SHA-2; DES, AES-128, AES-192, AES-256).
- Rack and cabling topology with LLDP neighbor refresh.
- Switch ports: state, speed, traffic, load and errors of every port over SNMP each minute, with an alarm when a cabled port goes down or a line is over 90% full for five minutes.
- Network map: all devices and their cables in one live drawing, arranged automatically or by hand, for the whole network or one location.
- Locations for grouping, and tags on subnets, IP addresses, devices and monitors; one click on a tag lists everything that carries it.
- Audit log and notification bell.
- Admin and read-only roles with session management.
- Live UI updates over server-sent events.
- VMware vSphere Client style interface with light and dark themes.

## Requirements

- Go 1.26 or newer to build. `go.mod` asks for the 1.26.12 toolchain, which contains security fixes; an older Go downloads it automatically.
- No runtime dependencies; the binary embeds the UI and serves itself over HTTP.

## Build and Run

```
go build -o ROOF.exe .
ROOF.exe -addr :7663 -db db.sqlite
```

Then open http://127.0.0.1:7663 in a browser.

## Flags

- `-addr` listen address, default `:7663` (ROOF on a phone keypad).
- `-db` SQLite database file, default `db.sqlite`.
- `-tls-cert` and `-tls-key` certificate and private key files (PEM). When both are given, ROOF serves HTTPS instead of HTTP.
- `-reset-root` sets the root password back to `root` and exits. Use it when the password is forgotten: `ROOF.exe -db db.sqlite -reset-root`. The program can stay running meanwhile.

## HTTPS

```
ROOF.exe -addr :443 -db db.sqlite -tls-cert fullchain.pem -tls-key privkey.pem
```

- The certificate file should contain the server certificate first, then the intermediate certificates.
- A key protected by a passphrase and `.pfx` files are not supported; convert them to PEM first.
- Restart ROOF after renewing the certificate.

## First Login

- `root` / `root` for full access. Changing the password is optional but recommended on shared networks (Users & Roles > edit the account; a Read-Only account uses session menu > Change Password).
- Read-only accounts are added on the Users & Roles page, where all accounts are managed.

## Backup and Restore

- Back Up Database on the About page downloads all data as one `.sqlite` file. It contains password hashes, SNMP communities and the SNMP v3 passwords; keep it private.
- Restore from Backup replaces all data, including accounts and settings, and signs everyone out. The file is checked first; if anything is wrong, nothing changes.
- Before each restore the current data is saved next to the database as `<name>.before-restore-<time>.sqlite`. Delete these copies when you no longer need them.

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

- Domain expiry dates come from the public registries (RDAP, or WHOIS on TCP port 43). Only the registered name, such as `example.com`, is sent; IP addresses and internal names never are. Some registries (for example `.de` and `.eu`) do not publish the date: type it in instead.
- A DNS monitor asks the server you name directly, not through the cache or hosts file of the machine, and warns when the answer is missing or differs from the expected IP.
- Monitors are checked from the machine ROOF runs on. When all public sites fail at once, ROOF opens a connection to 1.1.1.1 and 8.8.8.8 to tell a lost internet connection from sites that are really down.
- The background poller scans subnets at the interval configured in Settings (15 minutes on a new install).
- Port alarms are on for ports that have a cable in ROOF under the name the switch uses (for example `Gi1/0/1`), and can be switched per port. Traffic of ports of 500 Mbps and more needs SNMP v2c or v3.
- One SNMP v3 user is set in Settings and used for all devices; a device with a community of its own is read with v2c. ROOF needs the v3 passwords in readable form, so they are stored that way in the database, as communities are. They are never sent to the browser.
- Automatic LLDP cabling is optional (Settings) and off on a new install.
- The same range can exist once per VRF. The poller can reach only one of them, so it skips a subnet with a VRF name when its range also exists in another VRF; scan it manually.
- Every subnet up to /22 is scanned, public ones included, so add only networks you may scan. Hosts are named from the DNS server of the machine ROOF runs on; internal ones that DNS does not know are asked themselves. No SNMP name lookup is sent to public hosts. While the internet connection is down, public addresses keep their last state.
- A scan calls an address offline only when it missed two scans in a row and has not answered for 10 minutes; one lost ping or a firewall that limits probes does not raise an alarm. Watched addresses are checked every minute on their own.
- A scan fills empty MAC fields from the ARP table of the machine ROOF runs on. Only hosts on its own network are there; for addresses behind a router use the SNMP button. A MAC typed in the form is never replaced.
- Addresses that belong to a child subnet are recorded there, not in the parent.
- The same `db.sqlite` file can be opened by older installs; schema migrations run at startup.

## License

Copyright 2026 faruk-guler. Licensed under the Apache License 2.0; see [LICENSE](LICENSE).

Bundled third-party components keep their own licenses:

- Font Awesome Free 6.4.0: icons CC BY 4.0, fonts SIL OFL 1.1, code MIT.
- Inter font: SIL OFL 1.1.
- gosnmp, golang.org/x/crypto, modernc.org/sqlite: BSD-style licenses.
