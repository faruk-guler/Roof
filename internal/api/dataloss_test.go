package api

import (
	"database/sql"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"fantom/internal/auth"
	"fantom/internal/db"
)

func mustExec(t *testing.T, query string, args ...any) int {
	t.Helper()
	res, err := db.Exec(query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	id, _ := res.LastInsertId()
	return int(id)
}

func tagNames(t *testing.T, subnetID int) string {
	t.Helper()
	names := []string{}
	for _, tag := range subnetAllTags(subnetID) {
		names = append(names, db.Str(tag, "name"))
	}
	return strings.Join(names, ",")
}

func editCall(t *testing.T, fields map[string]any) map[string]any {
	t.Helper()
	c, rec := bulkCtx("edit_subnet", fields, "admin", "root")
	editSubnet(c)
	return decode(t, rec)
}

func TestEditSubnetKeepsOtherTags(t *testing.T) {
	openTestDB(t)
	t1 := mustExec(t, "INSERT INTO tags (name) VALUES ('T1')")
	t2 := mustExec(t, "INSERT INTO tags (name) VALUES ('T2')")
	t3 := mustExec(t, "INSERT INTO tags (name) VALUES ('T3')")
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name, tag_id) VALUES ('10.0.0.0', 24, 'A', ?)", t1)
	for _, id := range []int{t1, t2, t3} {
		mustExec(t, "INSERT INTO subnet_tags (subnet_id, tag_id) VALUES (?, ?)", sub, id)
	}
	base := map[string]any{"id": float64(sub), "subnet": "10.0.0.0", "mask": float64(24), "name": "A"}

	base["tag_id"], base["description"] = float64(t1), "only the text changed"
	if body := editCall(t, base); body["status"] != "success" {
		t.Fatalf("edit failed: %v", body)
	}
	if got := tagNames(t, sub); got != "T1,T2,T3" {
		t.Errorf("tags after a description edit = %s", got)
	}

	base["tag_id"] = "" // main tag removed: only T1 goes
	editCall(t, base)
	if got := tagNames(t, sub); got != "T2,T3" {
		t.Errorf("tags after removing the main tag = %s", got)
	}
}

func TestShrinkingSubnetAsksBeforeDeleting(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'A')")
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip) VALUES (?, '10.0.0.5')", sub)
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip) VALUES (?, '10.0.0.200')", sub)
	fields := map[string]any{"id": float64(sub), "subnet": "10.0.0.0", "mask": float64(25), "name": "A"}

	body := editCall(t, fields)
	if body["needs_confirm"] != true || body["remove_count"] != float64(1) {
		t.Fatalf("expected a confirmation request, got %v", body)
	}
	row, _ := db.QueryRow("SELECT mask FROM subnets WHERE id = ?", sub)
	if db.Int(row, "mask") != 24 || countQuery("SELECT COUNT(*) FROM ip_addresses") != 2 {
		t.Fatal("nothing may change before the confirmation")
	}

	fields["confirm_remove_ips"] = float64(1)
	if body := editCall(t, fields); body["status"] != "success" {
		t.Fatalf("confirmed edit failed: %v", body)
	}
	if n := countQuery("SELECT COUNT(*) FROM ip_addresses"); n != 1 {
		t.Errorf("%d addresses left, want 1", n)
	}
}

func TestRemovedTagStaysRemovedAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.sqlite")
	if err := db.Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close(); db.DB = nil })
	tag := mustExec(t, "INSERT INTO tags (name) VALUES ('T1')")
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name, tag_id) VALUES ('10.0.0.0', 24, 'A', ?)", tag)
	mustExec(t, "INSERT INTO subnet_tags (subnet_id, tag_id) VALUES (?, ?)", sub, tag)

	c, rec := bulkCtx("edit_tag", map[string]any{"id": float64(tag), "name": "T1", "subnet_ids": []any{}}, "admin", "root")
	editTag(c)
	if body := decode(t, rec); body["status"] != "success" {
		t.Fatalf("edit_tag: %v", body)
	}
	db.DB.Close()
	if err := db.Open(path); err != nil {
		t.Fatal(err)
	}
	if got := tagNames(t, sub); got != "" {
		t.Errorf("removed tag came back: %s", got)
	}
	if countQuery("SELECT COUNT(*) FROM subnets WHERE tag_id IS NOT NULL") != 0 {
		t.Error("the subnet still carries the tag as its main tag")
	}
}

func TestScanLockAndFreshRows(t *testing.T) {
	openTestDB(t)
	release, ok := TryScanLock(1)
	if !ok {
		t.Fatal("first scan must get the lock")
	}
	if _, ok := TryScanLock(1); ok {
		t.Error("second scan of the same subnet must be refused")
	}
	if other, ok := TryScanLock(2); !ok {
		t.Error("another subnet must not be blocked")
	} else {
		other()
	}
	release()
	if again, ok := TryScanLock(1); !ok {
		t.Error("the lock must be free after release")
	} else {
		again()
	}

	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'A')")
	err := db.Tx(func(tx *sql.Tx) error { _, err := ScanRows(tx, sub, "10.0.0.0", 25); return err })
	if err == nil {
		t.Error("results for a changed range must be refused")
	}
}

func TestLoginBoundsInputAndDefaults(t *testing.T) {
	openTestDB(t)
	login := func(addr, user, pass string) map[string]any {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api.php?action=login",
			strings.NewReader(`{"username":"`+user+`","password":"`+pass+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = addr + ":1234"
		Handler(rec, req)
		return decode(t, rec)
	}
	if body := login("192.0.2.50", "root", "root"); body["status"] != "success" {
		t.Errorf("a fresh database must accept root/root: %v", body)
	}
	login("192.0.2.51", strings.Repeat("a", 500000), "x")
	login("192.0.2.51", strings.Repeat("a", 3<<20), "x")
	row, _ := db.QueryRow("SELECT MAX(LENGTH(username)) AS n, COUNT(*) AS c FROM events_log WHERE action = 'login_failed'")
	if db.Int(row, "n") != maxUsernameLen || db.Int(row, "c") != 1 {
		t.Errorf("oversized usernames reached the log: %v", row)
	}
	if len(auth.Snapshot("")) != 1 {
		t.Error("failed sign-ins must not create sessions")
	}
}
