package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"fantom/internal/auth"
	"fantom/internal/db"
)

// openTestDB runs the real migrate() against a throwaway SQLite file so the
// tests exercise the same schema production uses. The handle must be closed,
// otherwise Windows keeps the file locked and t.TempDir() cleanup fails.
func openTestDB(t *testing.T) {
	t.Helper()
	if err := db.Open(filepath.Join(t.TempDir(), "test.sqlite")); err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() {
		if db.DB != nil {
			db.DB.Close()
			db.DB = nil
		}
	})
}

func TestEventsLogSchemaAndLogEvent(t *testing.T) {
	openTestDB(t)

	LogEvent("task", "auto_scan", "info", "", 0, 0, "Automatic scan started for 2 subnet(s)")
	LogEvent("alarm", "ip_status", "warn", "", 7, 0, "10.0.0.5 is now offline")
	LogEvent("audit", "save_ip", "info", "root", 0, 0, "IP saved")

	rows, err := db.Query("SELECT ts, kind, action, severity, username, subnet_id, message FROM events_log ORDER BY id ASC")
	if err != nil {
		t.Fatalf("query events_log: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows, got %d", len(rows))
	}
	if db.Str(rows[0], "kind") != "task" || db.Str(rows[1], "severity") != "warn" {
		t.Errorf("unexpected row content: %+v", rows)
	}
	if db.Int(rows[1], "subnet_id") != 7 {
		t.Errorf("subnet_id not stored: %+v", rows[1])
	}
	if rows[0]["username"] != nil {
		t.Errorf("empty username should be stored as NULL, got %v", rows[0]["username"])
	}
	if db.Str(rows[2], "username") != "root" {
		t.Errorf("username not stored: %+v", rows[2])
	}
	if db.Str(rows[0], "ts") == "" {
		t.Error("ts default (datetime localtime) did not populate")
	}
}

func TestPruneEventsLogKeepsNewestRows(t *testing.T) {
	openTestDB(t)
	for i := 0; i < 12; i++ {
		LogEvent("audit", "save_ip", "info", "root", 0, 0, "row")
	}
	db.Exec("UPDATE events_log SET ts = datetime('now','localtime','-40 days') WHERE id <= 2")

	db.PruneEventsLog()

	row, _ := db.QueryRow("SELECT COUNT(*) AS n FROM events_log")
	if n := db.Int(row, "n"); n != 10 {
		t.Errorf("expected 10 rows after pruning the 2 old ones, got %d", n)
	}
	row, _ = db.QueryRow("SELECT COUNT(*) AS n FROM events_log WHERE id <= 2")
	if db.Int(row, "n") != 0 {
		t.Error("rows older than the retention window were not removed")
	}
}

// newCtx builds a Ctx the way Handler does, with an already-authenticated session.
func newCtx(action, query string, role, username string) (*Ctx, *httptest.ResponseRecorder) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api.php?action="+action+query, nil)
	return &Ctx{W: rec, R: req, Action: action, Sess: &auth.Session{Role: role, Username: username, CSRF: "tok"}}, rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON response: %v (%s)", err, rec.Body.String())
	}
	return out
}

func TestGetEventsFiltersAndPagination(t *testing.T) {
	openTestDB(t)
	LogEvent("alarm", "ip_status", "warn", "", 7, 0, "10.0.0.5 is now offline")
	LogEvent("alarm", "ip_status", "info", "", 9, 0, "10.1.0.5 is now active")
	LogEvent("audit", "save_ip", "info", "root", 0, 0, "IP saved")
	LogEvent("task", "auto_scan", "info", "", 0, 0, "Automatic scan finished")

	c, rec := newCtx("get_events", "&subnet_id=7", "readonly", "guest")
	getEvents(c)
	body := decode(t, rec)
	if body["status"] != "success" {
		t.Fatalf("expected success, got %v", body)
	}
	evs, _ := body["events"].([]any)
	if len(evs) != 1 {
		all, _ := db.Query("SELECT id, kind, subnet_id FROM events_log")
		t.Fatalf("subnet_id filter returned %d events, want 1 (body=%v, table=%+v)", len(evs), body, all)
	}
	if float64(body["total"].(float64)) != 1 {
		t.Errorf("total = %v, want 1", body["total"])
	}

	c, rec = newCtx("get_events", "&kind=alarm&limit=1", "readonly", "guest")
	getEvents(c)
	body = decode(t, rec)
	if evs, _ := body["events"].([]any); len(evs) != 1 {
		t.Errorf("limit=1 returned %d events", len(evs))
	}
	if float64(body["total"].(float64)) != 2 {
		t.Errorf("kind=alarm total = %v, want 2", body["total"])
	}

	// "action" carries the API route name, so the event filter is "ev_action".
	c, rec = newCtx("get_events", "&ev_action=save_ip", "readonly", "guest")
	getEvents(c)
	body = decode(t, rec)
	if evs, _ := body["events"].([]any); len(evs) != 1 {
		t.Errorf("ev_action=save_ip returned %d events, want 1 (body=%v)", len(evs), body)
	}

	// The audit trail is the same list restricted to one kind.
	c, rec = newCtx("get_events", "&kind=audit", "admin", "root")
	getEvents(c)
	body = decode(t, rec)
	evs, _ = body["events"].([]any)
	if len(evs) != 1 {
		t.Fatalf("kind=audit returned %d events, want 1", len(evs))
	}
	first := evs[0].(map[string]any)
	if first["action"] != "save_ip" || first["username"] != "root" {
		t.Errorf("unexpected audit row: %+v", first)
	}
}

