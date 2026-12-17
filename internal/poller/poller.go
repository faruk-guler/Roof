// Package poller is the built-in replacement for cron_scan.php +
// cron_topology.php: periodic subnet scans and LLDP cable refresh,
// publishing live events to connected browsers over SSE.
package poller

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"fantom/internal/api"
	"fantom/internal/auth"
	"fantom/internal/db"
	"fantom/internal/events"
	"fantom/internal/netutil"
	"fantom/internal/snmpx"
)

// Run checks every 30s whether a scan is due (settings.scan_interval minutes).
// It also prunes the events_log once an hour so the trail stays bounded even
// when automatic scanning is disabled.
func Run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	nextPrune := time.Now().Add(time.Hour)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if time.Now().After(nextPrune) {
				db.PruneEventsLog()
				db.PruneSubnetStats()
				auth.Prune()
				nextPrune = time.Now().Add(time.Hour)
			}
			runOnce()
		}
	}
}

func runOnce() {
	settings, _ := db.QueryRow("SELECT scan_interval, last_scan_time, ports_to_scan, snmp_community FROM settings LIMIT 1")
	if settings == nil {
		return
	}
	interval := db.Int(settings, "scan_interval")
	if interval <= 0 {
		return // auto scan disabled
	}
	if last := db.Str(settings, "last_scan_time"); last != "" {
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", last, time.Local); err == nil {
			if time.Since(t) < time.Duration(interval)*time.Minute {
				return // throttled, same as cron_scan.php
			}
		}
	}
	db.Exec("UPDATE settings SET last_scan_time = ?", netutil.Now())

	ports := []int{}
	for _, p := range strings.Split(db.Str(settings, "ports_to_scan"), ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n > 0 {
			ports = append(ports, n)
		}
	}
	community := db.Str(settings, "snmp_community")
	if community == "" {
		community = "public"
	}

	subnets, _ := db.Query("SELECT * FROM subnets ORDER BY subnet ASC")
	total, done := len(subnets), 0
	started := time.Now()
	api.LogEvent("task", "auto_scan", "info", "", 0, 0,
		fmt.Sprintf("Automatic scan started for %d subnet(s)", total))
	for _, subnet := range subnets {
		done++
		subnetID := db.Int(subnet, "id")
		name := db.Str(subnet, "name")
		mask := db.Int(subnet, "mask")
		if mask < 23 || !netutil.IsPrivate(db.Str(subnet, "subnet")) {
			// Not scanned, but manual edits should still show up on the Monitor tab.
			api.RecordSubnetStats(subnetID)
			continue
		}
		events.Publish("scan_progress", map[string]any{
			"subnet_id": subnetID, "name": name, "done": done, "total": total, "phase": "scanning",
		})
		scanSubnet(subnetID, db.Str(subnet, "subnet"), mask, ports, community)
		api.RecordSubnetStats(subnetID)
	}

	refreshLldp(community)

	db.Exec("UPDATE settings SET last_scan_time = ?", netutil.Now())
	events.Publish("scan_progress", map[string]any{"done": total, "total": total, "phase": "complete"})
	api.LogEvent("task", "auto_scan", "info", "", 0, 0,
		fmt.Sprintf("Automatic scan finished in %s", time.Since(started).Round(time.Second)))
}

