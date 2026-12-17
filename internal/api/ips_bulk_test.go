package api

import (
	"net/http/httptest"
	"testing"

	"fantom/internal/db"
)

// bulkCtx builds a POST-style Ctx with an already decoded JSON body, the way
// Handler does for a real request.
func bulkCtx(action string, body map[string]any, role, username string) (*Ctx, *httptest.ResponseRecorder) {
	c, rec := newCtx(action, "", role, username)
	c.input = body
	c.inputParsed = true
	return c, rec
}

func TestBulkUpdateIPsChangesStatusAndReleases(t *testing.T) {
	openTestDB(t)
	id := seedStatsSubnet(t) // 10.0.0.1 active, 10.0.0.2 reserved
	rows, _ := db.Query("SELECT id FROM ip_addresses WHERE subnet_id = ? ORDER BY id ASC", id)
	if len(rows) != 2 {
		t.Fatalf("seed expected 2 addresses, got %d", len(rows))
	}
	first, second := db.Int(rows[0], "id"), db.Int(rows[1], "id")

	c, rec := bulkCtx("bulk_update_ips", map[string]any{
		"ids": []any{float64(first)}, "op": "reserved",
	}, "admin", "root")
	bulkUpdateIPs(c)
	body := decode(t, rec)
	if body["status"] != "success" || num(t, body, "affected") != 1 {
		t.Fatalf("status change = %v", body)
	}
	row, _ := db.QueryRow("SELECT status FROM ip_addresses WHERE id = ?", first)
	if db.Str(row, "status") != "reserved" {
		t.Errorf("status = %v, want reserved", row)
	}

	c, rec = bulkCtx("bulk_update_ips", map[string]any{
		"ids": []any{float64(first), float64(second)}, "op": "release",
	}, "admin", "root")
	bulkUpdateIPs(c)
	body = decode(t, rec)
	if body["status"] != "success" || num(t, body, "affected") != 2 {
		t.Fatalf("release = %v", body)
	}
	row, _ = db.QueryRow("SELECT COUNT(*) AS n FROM ip_addresses WHERE subnet_id = ?", id)
	if db.Int(row, "n") != 0 {
		t.Errorf("released rows survived: %v", row)
	}

	// The bulk call is audited like every other mutating action.
	row, _ = db.QueryRow("SELECT COUNT(*) AS n FROM events_log WHERE kind = 'audit' AND action = 'bulk_update_ips'")
	if db.Int(row, "n") != 2 {
		t.Errorf("expected 2 audit rows for bulk_update_ips, got %v", row)
	}
}

func TestBulkUpdateIPsRejectsBadInput(t *testing.T) {
	openTestDB(t)
	id := seedStatsSubnet(t)
	rows, _ := db.Query("SELECT id FROM ip_addresses WHERE subnet_id = ? ORDER BY id ASC", id)
	first := db.Int(rows[0], "id")

	cases := []struct {
		name string
		body map[string]any
	}{
		{"no selection", map[string]any{"ids": []any{}, "op": "release"}},
		{"missing ids", map[string]any{"op": "release"}},
		{"invalid op", map[string]any{"ids": []any{float64(first)}, "op": "drop table"}},
		{"empty op", map[string]any{"ids": []any{float64(first)}}},
	}
	for _, tc := range cases {
		c, rec := bulkCtx("bulk_update_ips", tc.body, "admin", "root")
		bulkUpdateIPs(c)
		if body := decode(t, rec); body["status"] != "error" {
			t.Errorf("%s: expected an error, got %v", tc.name, body)
		}
	}

	row, _ := db.QueryRow("SELECT COUNT(*) AS n FROM ip_addresses WHERE subnet_id = ?", id)
	if db.Int(row, "n") != 2 {
		t.Errorf("rejected calls must not touch data, %d rows left", db.Int(row, "n"))
	}
}
