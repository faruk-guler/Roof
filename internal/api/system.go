package api

import (
	"database/sql"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"fantom/internal/auth"
	"fantom/internal/db"
)

func init() {
	register("get_stats", getStats)
	register("get_settings", getSettings)
	register("save_settings", saveSettings)
	register("get_system_info", getSystemInfo)
	register("backup_db", backupDB)
	register("reset_db", resetDB)
	register("restore_db", restoreDB)
}

func countQuery(query string, args ...any) int {
	var n int
	db.DB.QueryRow(query, args...).Scan(&n)
	return n
}

func getStats(c *Ctx) {
	c.Success("", map[string]any{
		"subnets_count": countQuery("SELECT COUNT(*) FROM subnets"),
		"ips_active":    countQuery("SELECT COUNT(*) FROM ip_addresses WHERE status = 'active'"),
		"ips_offline":   countQuery("SELECT COUNT(*) FROM ip_addresses WHERE " + downSQL),
		"ips_reserved":  countQuery("SELECT COUNT(*) FROM ip_addresses WHERE status = 'reserved'"),
	})
}

func getSettings(c *Ctx) {
	settings, err := db.QueryRow(`SELECT scan_interval, ports_to_scan, lldp_auto,
		snmp_community, snmp_version, snmp_port, snmp_user, snmp_auth, snmp_priv,
		snmp_auth_pass != '' AS snmp_auth_set, snmp_priv_pass != '' AS snmp_priv_set, last_scan_time FROM settings LIMIT 1`)
	if err != nil {
		c.Error("Could not load settings")
		return
	}
	c.hideSecrets(settings)
	c.Success("", map[string]any{"settings": settings})
}

// hideSecrets drops the SNMP community and user from rows sent to non-admin accounts: it
// works as a password for the network equipment.
func (c *Ctx) hideSecrets(rows ...map[string]any) {
	if c.Sess != nil && c.Sess.Role == "admin" {
		return
	}
	for _, row := range rows {
		delete(row, "snmp_community")
		delete(row, "snmp_user")
	}
}

// maxScanInterval is one week, in minutes.
const maxScanInterval = 7 * 24 * 60

var portSplit = regexp.MustCompile(`[\s,]+`)

