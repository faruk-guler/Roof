package api

import (
	"context"
	"database/sql"
	"errors"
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
	register("scan_subnet", scanSubnet)
	register("snmp_discover", snmpDiscover)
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

// checkIPInSubnet returns an error message unless ip belongs to the subnet, so a
// probe can never file an address under a network it is not part of.
func checkIPInSubnet(ip string, subnetID int) string {
	subnet, _ := db.QueryRow("SELECT subnet, mask FROM subnets WHERE id = ?", subnetID)
	if subnet == nil {
		return "Subnet not found"
	}
	if !netutil.CIDROverlap(ip, 32, db.Str(subnet, "subnet"), db.Int(subnet, "mask")) {
		return fmt.Sprintf("The IP %s does not belong to subnet %s/%d!", ip, db.Str(subnet, "subnet"), db.Int(subnet, "mask"))
	}
	if !netutil.IsHostAddress(ip, db.Str(subnet, "subnet"), db.Int(subnet, "mask")) {
		return msgNotAssignable(ip)
	}
	return ""
}

func msgNotAssignable(ip string) string {
	return ip + " is the network or broadcast address of this subnet and cannot be assigned."
}

func pingIP(c *Ctx) {
	ip := strings.TrimSpace(c.Q("ip"))
	subnetID := c.QInt("subnet_id")
	if _, ok := netutil.IPToU32(ip); !ok {
		c.Error("Invalid IP Address")
		return
	}
	if subnetID != 0 {
		if msg := checkIPInSubnet(ip, subnetID); msg != "" {
			c.Error(msg)
			return
		}
	}
	online := netutil.PingHost(ip)

	if subnetID != 0 {
		existing, _ := db.QueryRow("SELECT * FROM ip_addresses WHERE ip = ? AND subnet_id = ?", ip, subnetID)
		switch {
		case existing != nil && online:
			recordProbe(existing, true)
		case existing != nil:
			recordProbe(existing, false)
		case online:
			if _, err := db.Exec("INSERT INTO ip_addresses (subnet_id, ip, status, reachable, last_seen) VALUES (?, ?, 'active', 1, ?)", subnetID, ip, netutil.Now()); err != nil {
				c.Error("Could not save the result")
				return
			}
			EmitIPStatus(ip, subnetID, "active", "")
		}
	}
	result := "no reply"
	if online {
		result = "online"
	}
	c.Audit(subnetID, subnetLabel(subnetID))
	c.Success(fmt.Sprintf("Ping %s: %s", ip, result), map[string]any{"online": online})
}

// SNMPSettings returns the SNMP options from the Settings screen. Every query
// uses them; the port and the version used to be saved but ignored.
func SNMPSettings() snmpx.Params {
	row, _ := db.QueryRow(`SELECT snmp_community, snmp_version, snmp_port,
		snmp_user, snmp_auth, snmp_auth_pass, snmp_priv, snmp_priv_pass FROM settings LIMIT 1`)
	p := snmpx.Params{
		Community:    db.Str(row, "snmp_community"),
		Port:         db.Int(row, "snmp_port"),
		Version:      db.Str(row, "snmp_version"),
		User:         db.Str(row, "snmp_user"),
		Auth:         db.Str(row, "snmp_auth"),
		AuthPassword: db.Str(row, "snmp_auth_pass"),
		Priv:         db.Str(row, "snmp_priv"),
		PrivPassword: db.Str(row, "snmp_priv_pass"),
	}
	if p.Version == "v3" && p.User == "" {
		p.Version = "v2c" // very old releases offered v3 without asking for a user
	}
	return p
}

// readSNMPv3 takes the SNMP v3 fields of the Settings form over into p. An empty
// password keeps the stored one, which is never sent to the browser. It returns
// what is wrong, or "".
func readSNMPv3(c *Ctx, p *snmpx.Params) string {
	if c.Has("snmp_user") {
		p.User = strings.TrimSpace(c.Str("snmp_user"))
	}
	if c.Has("snmp_auth") {
		p.Auth = c.Str("snmp_auth")
	}
	if c.Has("snmp_priv") {
		p.Priv = c.Str("snmp_priv")
	}
	if s := c.Str("snmp_auth_pass"); s != "" {
		p.AuthPassword = s
	}
	if s := c.Str("snmp_priv_pass"); s != "" {
		p.PrivPassword = s
	}
	if p.Auth == "" {
		p.AuthPassword = ""
	}
	if p.Priv == "" {
		p.PrivPassword = ""
	}
	_, authOK := snmpx.AuthProtocols[p.Auth]
	_, privOK := snmpx.PrivProtocols[p.Priv]
	switch {
	case p.User == "" || len(p.User) > 32:
		return "SNMP v3 needs a user name of at most 32 characters."
	case p.Auth != "" && !authOK, p.Priv != "" && !privOK:
		return "Unknown SNMP v3 protocol."
	case p.Auth == "" && p.Priv != "":
		return "SNMP v3 encryption needs authentication as well."
	case p.Auth != "" && len(p.AuthPassword) < 8:
		return "The SNMP v3 authentication password must have at least 8 characters."
	case p.Priv != "" && len(p.PrivPassword) < 8:
		return "The SNMP v3 encryption password must have at least 8 characters."
	}
	return ""
}

// junkHostname matches web page titles that very old releases stored as names
// ("Apache2 Debian Default Page"). A real name has no space: matching the bare
// words used to erase names such as "debian-web01" or "test-server".
// A name ending in ".in-addr.arpa" came from a PTR record without its closing
// dot; the next scan stores the repaired name.
var junkHostname = regexp.MustCompile(`(?i)(Apache|Debian|Default Page|Nginx|Welcome|Test).*\s|\s.*(Apache|Debian|Default Page|Nginx|Welcome|Test)|\.in-addr\.arpa$`)

// MinScanMask is the largest subnet scanned (1022 addresses), by hand and by the
// poller alike. The subnet page lists every address up to the same size.
const MinScanMask = 22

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
	// Same size limit the automatic poller applies: this sweep runs inside the
	// HTTP request, so a larger network would keep the request (and the single
	// SQLite connection) busy for minutes. The SNMP ARP discovery below is not
	// affected — its work is bounded by the router's ARP table.
	if mask := db.Int(subnet, "mask"); mask < MinScanMask {
		c.Error(fmt.Sprintf("Subnet /%d is too large to scan (limit /%d). Split it into smaller subnets.", mask, MinScanMask))
		return
	}
	updated, discovered, err := RunScan(subnetID, db.Str(subnet, "subnet"), db.Int(subnet, "mask"))
	switch {
	case errors.Is(err, ErrScanRunning), errors.Is(err, ErrNothingToScan), errors.Is(err, ErrNoInternet):
		c.Error(err.Error())
		return
	case err != nil:
		c.Error("Database error during scan: " + err.Error())
		return
	}
	c.Audit(subnetID, subnetLabel(subnetID))
	c.Success(fmt.Sprintf("Scan complete. Updated: %d, Discovered: %d", updated, discovered),
		map[string]any{"updated": updated, "discovered": discovered})
}

