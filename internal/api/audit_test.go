package api

import (
	"fmt"
	"strings"
	"testing"

	"fantom/internal/db"
)

func lastAudit(t *testing.T) (message string, subnetID int) {
	t.Helper()
	row, _ := db.QueryRow("SELECT message, subnet_id FROM events_log WHERE kind = 'audit' ORDER BY id DESC LIMIT 1")
	return db.Str(row, "message"), db.Int(row, "subnet_id")
}

func run(t *testing.T, h func(*Ctx), action string, body map[string]any) map[string]any {
	t.Helper()
	c, rec := bulkCtx(action, body, "admin", "root")
	h(c)
	return decode(t, rec)
}

func TestAuditNamesTheObjectAndTheChange(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'Office')")
	expect := func(parts ...string) {
		t.Helper()
		msg, _ := lastAudit(t)
		for _, p := range parts {
			if !strings.Contains(msg, p) {
				t.Errorf("audit %q does not mention %q", msg, p)
			}
		}
	}

	run(t, saveIP, "save_ip", map[string]any{"subnet_id": float64(sub), "ip": "10.0.0.5", "status": "active", "hostname": "srv1"})
	expect("10.0.0.5 in Office (10.0.0.0/24)", "hostname: - → srv1")
	if _, id := lastAudit(t); id != sub {
		t.Errorf("audit row is not filed under the subnet: %d", id)
	}
	id := countQuery("SELECT id FROM ip_addresses")

	// The text says .77 but the record is .5: the trail must name the record.
	run(t, saveIP, "save_ip", map[string]any{"id": float64(id), "subnet_id": float64(sub), "ip": "10.0.0.77", "status": "reserved", "hostname": "srv1"})
	expect("10.0.0.5 in Office", "status: active → reserved")
	if msg, _ := lastAudit(t); strings.Contains(msg, "hostname") || strings.Contains(msg, "10.0.0.77") {
		t.Errorf("unexpected detail: %s", msg)
	}

	run(t, bulkUpdateIPs, "bulk_update_ips", map[string]any{"ids": []any{float64(id)}, "op": "release"})
	expect("10.0.0.5")
	run(t, editSubnet, "edit_subnet", map[string]any{"id": float64(sub), "subnet": "10.0.0.0", "mask": float64(25), "name": "HQ"})
	expect("range: 10.0.0.0/24 → 10.0.0.0/25", "name: Office → HQ")
	run(t, addTag, "add_tag", map[string]any{"name": "Prod", "subnet_ids": []any{float64(sub)}})
	expect("Prod", "HQ")
	run(t, saveSettings, "save_settings", map[string]any{"scan_interval": float64(30), "snmp_community": "very-secret"})
	expect("scan interval: 15 → 30", "SNMP community changed")
	if msg, _ := lastAudit(t); strings.Contains(msg, "very-secret") {
		t.Error("the SNMP community leaked into the audit trail")
	}
	run(t, addUser, "add_user", map[string]any{"username": "ali", "password": "parola-1", "role": "readonly"})
	expect("ali", "role: readonly")
	run(t, deleteSubnet, "delete_subnet", map[string]any{"id": float64(sub)})
	expect("HQ (10.0.0.0/25)")
}

func TestAuditDetailIsBounded(t *testing.T) {
	c := &Ctx{}
	c.Audit(0, strings.Repeat("ş", 5000))
	if n := len([]rune(c.auditDetail)); n != maxAuditDetail+1 {
		t.Errorf("detail has %d characters", n)
	}
}

