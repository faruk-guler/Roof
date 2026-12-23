package api

import (
	"bytes"
	"database/sql"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fantom/internal/auth"
	"fantom/internal/db"
)

func upload(t *testing.T, content []byte) map[string]any {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, _ := form.CreateFormFile("backup", "b.sqlite")
	part.Write(content)
	form.Close()
	rec := httptest.NewRecorder()
	sess := auth.Login(rec, nil, "admin", "root", false)
	req := httptest.NewRequest("POST", "/api.php?action=restore_db", &body)
	req.AddCookie(rec.Result().Cookies()[0])
	req.Header.Set("X-CSRF-Token", sess.CSRF)
	req.Header.Set("Content-Type", form.FormDataContentType())
	rec = httptest.NewRecorder()
	Handler(rec, req)
	return decode(t, rec)
}

func snapshot(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snap.sqlite")
	mustExec(t, "VACUUM INTO ?", path)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRestoreBringsEverythingBack(t *testing.T) {
	openTestDB(t)
	loc := mustExec(t, "INSERT INTO locations (name) VALUES ('Site')")
	rack := mustExec(t, "INSERT INTO racks (location_id, name) VALUES (?, 'R')", loc)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'Old')")
	ip := mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, hostname, last_seen) VALUES (?, '10.0.0.5', 'srv', '2026-01-02 03:04:05')", sub)
	mustExec(t, "INSERT INTO devices (rack_id, name, ip_id, u_start) VALUES (?, 'SW', ?, 4)", rack, ip)
	mustExec(t, "UPDATE settings SET scan_interval = 42")
	mustExec(t, "UPDATE users SET password_hash = 'old-hash' WHERE username = 'root'")
	backup := snapshot(t)

	mustExec(t, "DELETE FROM subnets")
	mustExec(t, "DELETE FROM locations")
	mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.9.0.0', 24, 'New')")
	mustExec(t, "INSERT INTO users (username, password_hash, role) VALUES ('later', 'x', 'admin')")
	mustExec(t, "UPDATE settings SET scan_interval = 1")

	body := upload(t, backup)
	if body["status"] != "success" {
		t.Fatalf("restore = %v", body)
	}
	row, _ := db.QueryRow(`SELECT s.name, i.hostname, i.last_seen, d.name AS dev, d.u_start, r.name AS rack FROM subnets s
		JOIN ip_addresses i ON i.subnet_id = s.id JOIN devices d ON d.ip_id = i.id JOIN racks r ON r.id = d.rack_id`)
	if db.Str(row, "name") != "Old" || db.Str(row, "last_seen") != "2026-01-02 03:04:05" || db.Str(row, "dev") != "SW" || db.Str(row, "rack") != "R" {
		t.Errorf("restored rows = %v", row)
	}
	if countQuery("SELECT COUNT(*) FROM subnets") != 1 || countQuery("SELECT COUNT(*) FROM users") != 1 || countQuery("SELECT scan_interval FROM settings") != 42 {
		t.Error("newer data survived the restore")
	}
	if len(auth.Snapshot("")) != 0 {
		t.Error("sessions must end with the restore")
	}
	if msg, _ := lastAudit(t); !strings.Contains(msg, "before-restore") {
		t.Errorf("audit = %q", msg)
	}
	if countQuery("PRAGMA foreign_keys") != 1 {
		t.Error("foreign keys must be enforced again")
	}
	mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.8.0.0', 24, 'after')") // still writable

	// The safety copy holds the data from before and can be restored in turn.
	saved, _ := body["previous"].(string)
	previous, err := os.ReadFile(filepath.Join(filepath.Dir(db.Path), saved))
	if err != nil {
		t.Fatal(err)
	}
	if body := upload(t, previous); body["status"] != "success" || countQuery("SELECT COUNT(*) FROM subnets WHERE name = 'New'") != 1 {
		t.Errorf("restoring the safety copy = %v", body)
	}
}

func TestRestoreUpgradesAnOldBackup(t *testing.T) {
	openTestDB(t)
	mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'Legacy')")
	path := filepath.Join(t.TempDir(), "old.sqlite")
	os.WriteFile(path, snapshot(t), 0o600)
	alter(t, path, "ALTER TABLE settings DROP COLUMN lldp_auto", "DROP TABLE users", "PRAGMA user_version = 0")
	old, _ := os.ReadFile(path)
	if body := upload(t, old); body["status"] != "success" {
		t.Fatalf("restore = %v", body)
	}
	if countQuery("SELECT COUNT(*) FROM users WHERE role = 'admin'") != 1 || countQuery("SELECT lldp_auto FROM settings") != 1 {
		t.Error("the old backup was not upgraded")
	}
}

func alter(t *testing.T, path string, statements ...string) {
	t.Helper()
	d, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for _, s := range statements {
		if _, err := d.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func TestBadBackupsChangeNothing(t *testing.T) {
	openTestDB(t)
	mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'Keep')")
	good := snapshot(t)
	changed := func(statements ...string) []byte {
		path := filepath.Join(t.TempDir(), "x.sqlite")
		os.WriteFile(path, good, 0o600)
		alter(t, path, statements...)
		b, _ := os.ReadFile(path)
		return b
	}
	damaged := append([]byte(nil), good...)
	for i := 4096; i < len(damaged); i++ {
		damaged[i] ^= 0x5a
	}
	for name, content := range map[string][]byte{
		"empty":     {},
		"text":      []byte("hello"),
		"truncated": good[:5000],
		"damaged":   damaged,
		"foreign":   changed("DROP TABLE ip_addresses"),
		"newer":     changed("PRAGMA user_version = 99"),
		"trigger":   changed("CREATE TRIGGER x AFTER INSERT ON tags BEGIN DELETE FROM users; END"),
		"no admin":  changed("UPDATE users SET role = 'readonly'"),
		"broken ref": changed("PRAGMA foreign_keys = OFF",
			"INSERT INTO ip_addresses (subnet_id, ip) VALUES (999, '10.0.0.1')"),
	} {
		if body := upload(t, content); body["status"] != "error" {
			t.Errorf("%s backup = %v", name, body)
		}
	}
	if countQuery("SELECT COUNT(*) FROM subnets WHERE name = 'Keep'") != 1 || countQuery("SELECT COUNT(*) FROM users") != 1 {
		t.Error("a refused backup changed the live data")
	}
	if len(auth.Snapshot("")) == 0 {
		t.Error("a refused backup must not sign anybody out")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(db.Path), "*before-restore*")); len(left) != 0 {
		t.Errorf("useless safety copies: %v", left)
	}
	auth.RevokeAll()
}

func TestRestoreIsAdminOnly(t *testing.T) {
	openTestDB(t)
	viewer, _ := signIn(t, "viewer", "readonly")
	if body := viewer("restore_db", true); !strings.Contains(dump(body), "Unauthorized") {
		t.Errorf("restore_db for read-only = %v", body)
	}
}
