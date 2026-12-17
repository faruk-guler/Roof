package api

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"fantom/internal/db"
	"fantom/internal/netutil"
	"fantom/internal/snmpx"
)

func init() {
	register("ping_ip", pingIP)
	register("scan_ip_ports", scanIPPorts)
	register("scan_subnet", scanSubnet)
	register("snmp_discover", snmpDiscover)
	register("get_next_free_ip", getNextFreeIP)
	register("get_my_ip_info", getMyIPInfo)
	register("search", searchAction)
}

func settingsPorts() []int {
	row, _ := db.QueryRow("SELECT ports_to_scan FROM settings LIMIT 1")
	str := db.Str(row, "ports_to_scan")
	if str == "" {
		str = "22,80,443,3389"
	}
	ports := []int{}
	for _, p := range strings.Split(str, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n > 0 {
			ports = append(ports, n)
		}
	}
	return ports
}

func pingIP(c *Ctx) {
	ip := strings.TrimSpace(c.Q("ip"))
	subnetID := c.QInt("subnet_id")
	if _, ok := netutil.IPToU32(ip); !ok {
		c.Error("Invalid IP Address")
		return
	}
	online := netutil.PingHost(ip)

	if subnetID != 0 {
		now := netutil.Now()
		existing, _ := db.QueryRow("SELECT id, status FROM ip_addresses WHERE ip = ? AND subnet_id = ?", ip, subnetID)
		if online {
			if existing != nil {
				if db.Str(existing, "status") != "reserved" {
					db.Exec("UPDATE ip_addresses SET status = 'active', last_seen = ? WHERE id = ?", now, db.Int(existing, "id"))
					EmitIPStatus(ip, subnetID, "active", "")
				}
			} else {
				db.Exec("INSERT INTO ip_addresses (subnet_id, ip, status, last_seen) VALUES (?, ?, 'active', ?)", subnetID, ip, now)
				EmitIPStatus(ip, subnetID, "active", "")
			}
		} else if existing != nil && db.Str(existing, "status") != "reserved" {
			db.Exec("UPDATE ip_addresses SET status = 'offline' WHERE id = ?", db.Int(existing, "id"))
			EmitIPStatus(ip, subnetID, "offline", "")
		}
	}
	c.Success("", map[string]any{"online": online})
}

func scanIPPorts(c *Ctx) {
	ip := strings.TrimSpace(c.Q("ip"))
	subnetID := c.QInt("subnet_id")
	if _, ok := netutil.IPToU32(ip); !ok {
		c.Error("Invalid IP Address")
		return
	}
	ports := settingsPorts()
	results := netutil.ScanPortsMultiple([]string{ip}, ports, 350)
	open := results[ip]
	var openPorts any
	openStrs := []string{}
	if len(open) > 0 {
		parts := make([]string, len(open))
		for i, p := range open {
			parts[i] = strconv.Itoa(p)
			openStrs = append(openStrs, parts[i])
		}
		openPorts = strings.Join(parts, ",")
	}
	now := netutil.Now()

	if subnetID != 0 {
		existing, _ := db.QueryRow("SELECT id FROM ip_addresses WHERE ip = ? AND subnet_id = ?", ip, subnetID)
		if existing != nil {
			db.Exec("UPDATE ip_addresses SET ports = ?, last_seen = ? WHERE id = ?", openPorts, now, db.Int(existing, "id"))
		} else if len(open) > 0 {
			db.Exec("INSERT INTO ip_addresses (subnet_id, ip, status, ports, last_seen) VALUES (?, ?, 'active', ?, ?)",
				subnetID, ip, openPorts, now)
		}
	} else {
		if found, _ := db.QueryRow("SELECT id FROM ip_addresses WHERE ip = ? LIMIT 1", ip); found != nil {
			db.Exec("UPDATE ip_addresses SET ports = ?, last_seen = ? WHERE id = ?", openPorts, now, db.Int(found, "id"))
		}
	}
	c.Success("Port scan complete", map[string]any{"ip": ip, "open_ports": openStrs})
}

