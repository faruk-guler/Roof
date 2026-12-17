package api

import (
	"net/http"
	"strconv"
	"testing"

	"fantom/internal/db"
)

// seedStatsSubnet creates a /29 with one active and one reserved address and
// returns its id. /29 -> 8 addresses minus network/broadcast = 6 usable.
func seedStatsSubnet(t *testing.T) int {
	t.Helper()
	if _, err := db.Exec("INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 29, 'lab')"); err != nil {
		t.Fatalf("seed subnet: %v", err)
	}
	row, _ := db.QueryRow("SELECT id FROM subnets WHERE subnet = '10.0.0.0'")
	id := db.Int(row, "id")
	db.Exec("INSERT INTO ip_addresses (subnet_id, ip, status) VALUES (?, '10.0.0.1', 'active')", id)
	db.Exec("INSERT INTO ip_addresses (subnet_id, ip, status) VALUES (?, '10.0.0.2', 'reserved')", id)
	return id
}

func statsRows(t *testing.T, id int) []map[string]any {
	t.Helper()
	rows, err := db.Query("SELECT ts, total, active, offline, reserved, free FROM subnet_stats WHERE subnet_id = ? ORDER BY id ASC", id)
	if err != nil {
		t.Fatalf("query subnet_stats: %v", err)
	}
	return rows
}

// backdate lifts the min-interval guard so a changed sample can be written
// immediately after the previous one.
func backdate(t *testing.T, id int) {
	t.Helper()
	db.Exec("UPDATE subnet_stats SET ts = datetime('now','localtime','-2 hours') WHERE subnet_id = ?", id)
}

func TestRecordSubnetStatsCountsAndDedupe(t *testing.T) {
	openTestDB(t)
	id := seedStatsSubnet(t)

	RecordSubnetStats(id)
	RecordSubnetStats(id) // unchanged counts must not add a row

	rows := statsRows(t, id)
	if len(rows) != 1 {
		t.Fatalf("expected 1 snapshot, got %d (%+v)", len(rows), rows)
	}
	if got := db.Int(rows[0], "total"); got != 6 {
		t.Errorf("total = %d, want 6 for a /29", got)
	}
	if db.Int(rows[0], "active") != 1 || db.Int(rows[0], "reserved") != 1 || db.Int(rows[0], "offline") != 0 {
		t.Errorf("unexpected status counts: %+v", rows[0])
	}
	if got := db.Int(rows[0], "free"); got != 4 {
		t.Errorf("free = %d, want 4", got)
	}

	// A real change is recorded once the min interval has passed.
	backdate(t, id)
	db.Exec("UPDATE ip_addresses SET status = 'offline' WHERE ip = '10.0.0.1'")
	RecordSubnetStats(id)

	rows = statsRows(t, id)
	if len(rows) != 2 {
		t.Fatalf("expected 2 snapshots after a status change, got %d", len(rows))
	}
	if db.Int(rows[1], "offline") != 1 || db.Int(rows[1], "active") != 0 {
		t.Errorf("second snapshot did not track the change: %+v", rows[1])
	}
}

func TestRecordSubnetStatsIgnoresUnknownSubnet(t *testing.T) {
	openTestDB(t)
	RecordSubnetStats(9999)
	if rows := statsRows(t, 9999); len(rows) != 0 {
		t.Errorf("snapshot written for a missing subnet: %+v", rows)
	}
}

func TestGetSubnetHistoryRangeAndCurrent(t *testing.T) {
	openTestDB(t)
	id := seedStatsSubnet(t)
	RecordSubnetStats(id)
	backdate(t, id)
	db.Exec("UPDATE ip_addresses SET status = 'offline' WHERE ip = '10.0.0.1'")
	RecordSubnetStats(id)
	// One sample outside the requested window.
	db.Exec("UPDATE subnet_stats SET ts = datetime('now','localtime','-40 hours') WHERE id = (SELECT MIN(id) FROM subnet_stats)")
	db.Exec("UPDATE settings SET last_scan_time = '2026-12-17 00:00:00'")

	c, rec := newCtx("get_subnet_history", "&subnet_id="+strconv.Itoa(id)+"&hours=24", "readonly", "guest")
	getSubnetHistory(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := decode(t, rec)
	if body["status"] != "success" {
		t.Fatalf("body = %v", body)
	}
	hist, _ := body["history"].([]any)
	if len(hist) != 1 {
		t.Errorf("history = %d samples, want 1 inside the 24h window (%v)", len(hist), body)
	}
	cur, ok := body["current"].(map[string]any)
	if !ok {
		t.Fatalf("current missing or wrong type: %v", body["current"])
	}
	// Live counts, not the stored sample: the /29 has 1 offline + 1 reserved now.
	if num(t, cur, "total") != 6 || num(t, cur, "offline") != 1 || num(t, cur, "reserved") != 1 || num(t, cur, "free") != 4 {
		t.Errorf("unexpected current counts: %v", cur)
	}
	if body["last_scan"] != "2026-12-17 00:00:00" {
		t.Errorf("last_scan = %v", body["last_scan"])
	}

	// hours is clamped to the 30-day retention window.
	c, rec = newCtx("get_subnet_history", "&subnet_id="+strconv.Itoa(id)+"&hours=9999", "readonly", "guest")
	getSubnetHistory(c)
	if body := decode(t, rec); int(num(t, body, "hours")) != 720 {
		t.Errorf("hours = %v, want 720", body["hours"])
	}

	// Missing/invalid subnet id is rejected.
	c, rec = newCtx("get_subnet_history", "", "readonly", "guest")
	getSubnetHistory(c)
	if body := decode(t, rec); body["status"] != "error" {
		t.Errorf("no subnet_id: body = %v", body)
	}
	c, rec = newCtx("get_subnet_history", "&subnet_id=4242", "readonly", "guest")
	getSubnetHistory(c)
	if body := decode(t, rec); body["status"] != "error" {
		t.Errorf("unknown subnet: body = %v", body)
	}
}

func TestPruneSubnetStatsKeepsNewest(t *testing.T) {
	openTestDB(t)
	id := seedStatsSubnet(t)
	RecordSubnetStats(id)
	db.Exec("UPDATE subnet_stats SET ts = datetime('now','localtime','-40 days')")

	db.PruneSubnetStats()

	if rows := statsRows(t, id); len(rows) != 0 {
		t.Errorf("samples older than the retention window survived: %+v", rows)
	}
}

// num reads a JSON number that may have arrived as float64 or as a PDO-style
// string (db.Query returns every column as a string).
func num(t *testing.T, m map[string]any, key string) float64 {
	t.Helper()
	switch v := m[key].(type) {
	case float64:
		return v
	case string:
		var f float64
		for _, ch := range v {
			if ch < '0' || ch > '9' {
				t.Fatalf("num(%q) = %q, not numeric", key, v)
			}
			f = f*10 + float64(ch-'0')
		}
		return f
	default:
		t.Fatalf("num(%q) has unexpected type %T", key, m[key])
	}
	return 0 // unreachable: t.Fatalf above stops the test
}
