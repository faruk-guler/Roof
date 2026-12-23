package api

import (
	"strings"
	"testing"
)

func TestNetworkMap(t *testing.T) {
	openTestDB(t)
	mustExec(t, "INSERT INTO locations (id, name) VALUES (1, 'HQ')")
	mustExec(t, "INSERT INTO racks (id, location_id, name) VALUES (1, 1, 'R1')")
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name) VALUES (1, '10.0.0.0', 24, 'Office')")
	mustExec(t, "INSERT INTO ip_addresses (id, subnet_id, ip, status) VALUES (1, 1, '10.0.0.1', 'offline')")
	mustExec(t, "INSERT INTO devices (id, rack_id, name, type, ip_id, snmp_community) VALUES (1, 1, 'core', 'switch', 1, 'top-secret')")
	mustExec(t, "INSERT INTO devices (id, name, type) VALUES (2, 'srv', 'server')")
	mustExec(t, "INSERT INTO ports (id, device_id, name) VALUES (1, 1, 'Gi1'), (2, 2, 'eth0')")
	mustExec(t, "INSERT INTO links (port_a_id, port_b_id, cable_type) VALUES (1, 2, 'fiber')")

	viewer, _ := signIn(t, "viewer", "readonly")
	body := viewer("get_map", false)
	if strings.Contains(dump(body), "top-secret") {
		t.Error("the SNMP community is on the map")
	}
	core := body["devices"].([]any)[0].(map[string]any)
	link := body["links"].([]any)[0].(map[string]any)
	if core["name"] != "core" || dump(core["ip_down"]) != "1" || dump(core["location_id"]) != "1" || core["map_x"] != nil {
		t.Errorf("device = %v", core)
	}
	if dump(link["a"]) != "1" || dump(link["b"]) != "2" || link["a_port"] != "Gi1" || link["b_port"] != "eth0" {
		t.Errorf("link = %v", link)
	}
	if got := viewer("save_map", true); !strings.Contains(dump(got), "Unauthorized") {
		t.Errorf("a viewer moved devices: %v", got)
	}

	at := func(id, x, y any) map[string]any { return map[string]any{"id": id, "x": x, "y": y} }
	save := func(positions ...any) any {
		return run(t, saveMap, "save_map", map[string]any{"positions": positions})["status"]
	}
	if save(at(1.0, 10.4, -20.0), at(2.0, 300.0, 5.0), at(99.0, 1.0, 1.0)) != "success" {
		t.Error("positions were refused")
	}
	for _, bad := range [][]any{{}, {at(1.0, "x", 2.0)}, {at(1.0, 1e9, 2.0)}, {"x"}} {
		if save(bad...) != "error" {
			t.Errorf("accepted %v", bad)
		}
	}
	if countQuery("SELECT COUNT(*) FROM devices WHERE id = 1 AND map_x = 10 AND map_y = -20") != 1 {
		t.Error("position not stored")
	}
	if n := countQuery("SELECT COUNT(*) FROM events_log WHERE kind = 'audit'"); n != 0 {
		t.Errorf("%d audit rows for moving boxes", n)
	}
	run(t, saveMap, "save_map", map[string]any{"reset": true})
	if countQuery("SELECT COUNT(*) FROM devices WHERE map_x IS NOT NULL") != 0 || countQuery("SELECT COUNT(*) FROM events_log WHERE kind = 'audit'") != 1 {
		t.Error("reset must forget the positions and be audited")
	}
}
