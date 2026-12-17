package api

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"fantom/internal/db"
)

func init() {
	register("get_stats", getStats)
	register("get_settings", getSettings)
	register("save_settings", saveSettings)
	register("get_system_info", getSystemInfo)
	register("backup_db", backupDB)
	register("reset_db", resetDB)
}

func countQuery(query string, args ...any) int {
	var n int
	db.DB.QueryRow(query, args...).Scan(&n)
	return n
}

func getStats(c *Ctx) {
	largest, err := db.Query(`
		SELECT subnets.name, subnets.subnet, subnets.mask, COUNT(ip_addresses.id) as count
		FROM subnets
		LEFT JOIN ip_addresses ON subnets.id = ip_addresses.subnet_id
		GROUP BY subnets.id
		ORDER BY count DESC
		LIMIT 5`)
	if err != nil {
		c.Error("Could not load stats")
		return
	}
	recent, err := db.Query(`
		SELECT ip_addresses.ip, ip_addresses.status, ip_addresses.last_seen, subnets.name as subnet_name
		FROM ip_addresses
		JOIN subnets ON ip_addresses.subnet_id = subnets.id
		WHERE ip_addresses.last_seen IS NOT NULL
		ORDER BY ip_addresses.last_seen DESC
		LIMIT 5`)
	if err != nil {
		c.Error("Could not load stats")
		return
	}
	c.Success("", map[string]any{
		"subnets_count":   countQuery("SELECT COUNT(*) FROM subnets"),
		"ips_active":      countQuery("SELECT COUNT(*) FROM ip_addresses WHERE status = 'active'"),
		"ips_offline":     countQuery("SELECT COUNT(*) FROM ip_addresses WHERE status = 'offline'"),
		"ips_reserved":    countQuery("SELECT COUNT(*) FROM ip_addresses WHERE status = 'reserved'"),
		"recent_ips":      recent,
		"largest_subnets": largest,
	})
}

func getSettings(c *Ctx) {
	settings, err := db.QueryRow(`SELECT ping_timeout, scan_interval, ports_to_scan,
		snmp_community, snmp_version, snmp_port, last_scan_time FROM settings LIMIT 1`)
	if err != nil {
		c.Error("Could not load settings")
		return
	}
	c.Success("", map[string]any{"settings": settings})
}

var portSplit = regexp.MustCompile(`[\s,]+`)

func saveSettings(c *Ctx) {
	existing, _ := db.QueryRow(`SELECT ping_timeout, scan_interval, ports_to_scan,
		snmp_community, snmp_version, snmp_port FROM settings LIMIT 1`)
	if existing == nil {
		existing = map[string]any{
			"ping_timeout": "1", "scan_interval": "60",
			"ports_to_scan": "22,80,443,3389", "snmp_community": "public",
			"snmp_version": "v2c", "snmp_port": "161",
		}
	}

	pingTimeout := db.Int(existing, "ping_timeout")
	if c.Has("ping_timeout") {
		pingTimeout = c.Int("ping_timeout")
	}
	scanInterval := db.Int(existing, "scan_interval")
	if c.Has("scan_interval") {
		scanInterval = c.Int("scan_interval")
	}
	snmpCommunity := db.Str(existing, "snmp_community")
	if c.Has("snmp_community") && strings.TrimSpace(c.Str("snmp_community")) != "" {
		snmpCommunity = strings.TrimSpace(c.Str("snmp_community"))
	}
	if snmpCommunity == "" {
		snmpCommunity = "public"
	}
	snmpVersion := db.Str(existing, "snmp_version")
	if v := c.Str("snmp_version"); v == "v1" || v == "v2c" || v == "v3" {
		snmpVersion = v
	}
	if snmpVersion == "" {
		snmpVersion = "v2c"
	}
	snmpPort := db.Int(existing, "snmp_port")
	if p := c.Int("snmp_port"); p >= 1 && p <= 65535 {
		snmpPort = p
	}
	if snmpPort == 0 {
		snmpPort = 161
	}

	portsToScan := db.Str(existing, "ports_to_scan")
	if c.Has("ports_to_scan") {
		valid := []string{}
		seen := map[int]bool{}
		for _, p := range portSplit.Split(strings.TrimSpace(c.Str("ports_to_scan")), -1) {
			if n, err := strconv.Atoi(p); err == nil && n >= 1 && n <= 65535 && !seen[n] {
				seen[n] = true
				valid = append(valid, strconv.Itoa(n))
			}
		}
		if len(valid) == 0 {
			c.Error("Invalid port format. Please enter valid port numbers between 1 and 65535.")
			return
		}
		portsToScan = strings.Join(valid, ",")
	}

	if _, err := db.Exec(`UPDATE settings SET ping_timeout = ?, scan_interval = ?,
		ports_to_scan = ?, snmp_community = ?, snmp_version = ?, snmp_port = ?`,
		pingTimeout, scanInterval, portsToScan, snmpCommunity, snmpVersion, snmpPort); err != nil {
		c.Error("Could not save settings")
		return
	}

	c.Success("Settings saved successfully", nil)
}

func getSystemInfo(c *Ctx) {
	var dbSize int64
	if fi, err := os.Stat(db.Path); err == nil {
		dbSize = fi.Size()
	}
	sqliteVersion := ""
	db.DB.QueryRow("SELECT sqlite_version()").Scan(&sqliteVersion)
	c.Success("", map[string]any{
		"runtime_version": runtime.Version() + " (ROOF)",
		"os":              runtime.GOOS + " " + runtime.GOARCH,
		"server":          "ROOF Go HTTP",
		"db_size":         strconv.FormatInt(dbSize, 10),
		"sqlite_version":  sqliteVersion,
	})
}

func backupDB(c *Ctx) {
	if _, err := os.Stat(db.Path); err != nil {
		c.Error("Database not found")
		return
	}
	// VACUUM INTO produces a consistent snapshot even with WAL active
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("roof_backup_%d.sqlite", time.Now().UnixNano()))
	if _, err := db.Exec("VACUUM INTO ?", tmp); err != nil {
		c.Error("Backup failed: " + err.Error())
		return
	}
	defer os.Remove(tmp)
	data, err := os.ReadFile(tmp)
	if err != nil {
		c.Error("Backup failed: " + err.Error())
		return
	}
	filename := "roof_backup_" + time.Now().Format("2006-01-02_15-04") + ".sqlite"
	c.W.Header().Set("Content-Type", "application/x-sqlite3")
	c.W.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	c.W.Header().Set("Content-Length", strconv.Itoa(len(data)))
	c.W.Write(data)
}

func resetDB(c *Ctx) {
	for _, q := range []string{
		"DELETE FROM ip_addresses",
		"DELETE FROM subnet_tags",
		"DELETE FROM subnets",
		"DELETE FROM tags",
		"VACUUM",
	} {
		if _, err := db.Exec(q); err != nil {
			c.Error("Reset failed: " + err.Error())
			return
		}
	}
	c.Success("Database reset successfully", nil)
}