func scanSubnet(subnetID int, network string, mask int, ports []int, community string) {
	ips := netutil.IPRange(network, mask)
	if len(ips) == 0 {
		return
	}
	pingResults := netutil.PingMultiple(ips)
	portResults := netutil.ScanPortsMultiple(ips, ports, 350)

	existingRows, _ := db.Query("SELECT id, ip, status, hostname, last_seen FROM ip_addresses WHERE subnet_id = ?", subnetID)
	existing := map[string]map[string]any{}
	for _, row := range existingRows {
		existing[db.Str(row, "ip")] = row
	}

	now := netutil.Now()
	type change struct {
		ip, status, hostname string
	}
	changes := []change{}

	// Hostname probes are UDP/SNMP round-trips of up to ~0.5s each and the
	// database runs on a single connection, so resolving them inside db.Tx would
	// block every other request for the whole scan.
	needHost := []string{}
	for _, ip := range ips {
		if !pingResults[ip] && len(portResults[ip]) == 0 {
			continue // offline hosts are never probed
		}
		row := existing[ip]
		if row == nil {
			needHost = append(needHost, ip)
		} else if db.Str(row, "status") != "reserved" && db.Str(row, "hostname") == "" {
			needHost = append(needHost, ip)
		}
	}
	hostnames := netutil.HostnamesMultiple(needHost, community)

	err := db.Tx(func(tx *sql.Tx) error {
		for _, ip := range ips {
			online := pingResults[ip] || len(portResults[ip]) > 0
			var openPorts any
			if len(portResults[ip]) > 0 {
				parts := make([]string, len(portResults[ip]))
				for i, p := range portResults[ip] {
					parts[i] = strconv.Itoa(p)
				}
				openPorts = strings.Join(parts, ",")
			}
			newStatus := "offline"
			if online {
				newStatus = "active"
			}
			row := existing[ip]
			if row != nil {
				if db.Str(row, "status") == "reserved" {
					if online {
						tx.Exec("UPDATE ip_addresses SET status = 'reserved', last_seen = ?, ports = ? WHERE id = ?",
							now, openPorts, db.Int(row, "id"))
					}
					continue
				}
				lastSeen := any(nil)
				if online {
					lastSeen = now
				} else if row["last_seen"] != nil {
					lastSeen = row["last_seen"]
				}
				if _, err := tx.Exec("UPDATE ip_addresses SET status = ?, last_seen = ?, ports = ? WHERE id = ?",
					newStatus, lastSeen, openPorts, db.Int(row, "id")); err != nil {
					return err
				}
				if online && db.Str(row, "hostname") == "" {
					if hostname := hostnames[ip]; hostname != "" {
						tx.Exec("UPDATE ip_addresses SET hostname = ? WHERE id = ?", hostname, db.Int(row, "id"))
					}
				}
				if db.Str(row, "status") != newStatus {
					changes = append(changes, change{ip, newStatus, db.Str(row, "hostname")})
				}
			} else if online {
				hostname := hostnames[ip]
				if _, err := tx.Exec("INSERT INTO ip_addresses (subnet_id, ip, status, hostname, last_seen, ports, description) VALUES (?, ?, 'active', ?, ?, ?, 'Auto Discovered')",
					subnetID, ip, hostname, now, openPorts); err != nil {
					return err
				}
				changes = append(changes, change{ip, "active", hostname})
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("poller: subnet %d scan error: %v", subnetID, err)
		return
	}
	for _, ch := range changes {
		api.EmitIPStatus(ch.ip, subnetID, ch.status, ch.hostname)
	}
}

// refreshLldp mirrors cron_topology.php: auto-apply fully matched, free
// LLDP port pairs on network devices with a linked IP.
func refreshLldp(globalCommunity string) {
	devices, err := db.Query(`
		SELECT d.id, d.name, d.snmp_community, ia.ip
		FROM devices d
		JOIN ip_addresses ia ON ia.id = d.ip_id
		WHERE d.type IN ('switch', 'router', 'firewall') AND ia.ip IS NOT NULL AND ia.ip != ''`)
	if err != nil {
		return
	}
	for _, d := range devices {
		deviceID := db.Int(d, "id")
		ip := db.Str(d, "ip")
		community := db.Str(d, "snmp_community")
		if community == "" {
			community = globalCommunity
		}
		neighbors, err := snmpx.LldpNeighbors(ip, community, 161)
		if err != nil {
			continue
		}
		suggestions := api.MatchLldp(deviceID, neighbors)
		pairs := [][2]int{}
		for _, s := range suggestions {
			if ready, _ := s["ready"].(bool); !ready {
				continue
			}
			a, _ := s["local_port_id"].(int)
			b, _ := s["remote_port_id"].(int)
			pairs = append(pairs, [2]int{a, b})
		}
		if len(pairs) == 0 {
			continue
		}
		applied, _ := api.ApplyLinkPairs(pairs)
		if applied > 0 {
			log.Printf("poller: LLDP applied %d cable(s) on %s", applied, db.Str(d, "name"))
			api.EmitTopologyChanged()
		}
	}
}
