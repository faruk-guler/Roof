package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// requiredTables identify a ROOF database. Newer tables are created by migrate.
var requiredTables = []string{"settings", "subnets", "ip_addresses"}

// Restore replaces the content of the live database with the backup file at
// path (which it may upgrade in place) and returns the name of the safety copy
// taken first. The file is checked and upgraded before anything is touched, and
// the copy runs in one transaction: on any error the live data stays as it was.
//
// Rows are copied through the open connection instead of swapping files,
// because the rest of the program holds that connection and Windows does not
// replace open files.
func Restore(path string) (safetyCopy string, err error) {
	if err := prepareBackup(path); err != nil {
		return "", err
	}

	base := strings.TrimSuffix(filepath.Base(Path), filepath.Ext(Path))
	safetyCopy = fmt.Sprintf("%s.before-restore-%s.sqlite", base, time.Now().Format("20060102-150405.000"))
	if _, err := DB.Exec("VACUUM INTO ?", filepath.Join(filepath.Dir(Path), safetyCopy)); err != nil {
		return "", fmt.Errorf("the current data could not be saved first: %w", err)
	}

	ctx := context.Background()
	conn, err := DB.Conn(ctx) // the only connection: everyone else waits
	if err != nil {
		return safetyCopy, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS backup", path); err != nil {
		return safetyCopy, err
	}
	defer conn.ExecContext(ctx, "DETACH DATABASE backup")
	// Cannot be changed inside a transaction. Tables are copied one by one, so
	// references are complete only at the end; prepareBackup verified them.
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return safetyCopy, err
	}
	defer conn.ExecContext(ctx, "PRAGMA foreign_keys = ON")

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return safetyCopy, err
	}
	defer tx.Rollback()
	tables, err := TxQuery(tx, "SELECT name FROM main.sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'")
	if err != nil {
		return safetyCopy, err
	}
	for _, t := range tables {
		table := Str(t, "name")
		columns, err := sharedColumns(tx, table)
		if err != nil {
			return safetyCopy, err
		}
		if _, err := tx.Exec("DELETE FROM main." + quote(table)); err != nil {
			return safetyCopy, err
		}
		if columns == "" {
			continue // the table does not exist in the backup
		}
		if _, err := tx.Exec(fmt.Sprintf("INSERT INTO main.%[1]s (%[2]s) SELECT %[2]s FROM backup.%[1]s", quote(table), columns)); err != nil {
			return safetyCopy, fmt.Errorf("table %s: %w", table, err)
		}
	}
	return safetyCopy, tx.Commit()
}

// prepareBackup verifies that path is a usable ROOF database and brings it to
// the current schema.
func prepareBackup(path string) error {
	head := make([]byte, 16)
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	n, _ := f.Read(head)
	f.Close()
	if string(head[:n]) != "SQLite format 3\x00" {
		return errors.New("this is not a ROOF backup file (.sqlite)")
	}

	d, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(DELETE)")
	if err != nil {
		return err
	}
	defer d.Close()
	d.SetMaxOpenConns(1)

	var check string
	if err := d.QueryRow("PRAGMA integrity_check(1)").Scan(&check); err != nil || check != "ok" {
		return errors.New("the backup file is damaged")
	}
	for _, table := range requiredTables {
		if count(d, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table) == 0 {
			return errors.New("this database does not belong to ROOF")
		}
	}
	// ROOF has none of these; in a file from elsewhere they could run SQL.
	if count(d, "SELECT COUNT(*) FROM sqlite_master WHERE type IN ('trigger', 'view')") > 0 {
		return errors.New("the backup file contains triggers or views and was refused")
	}
	var version int
	d.QueryRow("PRAGMA user_version").Scan(&version)
	if version > currentSchema {
		return errors.New("this backup was made by a newer ROOF version; update the program first")
	}
	if err := migrate(d); err != nil {
		return fmt.Errorf("the backup could not be upgraded: %w", err)
	}
	if count(d, "SELECT COUNT(*) FROM users WHERE role = 'admin'") == 0 {
		return errors.New("the backup has no administrator account, nobody could sign in")
	}
	if rows, err := maps(d, "PRAGMA foreign_key_check"); err != nil || len(rows) > 0 {
		return errors.New("the backup file contains broken references")
	}
	return nil
}

func count(d *sql.DB, query string, args ...any) int {
	n := 0
	d.QueryRow(query, args...).Scan(&n)
	return n
}

func quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// sharedColumns lists the columns both databases have, so column order and
// leftovers of older releases do not matter.
func sharedColumns(tx *sql.Tx, table string) (string, error) {
	rows, err := TxQuery(tx, `SELECT m.name FROM pragma_table_info(?, 'main') m
		JOIN pragma_table_info(?, 'backup') b ON b.name = m.name`, table, table)
	if err != nil {
		return "", err
	}
	names := []string{}
	for _, row := range rows {
		names = append(names, quote(Str(row, "name")))
	}
	return strings.Join(names, ", "), nil
}