func snmpDiscover(c *Ctx) {
	subnetID := c.QInt("subnet_id")
	routerIP := strings.TrimSpace(c.Q("router_ip"))
	// The community travels in the body: a query string ends up in proxy logs.
	// Empty means "use the one from Settings".
	params := SNMPSettings().With(strings.TrimSpace(c.Str("community")))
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

	release, ok := TryScanLock(subnetID)
	if !ok {
		c.Error(ErrScanRunning.Error())
		return
	}
	defer release()

	arpTable, err := snmpx.ArpTable(routerIP, params)
	if err != nil {
		c.Error(snmpx.Reason(err, params))
		return
	}

	network, mask := db.Str(subnet, "subnet"), db.Int(subnet, "mask")
	named := map[string]bool{} // addresses that already have a usable hostname
	rows, _ := db.Query("SELECT ip, hostname FROM ip_addresses WHERE subnet_id = ?", subnetID)
	for _, row := range rows {
		host := db.Str(row, "hostname")
		named[db.Str(row, "ip")] = host != "" && !junkHostname.MatchString(host)
	}
	found, needHost := []string{}, []string{}
	covered := childCover(subnetID, network, mask)
	for ip := range arpTable {
		_, known := named[ip]
		if !netutil.IsHostAddress(ip, network, mask) || (!known && covered(ip)) {
			continue
		}
		found = append(found, ip)
		if !named[ip] {
			needHost = append(needHost, ip)
		}
	}
	// Resolved before the transaction opens, like scan_subnet does: the database
	// has one connection, so waiting for hosts inside it froze every other user.
	hostnames := netutil.HostnamesMultiple(needHost, params)

	now := netutil.Now()
	updated, discovered := 0, 0
	changes := []ipChange{}
	err = db.Tx(func(tx *sql.Tx) error {
		existing, err := ScanRows(tx, subnetID, network, mask)
		if err != nil {
			return err
		}
		for _, ip := range found {
			mac := arpTable[ip]
			ex := existing[ip]
			if ex == nil {
				if _, err := tx.Exec("INSERT INTO ip_addresses (subnet_id, ip, hostname, status, reachable, mac, last_seen, description) VALUES (?, ?, ?, 'active', 1, ?, ?, 'SNMP Discovered')",
					subnetID, ip, hostnames[ip], mac, now); err != nil {
					return err
				}
				discovered++
				changes = append(changes, ipChange{ip, subnetID, "active", hostnames[ip]})
				continue
			}
			// A name that is already recorded stays; only gaps are filled in.
			host := db.Str(ex, "hostname")
			if hostnames[ip] != "" && (host == "" || junkHostname.MatchString(host)) {
				host = hostnames[ip]
			}
			status, changed := judge(ex, true)
			if _, err := tx.Exec("UPDATE ip_addresses SET mac = ?, hostname = ?, status = ?, reachable = 1, last_seen = ? WHERE id = ?",
				mac, host, status, now, db.Int(ex, "id")); err != nil {
				return err
			}
			updated++
			if changed {
				changes = append(changes, ipChange{ip, subnetID, "active", host})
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
	c.Audit(subnetID, subnetLabel(subnetID), "router "+routerIP)
	c.Success(fmt.Sprintf("SNMP Discovery Complete. Updated: %d, Discovered: %d", updated, discovered),
		map[string]any{"updated": updated, "discovered": discovered})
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
		if name := netutil.CleanPTR(names[0]); name != "" {
			hostname = name
		}
	}
	c.Success("", map[string]any{"ip": ip, "hostname": hostname})
}

// searchAction finds items by text (q), or everything that carries a tag (tag).
func searchAction(c *Ctx) {
	q, tag := strings.TrimSpace(c.Q("q")), c.Q("tag")
	if q == "" && tag == "" {
		c.Success("", map[string]any{"subnets": []any{}, "ips": []any{}, "devices": []any{}, "monitors": []any{}})
		return
	}
	escaped := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q)
	like := "%" + escaped + "%"
	// find runs a query ending in the condition for one kind of item.
	find := func(kind, query, table string, columns ...string) ([]map[string]any, error) {
		tagged := fmt.Sprintf("%[2]s.id IN (SELECT l.%[1]s_id FROM %[1]s_tags l JOIN tags ON tags.id = l.tag_id WHERE tags.name ", kind, table)
		if tag != "" {
			return db.Query(query+" WHERE "+tagged+"= ?)", tag)
		}
		where, args := "", []any{}
		for _, column := range columns {
			where += table + "." + column + ` LIKE ? ESCAPE '\' OR `
			args = append(args, like)
		}
		return db.Query(query+" WHERE "+where+tagged+`LIKE ? ESCAPE '\')`, append(args, like)...)
	}

	subnets, err := find("subnet", "SELECT * FROM subnets", "subnets", "name", "description", "subnet", "vrf")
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

	ips, err := find("ip", `
		SELECT ip_addresses.*, `+downSQL+` AS down, subnets.name as subnet_name, subnets.subnet as subnet_ip, subnets.mask as subnet_mask
		FROM ip_addresses
		JOIN subnets ON ip_addresses.subnet_id = subnets.id`, "ip_addresses", "ip", "hostname", "cert_name", "description", "mac")
	if err != nil {
		c.Error("Search failed")
		return
	}
	devices, err := find("device", `
		SELECT devices.id, devices.name, devices.type, devices.model, devices.rack_id, racks.name AS rack_name, ip_addresses.ip
		FROM devices
		LEFT JOIN racks ON racks.id = devices.rack_id
		LEFT JOIN ip_addresses ON ip_addresses.id = devices.ip_id`, "devices", "name", "model", "serial", "description")
	if err != nil {
		c.Error("Search failed")
		return
	}
	monitors, err := find("monitor", "SELECT id, name, kind, target, state FROM monitors", "monitors", "name", "target")
	if err != nil {
		c.Error("Search failed")
		return
	}
	attachTags("ip", ips...)
	attachMonitors(ips)
	attachTags("device", devices...)
	attachTags("monitor", monitors...)
	c.Success("", map[string]any{"subnets": subnets, "ips": ips, "devices": devices, "monitors": monitors})
}