func TestRecordAuditOnlyLogsMutatingCalls(t *testing.T) {
	openTestDB(t)

	c, _ := newCtx("save_ip", "", "admin", "root")
	c.Respond("success", "IP saved", nil)
	c, _ = newCtx("get_ips", "", "admin", "root")
	c.Respond("success", "Loaded", nil)
	c, _ = newCtx("delete_subnet", "", "admin", "root")
	c.Respond("error", "Subnet not found", nil)
	c, _ = newCtx("change_password", "", "readonly", "guest")
	c.Respond("success", "Password changed", nil)

	row, _ := db.QueryRow("SELECT COUNT(*) AS n FROM events_log")
	if n := db.Int(row, "n"); n != 2 {
		t.Fatalf("expected 2 audit rows (save_ip + change_password), got %d", n)
	}
	rows, _ := db.Query("SELECT action FROM events_log ORDER BY id ASC")
	if db.Str(rows[0], "action") != "save_ip" || db.Str(rows[1], "action") != "change_password" {
		t.Errorf("unexpected audited actions: %+v", rows)
	}
}

func TestSessionsAreAdminOnly(t *testing.T) {
	openTestDB(t)

	c, rec := newCtx("get_sessions", "", "readonly", "guest")
	getSessions(c)
	if rec.Code != http.StatusForbidden {
		t.Errorf("readonly get_sessions: status = %d, want 403", rec.Code)
	}
	if body := decode(t, rec); body["status"] != "error" {
		t.Errorf("readonly get_sessions body = %v", body)
	}

	c, rec = newCtx("get_sessions", "", "admin", "root")
	getSessions(c)
	if rec.Code != http.StatusOK {
		t.Errorf("admin get_sessions: status = %d, want 200", rec.Code)
	}
	body := decode(t, rec)
	if _, ok := body["sessions"]; !ok {
		t.Errorf("admin get_sessions missing sessions field: %v", body)
	}

	c, rec = newCtx("revoke_session", "", "readonly", "guest")
	c.input = map[string]any{"id": "abcd1234"}
	c.inputParsed = true
	revokeSession(c)
	if rec.Code != http.StatusForbidden {
		t.Errorf("readonly revoke_session: status = %d, want 403", rec.Code)
	}
}

func TestClearEventsPurgesHistory(t *testing.T) {
	openTestDB(t)
	LogEvent("alarm", "ip_status", "warn", "", 7, 0, "offline")
	LogEvent("audit", "save_ip", "info", "root", 0, 0, "IP saved")

	c, rec := newCtx("clear_events", "", "admin", "root")
	c.input = map[string]any{"kind": "alarm"}
	c.inputParsed = true
	clearEvents(c)
	if body := decode(t, rec); body["status"] != "success" {
		t.Fatalf("clear_events = %v", body)
	}

	row, _ := db.QueryRow("SELECT COUNT(*) AS n FROM events_log WHERE kind = 'alarm'")
	if db.Int(row, "n") != 0 {
		t.Error("alarm rows were not purged")
	}
	// The purge is itself audited by Respond, so the audit row count grows to 2.
	row, _ = db.QueryRow("SELECT COUNT(*) AS n FROM events_log WHERE kind = 'audit'")
	if db.Int(row, "n") != 2 {
		t.Errorf("expected the purge to be audited (2 audit rows), got %d", db.Int(row, "n"))
	}
}