func saveSettings(c *Ctx) {
	existing, _ := db.QueryRow(`SELECT scan_interval, ports_to_scan, lldp_auto,
		snmp_community, snmp_version, snmp_port FROM settings LIMIT 1`)
	if existing == nil {
		existing = map[string]any{
			"scan_interval": "15", "lldp_auto": "0",
			"ports_to_scan": "22,80,443,3389", "snmp_community": "public",
			"snmp_version": "v2c", "snmp_port": "161",
		}
	}

	scanInterval := db.Int(existing, "scan_interval")
	if c.Has("scan_interval") {
		n, err := strconv.Atoi(strings.TrimSpace(c.Str("scan_interval")))
		if err != nil || n < 0 || n > maxScanInterval {
			c.Error(fmt.Sprintf("Scan interval must be between 0 (disabled) and %d minutes.", maxScanInterval))
			return
		}
		scanInterval = n
	}
	lldpAuto := db.Int(existing, "lldp_auto")
	if c.Has("lldp_auto") {
		lldpAuto = 0
		if c.Int("lldp_auto") != 0 {
			lldpAuto = 1
		}
	}
	snmpCommunity := db.Str(existing, "snmp_community")
	if c.Has("snmp_community") && strings.TrimSpace(c.Str("snmp_community")) != "" {
		snmpCommunity = strings.TrimSpace(c.Str("snmp_community"))
	}
	if snmpCommunity == "" {
		snmpCommunity = "public"
	}
	snmpVersion := db.Str(existing, "snmp_version")
	if v := c.Str("snmp_version"); v != "" {
		if v != "v1" && v != "v2c" && v != "v3" {
			c.Error("Unsupported SNMP version. Use v1, v2c or v3.")
			return
		}
		snmpVersion = v
	}
	old := SNMPSettings()
	v3 := old
	if snmpVersion == "v3" && (old.Version == "v3" || c.Str("snmp_version") == "v3") {
		if problem := readSNMPv3(c, &v3); problem != "" {
			c.Error(problem)
			return
		}
	} else if snmpVersion != "v1" {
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

	if _, err := db.Exec(`UPDATE settings SET lldp_auto = ?, scan_interval = ?,
		ports_to_scan = ?, snmp_community = ?, snmp_version = ?, snmp_port = ?,
		snmp_user = ?, snmp_auth = ?, snmp_auth_pass = ?, snmp_priv = ?, snmp_priv_pass = ?`,
		lldpAuto, scanInterval, portsToScan, snmpCommunity, snmpVersion, snmpPort,
		v3.User, v3.Auth, v3.AuthPassword, v3.Priv, v3.PrivPassword); err != nil {
		c.Error("Could not save settings")
		return
	}

	community := ""
	if db.Str(existing, "snmp_community") != snmpCommunity {
		community = "SNMP community changed" // the value itself is a secret
	}
	password := ""
	if old.AuthPassword != v3.AuthPassword || old.PrivPassword != v3.PrivPassword {
		password = "SNMP v3 password changed"
	}
	c.Audit(0,
		change("scan interval", db.Str(existing, "scan_interval"), strconv.Itoa(scanInterval)),
		change("automatic LLDP cabling", db.Str(existing, "lldp_auto"), strconv.Itoa(lldpAuto)),
		change("ports", db.Str(existing, "ports_to_scan"), portsToScan),
		change("SNMP version", db.Str(existing, "snmp_version"), snmpVersion),
		change("SNMP port", db.Str(existing, "snmp_port"), strconv.Itoa(snmpPort)),
		change("SNMP v3 user", old.User, v3.User),
		change("SNMP v3 authentication", old.Auth, v3.Auth),
		change("SNMP v3 encryption", old.Priv, v3.Priv),
		community, password)
	c.Success("Settings saved successfully", nil)
}

func getSystemInfo(c *Ctx) {
	// Counted in pages: the file itself lags behind while recent writes are
	// still in the write-ahead log.
	dbSize := countQuery("SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()")
	sqliteVersion := ""
	db.DB.QueryRow("SELECT sqlite_version()").Scan(&sqliteVersion)
	c.Success("", map[string]any{
		"runtime_version": runtime.Version() + " (ROOF)",
		"os":              runtime.GOOS + " " + runtime.GOARCH,
		"server":          "ROOF Go HTTP",
		"db_size":         strconv.Itoa(dbSize),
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

// restoreDB replaces all data with an uploaded backup_db file. The checks and
// the all-or-nothing copy live in db.Restore.
func restoreDB(c *Ctx) {
	reader, err := c.R.MultipartReader()
	if err != nil {
		c.Error("No backup file was uploaded")
		return
	}
	part, err := reader.NextPart()
	if err != nil || part.FormName() != "backup" {
		c.Error("No backup file was uploaded")
		return
	}
	tmp, err := os.CreateTemp("", "roof_restore_*.sqlite")
	if err != nil {
		c.Error("Could not store the upload")
		return
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, part)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		c.Error("The upload failed or the file is larger than 512 MB")
		return
	}

	saved, err := db.Restore(tmp.Name())
	if err != nil {
		c.Error("Nothing was changed: " + err.Error())
		return
	}
	EmitTopologyChanged()
	// Accounts come from the backup now: everyone signs in again.
	auth.RevokeAll()
	c.Audit(0, "previous data kept as "+saved)
	c.Success("Backup restored. Sign in again with an account from the backup.", map[string]any{"previous": saved})
}

// resetDB empties the whole inventory and its history in one transaction. User
// accounts and settings stay, so the admin is not locked out of the program.
func resetDB(c *Ctx) {
	err := db.Tx(func(tx *sql.Tx) error {
		for _, table := range []string{
			"links", "ports", "interfaces", "devices", "racks",
			"ip_tags", "device_tags", "monitor_tags", "ip_addresses", "subnet_tags", "subnets", "tags",
			"locations", "monitors", "domains", "events_log",
		} {
			if _, err := tx.Exec("DELETE FROM " + table); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.Error("Reset failed, nothing was deleted: " + err.Error())
		return
	}
	// Only gives the file space back; the data is already gone if this fails.
	if _, err := db.Exec("VACUUM"); err != nil {
		log.Printf("reset: vacuum: %v", err)
	}
	EmitTopologyChanged()
	c.Audit(0, "inventory, topology, monitors and history erased; accounts and settings kept")
	c.Success("Database reset successfully", nil)
}
