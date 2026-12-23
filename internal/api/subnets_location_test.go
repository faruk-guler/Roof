package api

import (
	"testing"

	"fantom/internal/db"
)

// seedLocation inserts a location row directly; the topology view owns the
// save_location validation, this test only needs the row to exist.
func seedLocation(t *testing.T, name, locType string, parentID int) int {
	t.Helper()
	res, err := db.Exec("INSERT INTO locations (parent_id, name, type) VALUES (?, ?, ?)",
		nullableInt(parentID), name, locType)
	if err != nil {
		t.Fatalf("seed location: %v", err)
	}
	id, _ := res.LastInsertId()
	return int(id)
}

func TestSubnetLocationIsStoredAndReported(t *testing.T) {
	openTestDB(t)
	loc := seedLocation(t, "Istanbul DC", "site", 0)

	c, rec := bulkCtx("add_subnet", map[string]any{
		"subnet": "10.20.0.0", "mask": float64(29), "name": "Loc Subnet",
		"location_id": float64(loc),
	}, "admin", "root")
	addSubnet(c)
	if body := decode(t, rec); body["status"] != "success" {
		t.Fatalf("add_subnet with location = %v", body)
	}

	row, _ := db.QueryRow("SELECT id, location_id FROM subnets WHERE name = 'Loc Subnet'")
	if db.Int(row, "location_id") != loc {
		t.Fatalf("location_id = %v, want %d", row, loc)
	}

	// get_subnets joins the location name and reports offline counts for the
	// inventory status dot.
	db.Exec("INSERT INTO ip_addresses (subnet_id, ip, status) VALUES (?, '10.20.0.1', 'offline')", db.Int(row, "id"))
	c2, rec2 := newCtx("get_subnets", "", "admin", "root")
	getSubnets(c2)
	body := decode(t, rec2)
	list, _ := body["subnets"].([]any)
	if len(list) != 1 {
		t.Fatalf("expected 1 subnet, got %v", body)
	}
	s, _ := list[0].(map[string]any)
	if s["location_name"] != "Istanbul DC" {
		t.Errorf("location_name = %v, want Istanbul DC", s["location_name"])
	}
	if s["offline_ips"] != float64(1) {
		t.Errorf("offline_ips = %v, want 1", s["offline_ips"])
	}
}

func TestSubnetRejectsUnknownLocation(t *testing.T) {
	openTestDB(t)

	c, rec := bulkCtx("add_subnet", map[string]any{
		"subnet": "10.21.0.0", "mask": float64(29), "name": "Ghost Loc",
		"location_id": float64(9999),
	}, "admin", "root")
	addSubnet(c)
	if body := decode(t, rec); body["status"] != "error" {
		t.Fatalf("expected an error for a missing location, got %v", body)
	}
	row, _ := db.QueryRow("SELECT COUNT(*) AS n FROM subnets")
	if db.Int(row, "n") != 0 {
		t.Errorf("rejected insert still wrote a row: %v", row)
	}
}

func TestDeleteLocationUnassignsSubnets(t *testing.T) {
	openTestDB(t)
	parent := seedLocation(t, "Ankara", "site", 0)
	child := seedLocation(t, "Floor 2", "floor", parent)

	db.Exec("INSERT INTO subnets (subnet, mask, name, location_id) VALUES ('10.22.0.0', 29, 'Parent Loc', ?)", parent)
	db.Exec("INSERT INTO subnets (subnet, mask, name, location_id) VALUES ('10.22.1.0', 29, 'Child Loc', ?)", child)

	c, rec := bulkCtx("delete_location", map[string]any{"id": float64(parent)}, "admin", "root")
	deleteLocation(c)
	if body := decode(t, rec); body["status"] != "success" {
		t.Fatalf("delete_location = %v", body)
	}

	rows, _ := db.Query("SELECT name, location_id FROM subnets ORDER BY name ASC")
	if len(rows) != 2 {
		t.Fatalf("subnets must survive a location delete, got %d rows", len(rows))
	}
	for _, r := range rows {
		if r["location_id"] != nil {
			t.Errorf("%s still points at a deleted location: %v", db.Str(r, "name"), r["location_id"])
		}
	}
	row, _ := db.QueryRow("SELECT COUNT(*) AS n FROM locations")
	if db.Int(row, "n") != 0 {
		t.Errorf("child location did not cascade: %v", row)
	}
}
