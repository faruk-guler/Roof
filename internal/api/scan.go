package api

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"fantom/internal/db"
	"fantom/internal/netutil"
)

var (
	ErrScanRunning   = errors.New("This subnet is already being scanned. Please wait for it to finish.")
	ErrNoInternet    = errors.New("No internet connection. Public addresses keep the state from the last scan.")
	ErrNothingToScan = errors.New("Nothing to scan here: child subnets cover the whole range. Scan those instead.")
)

// joinPorts formats open ports for the ports column (NULL when none).
func joinPorts(ports []int) any {
	if len(ports) == 0 {
		return nil
	}
	parts := make([]string, len(ports))
	for i, p := range ports {
		parts[i] = strconv.Itoa(p)
	}
	return strings.Join(parts, ",")
}

// certPorts are the ports asked for a certificate. Only HTTPS: other services may
// not expect a TLS greeting, a printer would even print it.
var certPorts = []int{443, 8443}

// certNames returns the domain in the certificate of each address. An address is
// missing when its HTTPS port is open but sent no certificate this time.
func certNames(openPorts map[string][]int) map[string]string {
	target := map[string]string{}
	names := map[string]string{}
	list := []string{}
	for ip, open := range openPorts {
		names[ip] = ""
		for _, port := range certPorts {
			if slices.Contains(open, port) {
				target[ip] = net.JoinHostPort(ip, strconv.Itoa(port))
				list = append(list, target[ip])
				break
			}
		}
	}
	found := netutil.CertDomains(list)
	for ip, addr := range target {
		if name, ok := found[addr]; ok {
			names[ip] = name
		} else {
			delete(names, ip)
		}
	}
	return names
}

// offTheNet tells whether the silence of public addresses only means that this
// machine has lost its internet connection. It asks only when none answers.
func offTheNet(ctx context.Context, ips []string, online func(string) bool) bool {
	public := false
	for _, ip := range ips {
		if !netutil.IsPrivate(ip) {
			if online(ip) {
				return false
			}
			public = true
		}
	}
	return public && !haveInternet(ctx)
}

// silentAfter is how long an address must stay without an answer before a scan
// calls it offline. Public hosts that limit probes skipped two scans one minute
// apart and answered again; watched addresses are checked every minute anyway.
const silentAfter = 10 * time.Minute

// longSilent tells whether this missed scan makes the address offline: it
// missed the scan before as well and has not answered for silentAfter.
func longSilent(row map[string]any, now string) bool {
	if db.Int(row, "misses") < 1 {
		return false
	}
	seen, err := time.ParseInLocation(time.DateTime, db.Str(row, "last_seen"), time.Local)
	if err != nil {
		return true // never answered, or no usable time: the misses decide
	}
	at, err := time.ParseInLocation(time.DateTime, now, time.Local)
	return err != nil || at.Sub(seen) >= silentAfter
}

// neighborMACs is a variable so tests can give a fixed ARP table.
var neighborMACs = netutil.NeighborMACs

