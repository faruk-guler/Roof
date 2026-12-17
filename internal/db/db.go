// Package db opens the shared SQLite database and owns the schema plus
// idempotent CREATE TABLE / ALTER TABLE migrations. The layout is stable
// so existing db.sqlite files from earlier releases keep working.
package db

import (
	"database/sql"
	"fmt"
	"log"
	"strconv"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

var DB *sql.DB

// Path is the database file location (set by Open, used by backup/system info).
var Path string

func Open(path string) error {
	Path = path
	dsn := "file:" + path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	d, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	// Single connection avoids SQLITE_BUSY under concurrent writers;
	// throughput is ample for this application's scale.
	d.SetMaxOpenConns(1)
	if err := d.Ping(); err != nil {
		return err
	}
	DB = d
	return migrate()
}

func migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS settings (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			admin_password TEXT NOT NULL,
			readonly_password TEXT DEFAULT NULL,
			ping_timeout INTEGER DEFAULT 1,
			scan_interval INTEGER DEFAULT 1,
			last_scan_time TEXT DEFAULT NULL,
			ports_to_scan TEXT DEFAULT '22,80,443,3389',
			snmp_community TEXT DEFAULT 'public',
			snmp_version TEXT DEFAULT 'v2c',
			snmp_port INTEGER DEFAULT 161
		)`,
		`CREATE TABLE IF NOT EXISTS tags (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			color TEXT DEFAULT '#3b82f6',
			description TEXT
		)`,
		`CREATE TABLE IF NOT EXISTS subnets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			subnet TEXT NOT NULL,
			mask INTEGER NOT NULL,
			name TEXT NOT NULL,
			description TEXT,
			tag_id INTEGER DEFAULT NULL,
			parent_id INTEGER DEFAULT NULL,
			vrf TEXT,
			FOREIGN KEY(tag_id) REFERENCES tags(id) ON DELETE SET NULL,
			FOREIGN KEY(parent_id) REFERENCES subnets(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ip_addresses (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			subnet_id INTEGER NOT NULL,
			ip TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			hostname TEXT,
			mac TEXT,
			ports TEXT DEFAULT NULL,
			description TEXT,
			last_seen DATETIME,
			FOREIGN KEY(subnet_id) REFERENCES subnets(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS subnet_tags (
			subnet_id INTEGER NOT NULL,
			tag_id INTEGER NOT NULL,
			PRIMARY KEY(subnet_id, tag_id),
			FOREIGN KEY(subnet_id) REFERENCES subnets(id) ON DELETE CASCADE,
			FOREIGN KEY(tag_id) REFERENCES tags(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS locations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			parent_id INTEGER DEFAULT NULL,
			name TEXT NOT NULL,
			type TEXT NOT NULL DEFAULT 'site',
			description TEXT,
			FOREIGN KEY(parent_id) REFERENCES locations(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS racks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			location_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			u_height INTEGER NOT NULL DEFAULT 42,
			description TEXT,
			FOREIGN KEY(location_id) REFERENCES locations(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS devices (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rack_id INTEGER DEFAULT NULL,
			name TEXT NOT NULL,
			type TEXT NOT NULL DEFAULT 'other',
			u_start INTEGER DEFAULT NULL,
			u_size INTEGER NOT NULL DEFAULT 1,
			model TEXT,
			serial TEXT,
			ip_id INTEGER DEFAULT NULL,
			port_count INTEGER NOT NULL DEFAULT 0,
			snmp_community TEXT DEFAULT NULL,
			description TEXT,
			FOREIGN KEY(rack_id) REFERENCES racks(id) ON DELETE SET NULL,
			FOREIGN KEY(ip_id) REFERENCES ip_addresses(id) ON DELETE SET NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ports (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			type TEXT NOT NULL DEFAULT 'rj45',
			description TEXT,
			UNIQUE(device_id, name),
			FOREIGN KEY(device_id) REFERENCES devices(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS links (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			port_a_id INTEGER NOT NULL UNIQUE,
			port_b_id INTEGER NOT NULL UNIQUE,
			cable_type TEXT NOT NULL DEFAULT 'data',
			source TEXT NOT NULL DEFAULT 'manual',
			description TEXT,
			FOREIGN KEY(port_a_id) REFERENCES ports(id) ON DELETE CASCADE,
			FOREIGN KEY(port_b_id) REFERENCES ports(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'readonly',
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		// Persistent event/audit trail: Tasks & Events tabs, Audit Log view and
		// the notification centre all read from this single table.
		// ts defaults to localtime so it matches netutil.Now() timestamps.
		`CREATE TABLE IF NOT EXISTS events_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ts TEXT NOT NULL DEFAULT (datetime('now','localtime')),
			kind TEXT NOT NULL DEFAULT 'audit',
			action TEXT NOT NULL DEFAULT '',
			severity TEXT NOT NULL DEFAULT 'info',
			username TEXT DEFAULT NULL,
			subnet_id INTEGER DEFAULT NULL,
			ip_id INTEGER DEFAULT NULL,
			message TEXT DEFAULT NULL,
			data TEXT DEFAULT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_events_log_subnet ON events_log(subnet_id, ts)`,
		`CREATE INDEX IF NOT EXISTS idx_events_log_kind ON events_log(kind, ts)`,
		// Utilisation snapshots for the subnet Monitor tab. A row is written only
		// when a scan changes the counts, so an idle network stays flat.
		`CREATE TABLE IF NOT EXISTS subnet_stats (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			subnet_id INTEGER NOT NULL,
			ts TEXT NOT NULL DEFAULT (datetime('now','localtime')),
			total INTEGER NOT NULL DEFAULT 0,
			active INTEGER NOT NULL DEFAULT 0,
			offline INTEGER NOT NULL DEFAULT 0,
			reserved INTEGER NOT NULL DEFAULT 0,
			free INTEGER NOT NULL DEFAULT 0,
			FOREIGN KEY(subnet_id) REFERENCES subnets(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_subnet_stats ON subnet_stats(subnet_id, ts)`,
		// Foreign-key lookups. The inventory tree, the subnet pane and every
		// status change join on these columns; without an index each is a scan.
		`CREATE INDEX IF NOT EXISTS idx_ip_addresses_subnet ON ip_addresses(subnet_id)`,
		`CREATE INDEX IF NOT EXISTS idx_devices_ip ON devices(ip_id)`,
		`CREATE INDEX IF NOT EXISTS idx_devices_rack ON devices(rack_id)`,
		`CREATE INDEX IF NOT EXISTS idx_ports_device ON ports(device_id)`,
		`CREATE INDEX IF NOT EXISTS idx_racks_location ON racks(location_id)`,
		`CREATE INDEX IF NOT EXISTS idx_subnets_parent ON subnets(parent_id)`,
		`CREATE INDEX IF NOT EXISTS idx_locations_parent ON locations(parent_id)`,
	}
	for _, s := range stmts {
		if _, err := DB.Exec(s); err != nil {
			return fmt.Errorf("schema: %w", err)
		}
	}

	// Column migrations for older PHP installations
	addColumn := func(table, column, decl string) {
		rows, err := DB.Query("PRAGMA table_info(" + table + ")")
		if err != nil {
			return
		}
		found := false
		for rows.Next() {
			var cid int
			var name, ctype string
			var notnull int
			var dflt sql.NullString
			var pk int
			if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil && name == column {
				found = true
			}
		}
		rows.Close()
		if !found {
			DB.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + decl)
		}
	}
	addColumn("settings", "scan_interval", "INTEGER DEFAULT 1")
	addColumn("settings", "last_scan_time", "TEXT DEFAULT NULL")
	addColumn("settings", "readonly_password", "TEXT DEFAULT NULL")
	addColumn("settings", "ports_to_scan", "TEXT DEFAULT '22,80,443,3389'")
	addColumn("settings", "snmp_community", "TEXT DEFAULT 'public'")
	addColumn("settings", "snmp_version", "TEXT DEFAULT 'v2c'")
	addColumn("settings", "snmp_port", "INTEGER DEFAULT 161")
	addColumn("ip_addresses", "mac", "TEXT")
	addColumn("ip_addresses", "ports", "TEXT DEFAULT NULL")
	addColumn("subnets", "tag_id", "INTEGER DEFAULT NULL")
	addColumn("subnets", "parent_id", "INTEGER DEFAULT NULL")
	addColumn("subnets", "vrf", "TEXT")
	addColumn("subnets", "location_id", "INTEGER DEFAULT NULL")

	// One row per address per subnet. save_ip used to check-then-insert with no
	// constraint behind it, so concurrent writes could leave duplicates. The
	// index is only created when the table is already clean: silently deleting a
	// user's duplicate rows would destroy data, so a conflict is reported.
	if dups := duplicateIPGroups(); dups == 0 {
		if _, err := DB.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_ip_addresses_unique ON ip_addresses(subnet_id, ip)`); err != nil {
			log.Printf("db: unique IP index could not be created: %v", err)
		}
	} else {
		log.Printf("db: %d (subnet_id, ip) group(s) hold duplicates; unique index skipped until they are merged", dups)
	}

	// Default settings row (admin/admin, readonly/readonly) like the PHP installer
	var count int
	if err := DB.QueryRow("SELECT COUNT(*) FROM settings").Scan(&count); err == nil && count == 0 {
		adminHash, _ := bcrypt.GenerateFromPassword([]byte("admin"), bcrypt.DefaultCost)
		roHash, _ := bcrypt.GenerateFromPassword([]byte("readonly"), bcrypt.DefaultCost)
		DB.Exec("INSERT INTO settings (admin_password, readonly_password) VALUES (?, ?)",
			string(adminHash), string(roHash))
	}

	// Seed the users table from legacy settings passwords (admin hash -> root)
	var userCount int
	if err := DB.QueryRow("SELECT COUNT(*) FROM users").Scan(&userCount); err == nil && userCount == 0 {
		var adminHash, roHash sql.NullString
		if DB.QueryRow("SELECT admin_password, readonly_password FROM settings LIMIT 1").Scan(&adminHash, &roHash) == nil {
			if adminHash.String != "" {
				DB.Exec("INSERT INTO users (username, password_hash, role) VALUES ('root', ?, 'admin')", adminHash.String)
			}
			if roHash.String != "" {
				DB.Exec("INSERT INTO users (username, password_hash, role) VALUES ('readonly', ?, 'readonly')", roHash.String)
			}
		}
	}

	DB.Exec("INSERT OR IGNORE INTO subnet_tags (subnet_id, tag_id) SELECT id, tag_id FROM subnets WHERE tag_id IS NOT NULL")
	PruneEventsLog()
	PruneSubnetStats()
	return nil
}

// duplicateIPGroups counts (subnet_id, ip) pairs that appear more than once.
func duplicateIPGroups() int {
	var n int
	DB.QueryRow(`SELECT COUNT(*) FROM (
		SELECT subnet_id, ip FROM ip_addresses GROUP BY subnet_id, ip HAVING COUNT(*) > 1)`).Scan(&n)
	return n
}

// Event log retention. The poller calls PruneEventsLog hourly and migrate()
// runs it once at startup, so the trail cannot grow without bound.
const (
	eventLogMaxRows = 10000
	eventLogMaxAge  = 30 // days
)

func PruneEventsLog() {
	if DB == nil {
		return
	}
	DB.Exec("DELETE FROM events_log WHERE id NOT IN (SELECT id FROM events_log ORDER BY id DESC LIMIT ?)", eventLogMaxRows)
	DB.Exec("DELETE FROM events_log WHERE ts < datetime('now','localtime',?)", fmt.Sprintf("-%d days", eventLogMaxAge))
}

// Subnet utilisation snapshot retention. Rows are only written on change, so a
// generous cap is enough to keep the Monitor tab's 30-day range available.
const (
	statsMaxRows = 20000
	statsMaxAge  = 30 // days
)

func PruneSubnetStats() {
	if DB == nil {
		return
	}
	DB.Exec("DELETE FROM subnet_stats WHERE id NOT IN (SELECT id FROM subnet_stats ORDER BY id DESC LIMIT ?)", statsMaxRows)
	DB.Exec("DELETE FROM subnet_stats WHERE ts < datetime('now','localtime',?)", fmt.Sprintf("-%d days", statsMaxAge))
}

// ---------------------------------------------------------------------------
// PDO-style helpers: all column values are returned as strings (or nil),
// exactly like PHP PDO's default fetch mode, so the existing JS keeps working.
// ---------------------------------------------------------------------------

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

func maps(q querier, query string, args ...any) ([]map[string]any, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		for i := range vals {
			vals[i] = new(sql.NullString)
		}
		if err := rows.Scan(vals...); err != nil {
			return nil, err
		}
		m := make(map[string]any, len(cols))
		for i, c := range cols {
			ns := vals[i].(*sql.NullString)
			if ns.Valid {
				m[c] = ns.String
			} else {
				m[c] = nil
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func Query(query string, args ...any) ([]map[string]any, error) { return maps(DB, query, args...) }

func QueryRow(query string, args ...any) (map[string]any, error) {
	rows, err := maps(DB, query, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func Exec(query string, args ...any) (sql.Result, error) { return DB.Exec(query, args...) }

func TxQuery(tx *sql.Tx, query string, args ...any) ([]map[string]any, error) {
	return maps(tx, query, args...)
}

func TxQueryRow(tx *sql.Tx, query string, args ...any) (map[string]any, error) {
	rows, err := maps(tx, query, args...)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return rows[0], nil
}

func Tx(fn func(tx *sql.Tx) error) error {
	tx, err := DB.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Str returns a map value as string ("" for nil), mirroring PHP's loose casts.
func Str(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		if s, ok := v.(string); ok {
			return s
		}
		return fmt.Sprint(v)
	}
	return ""
}

// Int returns a map value as int (0 for nil/invalid).
func Int(m map[string]any, key string) int {
	n, _ := strconv.Atoi(Str(m, key))
	return n
}