// settingsCommunity reads the global SNMP community. The scan used to hardcode
// "public", which silently disabled SNMP hostname discovery on every
// installation configured with a different community string.
func settingsCommunity() string {
	row, _ := db.QueryRow("SELECT snmp_community FROM settings LIMIT 1")
	if community := db.Str(row, "snmp_community"); community != "" {
		return community
	}
	return "public"
}

var junkHostname = regexp.MustCompile(`(?i)(Apache|Debian|Default Page|Nginx|Welcome|Test)`)

type ipChange struct {
	ip       string
	subnetID int
	status   string
	hostname string
}

func scanSubnet(c *Ctx) {
	subnetID := c.QInt("subnet_id")
	if subnetID == 0 {
		c.Error("Invalid Subnet ID")
		return
	}
	subnet, _ := db.QueryRow("SELECT * FROM subnets WHERE id = ?", subnetID)
	if subnet == nil {
		c.Error("Subnet not found")
		return
	}
	if !netutil.IsPrivate(db.Str(subnet, "subnet")) {
		c.Error("Public subnets cannot be scanned. They are strictly for manual IP management.")
		return
	}
	// Same size limit the automatic poller applies: this sweep runs inside the
	// HTTP request, so a larger network would keep the request (and the single
	// SQLite connection) busy for minutes. The SNMP ARP discovery below is not
	// affected — its work is bounded by the router's ARP table.
	if mask := db.Int(subnet, "mask"); mask < 23 {
		c.Error(fmt.Sprintf("Subnet /%d is too large to scan (limit /23). Split it into smaller subnets.", mask))
		return
	}
	ipRange := netutil.IPRange(db.Str(subnet, "subnet"), db.Int(subnet, "mask"))
	if len(ipRange) == 0 {
		c.Error("Could not generate IP range")
		return
	}

	pingResults := netutil.PingMultiple(ipRange)
	ports := settingsPorts()
	portResults := netutil.ScanPortsMultiple(ipRange, ports, 350)

	existingRows, _ := db.Query("SELECT * FROM ip_addresses WHERE subnet_id = ?", subnetID)
	existing := map[string]map[string]any{}
	for _, row := range existingRows {
		existing[db.Str(row, "ip")] = row
	}

	now := netutil.Now()
	updated, discovered := 0, 0
	changes := []ipChange{}

	// Hostnames are resolved BEFORE the transaction opens. Each probe is a UDP
	// or SNMP round-trip of up to ~0.5s and the database runs on one connection,
	// so doing this inside db.Tx froze the whole UI for the duration of a scan.
	needHost := []string{}
	for _, ip := range ipRange {
		if !pingResults[ip] && len(portResults[ip]) == 0 {
			continue // offline hosts are never probed
		}
		row := existing[ip]
		if row == nil {
			needHost = append(needHost, ip)
			continue
		}
		if db.Str(row, "status") == "reserved" {
			continue // reserved rows keep their documented hostname
		}
		host := db.Str(row, "hostname")
		if junkHostname.MatchString(host) {
			host = ""
		}
		if host == "" {
			needHost = append(needHost, ip)
		}
	}
	hostnames := netutil.HostnamesMultiple(needHost, settingsCommunity())

	err := db.Tx(func(tx *sql.Tx) error {
		for _, ip := range ipRange {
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
						tx.Exec("UPDATE ip_addresses SET last_seen = ?, ports = ? WHERE id = ?", now, openPorts, db.Int(row, "id"))
					}
					continue
				}
				if db.Str(row, "status") != newStatus || online {
					lastSeen := any(nil)
					if online {
						lastSeen = now
					} else if row["last_seen"] != nil {
						lastSeen = row["last_seen"]
					}
					existingHost := db.Str(row, "hostname")
					if junkHostname.MatchString(existingHost) {
						existingHost = ""
					}
					hostname := existingHost
					if online && existingHost == "" {
						hostname = hostnames[ip]
					}
					if _, err := tx.Exec("UPDATE ip_addresses SET status = ?, last_seen = ?, ports = ?, hostname = ? WHERE id = ?",
						newStatus, lastSeen, openPorts, hostname, db.Int(row, "id")); err != nil {
						return err
					}
					updated++
					if db.Str(row, "status") != newStatus {
						changes = append(changes, ipChange{ip, subnetID, newStatus, hostname})
					}
				}
			} else if online {
				hostname := hostnames[ip]
				if _, err := tx.Exec("INSERT INTO ip_addresses (subnet_id, ip, status, hostname, last_seen, ports) VALUES (?, ?, 'active', ?, ?, ?)",
					subnetID, ip, hostname, now, openPorts); err != nil {
					return err
				}
				discovered++
				changes = append(changes, ipChange{ip, subnetID, "active", hostname})
			}
		}
		return nil
	})
	if err != nil {
		c.Error("Database error during scan: " + err.Error())
		return
	}
	for _, ch := range changes {
		EmitIPStatus(ch.ip, ch.subnetID, ch.status, ch.hostname)
	}
	RecordSubnetStats(subnetID) // Monitor tab snapshot
	c.Success(fmt.Sprintf("Scan complete. Updated: %d, Discovered: %d", updated, discovered),
		map[string]any{"updated": updated, "discovered": discovered})
}