// RunScan probes one subnet and stores the result. The scan button and the
// poller share it, so both follow the same rules: reserved addresses keep their
// status, recorded names are never overwritten, new hosts are added.
func RunScan(subnetID int, network string, mask int) (updated, discovered int, err error) {
	ips := ScanRange(subnetID, network, mask)
	if len(ips) == 0 {
		return 0, 0, ErrNothingToScan
	}
	release, ok := TryScanLock(subnetID)
	if !ok {
		return 0, 0, ErrScanRunning
	}
	defer release()

	// Ping and the port scan do not depend on each other: they run together.
	var alive map[string]bool
	var openPorts map[string][]int
	ports := settingsPorts()
	var wg sync.WaitGroup
	wg.Go(func() { alive = netutil.PingMultiple(ips) })
	wg.Go(func() { openPorts = netutil.ScanPortsMultiple(ips, ports, 350) })
	wg.Wait()
	online := func(ip string) bool { return alive[ip] || len(openPorts[ip]) > 0 }
	if offTheNet(context.Background(), ips, online) {
		return 0, 0, ErrNoInternet
	}

	// Names are looked up BEFORE the transaction opens: every probe waits up to
	// ~0.5s and the database has one connection, so waiting inside it froze the
	// whole program. Only answering hosts without a usable name are asked.
	named := map[string]bool{}
	rows, _ := db.Query("SELECT ip, status, hostname FROM ip_addresses WHERE subnet_id = ?", subnetID)
	for _, row := range rows {
		host := db.Str(row, "hostname")
		named[db.Str(row, "ip")] = db.Str(row, "status") == "reserved" || (host != "" && !junkHostname.MatchString(host))
	}
	needHost := []string{}
	for _, ip := range ips {
		if online(ip) && !named[ip] {
			needHost = append(needHost, ip)
		}
	}
	// Names and certificates are looked up at the same time too.
	var hostnames, certs map[string]string
	params := SNMPSettings()
	wg.Go(func() { hostnames = netutil.HostnamesMultiple(needHost, params) })
	wg.Go(func() { certs = certNames(openPorts) })
	wg.Wait()
	// The probes above filled this machine's ARP table for hosts on its own
	// network; their MAC is taken from there. Others are not in it.
	macs := neighborMACs()

	now := netutil.Now()
	changes := []ipChange{}
	err = db.Tx(func(tx *sql.Tx) error {
		existing, err := ScanRows(tx, subnetID, network, mask)
		if err != nil {
			return err
		}
		for _, ip := range ips {
			row, up := existing[ip], online(ip)
			if row == nil {
				if !up {
					continue
				}
				if _, err := tx.Exec("INSERT INTO ip_addresses (subnet_id, ip, status, reachable, hostname, mac, last_seen, ports, cert_name, description) VALUES (?, ?, 'active', 1, ?, ?, ?, ?, ?, 'Auto Discovered')",
					subnetID, ip, hostnames[ip], macs[ip], now, joinPorts(openPorts[ip]), certs[ip]); err != nil {
					return err
				}
				discovered++
				changes = append(changes, ipChange{ip, subnetID, "active", hostnames[ip]})
				continue
			}

			status, changed := judge(row, up)
			host := db.Str(row, "hostname")
			if !up {
				// Nothing to write for an address that was already known to be silent.
				if !changed && db.Str(row, "reachable") == "0" {
					continue
				}
				// A lost ping or a firewall that limits probes made hosts flap
				// between offline and active every few minutes: an address is
				// called silent only after two missed scans and silentAfter
				// without an answer.
				if !longSilent(row, now) {
					if _, err := tx.Exec("UPDATE ip_addresses SET misses = misses + 1 WHERE id = ?", db.Int(row, "id")); err != nil {
						return err
					}
					continue
				}
				if changed {
					changes = append(changes, ipChange{ip, subnetID, upWord(up), host})
				}
				if _, err := tx.Exec("UPDATE ip_addresses SET status = ?, reachable = 0, ports = NULL WHERE id = ?", status, db.Int(row, "id")); err != nil {
					return err
				}
				updated++
				continue
			}
			if changed {
				changes = append(changes, ipChange{ip, subnetID, upWord(up), host})
			}
			if status != "reserved" && hostnames[ip] != "" && (host == "" || junkHostname.MatchString(host)) {
				host = hostnames[ip]
			}
			cert, read := certs[ip]
			if !read {
				cert = db.Str(row, "cert_name")
			}
			// A MAC typed in the form is kept; an empty one is filled.
			mac := db.Str(row, "mac")
			if mac == "" {
				mac = macs[ip]
			}
			if _, err := tx.Exec("UPDATE ip_addresses SET status = ?, reachable = 1, misses = 0, hostname = ?, mac = ?, last_seen = ?, ports = ?, cert_name = ? WHERE id = ?",
				status, host, mac, now, joinPorts(openPorts[ip]), cert, db.Int(row, "id")); err != nil {
				return err
			}
			updated++
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	for _, ch := range changes {
		EmitIPStatus(ch.ip, ch.subnetID, ch.status, ch.hostname)
	}
	return updated, discovered, nil
}