// Reporting success for work that was not done would also write a false trail.
func TestMissingObjectsAreErrorsAndNotAudited(t *testing.T) {
	openTestDB(t)
	dev := mustExec(t, "INSERT INTO devices (name) VALUES ('SW')")
	missing := map[string]any{"id": float64(999), "name": "x", "location_id": float64(1), "device_id": float64(dev)}
	mustExec(t, "INSERT INTO locations (id, name) VALUES (1, 'L')")
	for action, h := range map[string]func(*Ctx){
		"delete_subnet": deleteSubnet, "delete_tag": deleteTag, "edit_tag": editTag,
		"save_location": saveLocation, "delete_location": deleteLocation,
		"save_rack": saveRack, "delete_rack": deleteRack,
		"save_device": saveDevice, "delete_device": deleteDevice,
		"save_port": savePort, "delete_port": deletePort, "delete_link": deleteLink,
	} {
		if body := run(t, h, action, missing); body["status"] != "error" {
			t.Errorf("%s of a missing object = %v", action, body)
		}
	}
	for action, h := range map[string]func(*Ctx){"save_device": saveDevice, "move_device": moveDevice} {
		if body := run(t, h, action, map[string]any{"id": float64(dev), "name": "NEW", "rack_id": float64(999)}); body["status"] != "error" {
			t.Errorf("%s into a missing rack = %v", action, body)
		}
	}
	if n := countQuery("SELECT COUNT(*) FROM events_log"); n != 0 {
		t.Errorf("%d audit rows for failed actions", n)
	}
}

func TestResetErasesTheInventoryButKeepsAccounts(t *testing.T) {
	openTestDB(t)
	mustExec(t, "INSERT INTO locations (id, name) VALUES (1, 'L')")
	mustExec(t, "INSERT INTO locations (id, name, parent_id) VALUES (2, 'Room', 1)")
	mustExec(t, "INSERT INTO racks (id, location_id, name) VALUES (1, 2, 'R')")
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name) VALUES (1, '10.0.0.0', 16, 'P')")
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name, parent_id) VALUES (2, '10.0.1.0', 24, 'C', 1)")
	mustExec(t, "INSERT INTO ip_addresses (id, subnet_id, ip) VALUES (1, 2, '10.0.1.1')")
	mustExec(t, "INSERT INTO tags (id, name) VALUES (1, 'T')")
	mustExec(t, "INSERT INTO monitors (name, target) VALUES ('W', 'https://example.com')")
	mustExec(t, "INSERT INTO domains (name) VALUES ('example.com')")
	mustExec(t, "INSERT INTO subnet_tags VALUES (2, 1)")
	for i := 1; i <= 2; i++ {
		mustExec(t, "INSERT INTO devices (id, rack_id, name, ip_id) VALUES (?, 1, ?, 1)", i, fmt.Sprint("D", i))
		mustExec(t, "INSERT INTO ports (id, device_id, name) VALUES (?, ?, '1')", i, i)
	}
	mustExec(t, "INSERT INTO links (port_a_id, port_b_id) VALUES (1, 2)")
	mustExec(t, "INSERT INTO interfaces (device_id, name, if_index, state) VALUES (1, 'Gi1', 1, 'up')")
	mustExec(t, "UPDATE settings SET scan_interval = 30")
	LogEvent("alarm", "x", "info", "", 0, 0, "old event")

	if body := run(t, resetDB, "reset_db", map[string]any{}); body["status"] != "success" {
		t.Fatalf("reset_db = %v", body)
	}
	for _, table := range []string{"links", "ports", "interfaces", "devices", "racks", "ip_addresses", "subnet_tags", "subnets", "tags", "locations", "monitors", "domains", "ip_tags", "device_tags", "monitor_tags"} {
		if n := countQuery("SELECT COUNT(*) FROM " + table); n != 0 {
			t.Errorf("%s still has %d rows", table, n)
		}
	}
	if n := countQuery("SELECT COUNT(*) FROM events_log"); n != 1 {
		t.Errorf("events_log has %d rows, want only the reset itself", n)
	}
	if countQuery("SELECT COUNT(*) FROM users") != 1 || countQuery("SELECT scan_interval FROM settings") != 30 {
		t.Error("accounts and settings must survive a reset")
	}
}

func TestSubnetPaneReceivesTags(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 29, 'A')")
	tag := mustExec(t, "INSERT INTO tags (name, color) VALUES ('Prod', '#112233')")
	mustExec(t, "INSERT INTO subnet_tags VALUES (?, ?)", sub, tag)
	c, rec := newCtx("get_ips", fmt.Sprintf("&subnet_id=%d", sub), "readonly", "viewer")
	getIPs(c)
	subnet, _ := decode(t, rec)["subnet"].(map[string]any)
	if !strings.Contains(dump(subnet["all_tags"]), "Prod") {
		t.Errorf("subnet = %v", subnet)
	}
}