var communityClean = regexp.MustCompile(`[^a-zA-Z0-9_\-@!#$%^&*()]`)

func snmpDiscover(c *Ctx) {
	subnetID := c.QInt("subnet_id")
	routerIP := strings.TrimSpace(c.Q("router_ip"))
	community := communityClean.ReplaceAllString(strings.TrimSpace(c.Q("community")), "")
	if community == "" {
		community = "public"
	}
	if subnetID == 0 {
		c.Error("Invalid Subnet ID")
		return
	}
	if _, ok := netutil.IPToU32(routerIP); !ok {
		c.Error("Invalid Router IP Address")
		return
	}
	subnet, _ := db.QueryRow("SELECT * FROM subnets WHERE id = ?", subnetID)
	if subnet == nil {
		c.Error("Subnet not found")
		return
	}
	if !netutil.IsPrivate(db.Str(subnet, "subnet")) {
		c.Error("Public subnets cannot be scanned. They are strictly for manual IP management.")
		return
	}

	arpTable, err := snmpx.ArpTable(routerIP, community, 161)
	if err != nil {
		c.Error("Could not query router via SNMP. Verify Router IP, SNMP Community, or route.")
		return
	}

	existingRows, _ := db.Query("SELECT ip, id, status, hostname FROM ip_addresses WHERE subnet_id = ?", subnetID)
	existing := map[string]map[string]any{}
	for _, row := range existingRows {
		existing[db.Str(row, "ip")] = row
	}

	now := netutil.Now()
	updated, discovered := 0, 0
	changes := []ipChange{}
	err = db.Tx(func(tx *sql.Tx) error {
		for ip, mac := range arpTable {
			if !netutil.CIDROverlap(ip, 32, db.Str(subnet, "subnet"), db.Int(subnet, "mask")) {
				continue
			}
			deviceHost := netutil.DeviceHostname(ip, community)
			if ex := existing[ip]; ex != nil {
				finalHost := deviceHost
				if finalHost == "" {
					finalHost = db.Str(ex, "hostname")
				}
				if db.Str(ex, "status") == "reserved" {
					tx.Exec("UPDATE ip_addresses SET mac = ?, hostname = ?, last_seen = ? WHERE id = ?",
						mac, finalHost, now, db.Int(ex, "id"))
				} else {
					tx.Exec("UPDATE ip_addresses SET mac = ?, hostname = ?, status = 'active', last_seen = ? WHERE id = ?",
						mac, finalHost, now, db.Int(ex, "id"))
					changes = append(changes, ipChange{ip, subnetID, "active", finalHost})
				}
				updated++
			} else {
				tx.Exec("INSERT INTO ip_addresses (subnet_id, ip, hostname, status, mac, last_seen, description) VALUES (?, ?, ?, 'active', ?, ?, 'SNMP Discovered')",
					subnetID, ip, deviceHost, mac, now)
				discovered++
				changes = append(changes, ipChange{ip, subnetID, "active", deviceHost})
			}
		}
		return nil
	})
	if err != nil {
		c.Error("Database error during SNMP discovery: " + err.Error())
		return
	}
	for _, ch := range changes {
		EmitIPStatus(ch.ip, ch.subnetID, ch.status, ch.hostname)
	}
	c.Success(fmt.Sprintf("SNMP Discovery Complete. Updated: %d, Discovered: %d", updated, discovered),
		map[string]any{"updated": updated, "discovered": discovered})
}

func getNextFreeIP(c *Ctx) {
	subnetID := c.QInt("subnet_id")
	if subnetID == 0 {
		c.Error("Invalid Subnet ID")
		return
	}
	subnet, _ := db.QueryRow("SELECT subnet, mask FROM subnets WHERE id = ?", subnetID)
	if subnet == nil {
		c.Error("Subnet not found")
		return
	}
	used := map[string]bool{}
	rows, _ := db.Query("SELECT ip FROM ip_addresses WHERE subnet_id = ?", subnetID)
	for _, row := range rows {
		used[db.Str(row, "ip")] = true
	}
	for _, ip := range netutil.IPRange(db.Str(subnet, "subnet"), db.Int(subnet, "mask")) {
		if !used[ip] {
			c.Success("", map[string]any{"ip": ip})
			return
		}
	}
	c.Error("No free IP addresses available in this subnet")
}

func getMyIPInfo(c *Ctx) {
	ip := c.R.RemoteAddr
	if host, _, err := net.SplitHostPort(ip); err == nil {
		ip = host
	}
	ip = strings.TrimPrefix(ip, "::ffff:")
	hostname := ip
	ctx, cancel := context.WithTimeout(c.R.Context(), time.Second)
	defer cancel()
	if names, err := net.DefaultResolver.LookupAddr(ctx, ip); err == nil && len(names) > 0 {
		hostname = strings.TrimSuffix(names[0], ".")
	}
	c.Success("", map[string]any{"ip": ip, "hostname": hostname})
}

func searchAction(c *Ctx) {
	q := strings.TrimSpace(c.Q("q"))
	if q == "" {
		c.Success("", map[string]any{"subnets": []any{}, "ips": []any{}})
		return
	}
	escaped := strings.NewReplacer("%", `\%`, "_", `\_`).Replace(q)
	like := "%" + escaped + "%"

	subnets, err := db.Query(`
		SELECT DISTINCT subnets.*
		FROM subnets
		LEFT JOIN subnet_tags ON subnets.id = subnet_tags.subnet_id
		LEFT JOIN tags ON subnet_tags.tag_id = tags.id OR subnets.tag_id = tags.id
		WHERE subnets.name LIKE ? ESCAPE '\' OR subnets.description LIKE ? ESCAPE '\' OR subnets.subnet LIKE ? ESCAPE '\' OR subnets.vrf LIKE ? ESCAPE '\' OR tags.name LIKE ? ESCAPE '\'`,
		like, like, like, like, like)
	if err != nil {
		c.Error("Search failed")
		return
	}
	for _, s := range subnets {
		var count int
		db.DB.QueryRow("SELECT COUNT(*) FROM ip_addresses WHERE subnet_id = ?", db.Int(s, "id")).Scan(&count)
		s["total_ips"] = strconv.Itoa(count)
		s["is_private"] = netutil.IsPrivate(db.Str(s, "subnet"))
		s["all_tags"] = subnetAllTags(db.Int(s, "id"))
	}

	ips, err := db.Query(`
		SELECT ip_addresses.*, subnets.name as subnet_name, subnets.subnet as subnet_ip, subnets.mask as subnet_mask
		FROM ip_addresses
		JOIN subnets ON ip_addresses.subnet_id = subnets.id
		WHERE ip_addresses.ip LIKE ? ESCAPE '\' OR ip_addresses.hostname LIKE ? ESCAPE '\' OR ip_addresses.description LIKE ? ESCAPE '\' OR ip_addresses.mac LIKE ? ESCAPE '\'`,
		like, like, like, like)
	if err != nil {
		c.Error("Search failed")
		return
	}
	c.Success("", map[string]any{"subnets": subnets, "ips": ips})
}
