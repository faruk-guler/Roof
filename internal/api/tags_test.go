package api

import (
	"strings"
	"testing"

	"fantom/internal/db"
)

func TestTagsOnAddressesDevicesAndMonitors(t *testing.T) {
	quickMonitors(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'Office')")
	prod := mustExec(t, "INSERT INTO tags (name) VALUES ('prod')")
	test := mustExec(t, "INSERT INTO tags (name) VALUES ('prod-test')")
	mustExec(t, "INSERT INTO subnet_tags (subnet_id, tag_id) VALUES (?, ?)", sub, prod)
	ids := func(n ...int) []any {
		out := []any{}
		for _, v := range n {
			out = append(out, float64(v))
		}
		return out
	}

	ip := map[string]any{"subnet_id": sub, "ip": "10.0.0.5", "status": "reserved", "tag_ids": ids(prod, 999)}
	device := map[string]any{"name": "Switch", "type": "switch", "tag_ids": ids(prod)}
	monitor := map[string]any{"kind": "tcp", "target": "127.0.0.1:1", "name": "Port", "tag_ids": ids(prod)}
	saves := []struct {
		table, action string
		handler       func(*Ctx)
		body          map[string]any
	}{
		{"ip", "save_ip", saveIP, ip}, {"device", "save_device", saveDevice, device}, {"monitor", "save_monitor", saveMonitor, monitor},
	}
	count := func(kind string) int { return countQuery("SELECT COUNT(*) FROM " + kind + "_tags") }
	for _, s := range saves {
		if body := run(t, s.handler, s.action, s.body); body["status"] != "success" || count(s.table) != 1 {
			t.Fatalf("%s: %v, %d tags", s.action, body, count(s.table))
		}
		if msg, _ := lastAudit(t); !strings.Contains(msg, "prod") {
			t.Errorf("%s: audit without the tag: %s", s.action, msg)
		}
		// Edit: both tags, then a client that knows nothing about tags, then none.
		s.body["id"] = countQuery("SELECT MAX(" + s.table + "_id) FROM " + s.table + "_tags")
		s.body["tag_ids"] = ids(prod, test)
		run(t, s.handler, s.action, s.body)
		if count(s.table) != 2 {
			t.Errorf("%s: %d tags, want 2", s.action, count(s.table))
		}
		delete(s.body, "tag_ids")
		run(t, s.handler, s.action, s.body)
		if count(s.table) != 2 {
			t.Errorf("%s: a request without tags removed them", s.action)
		}
		s.body["tag_ids"] = ids()
		run(t, s.handler, s.action, s.body)
		if count(s.table) != 0 {
			t.Errorf("%s: tags were not removed", s.action)
		}
		s.body["tag_ids"] = ids(prod)
		run(t, s.handler, s.action, s.body)
	}

	// Every list returns them, and each page shows them.
	first := func(body map[string]any, key string) map[string]any {
		t.Helper()
		rows, _ := body[key].([]any)
		if len(rows) != 1 {
			t.Fatalf("%s = %v", key, body[key])
		}
		return rows[0].(map[string]any)
	}
	hasTag := func(row map[string]any, key string) {
		t.Helper()
		if tags, _ := row[key].([]any); len(tags) != 1 || tags[0].(map[string]any)["name"] != "prod" {
			t.Errorf("%s = %v", key, row[key])
		}
	}
	for _, query := range []string{"tag=prod", "q=prod"} {
		found := get(t, searchAction, query)
		hasTag(first(found, "subnets"), "all_tags")
		for _, key := range []string{"ips", "devices", "monitors"} {
			hasTag(first(found, key), "tags")
		}
	}
	if found := get(t, searchAction, "tag=pro"); len(found["ips"].([]any)) != 0 || len(found["devices"].([]any)) != 0 {
		t.Error("a tag must match exactly, not in part")
	}
	if strings.Contains(dump(get(t, searchAction, "q=Switch")), "snmp_community") {
		t.Error("search must not return SNMP communities")
	}
	hasTag(first(get(t, getMonitors, ""), "monitors"), "tags")
	hasTag(get(t, getDeviceDetail, "device_id=1")["device"].(map[string]any), "tags")
	row := get(t, getTags, "")["tags"].([]any)[0].(map[string]any)
	if row["ip_count"] != float64(1) || row["device_count"] != float64(1) || row["monitor_count"] != float64(1) {
		t.Errorf("counts = %v", row)
	}

	// Nothing is left behind by either side.
	mustExec(t, "DELETE FROM ip_addresses")
	if count("ip") != 0 {
		t.Error("a released address keeps its tags")
	}
	run(t, deleteTag, "delete_tag", map[string]any{"id": prod})
	if count("device")+count("monitor")+count("subnet") != 0 {
		t.Error("a deleted tag is still assigned")
	}
	if n := countQuery("SELECT COUNT(*) FROM devices") + countQuery("SELECT COUNT(*) FROM monitors"); n != 2 {
		t.Errorf("deleting a tag removed items: %d left", n)
	}
	if row, _ := db.QueryRow("SELECT * FROM subnets"); row == nil {
		t.Error("subnet is gone")
	}
}

func TestBulkTagging(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'Office')")
	a := mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, status) VALUES (?, '10.0.0.1', 'reserved')", sub)
	b := mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip) VALUES (?, '10.0.0.2')", sub)
	x := mustExec(t, "INSERT INTO tags (name) VALUES ('x')")
	y := mustExec(t, "INSERT INTO tags (name) VALUES ('y')")
	mustExec(t, "INSERT INTO ip_tags (ip_id, tag_id) VALUES (?, ?)", a, x)
	bulk := func(op string, tags ...any) string {
		t.Helper()
		body := run(t, bulkUpdateIPs, "bulk_update_ips", map[string]any{"ids": []any{float64(a), float64(b)}, "op": op, "tag_ids": tags})
		return body["status"].(string)
	}
	if bulk("tag", float64(y)) != "success" || tagsOf("ip", a) != "x y" || tagsOf("ip", b) != "y" {
		t.Errorf("adding must keep the other tags: %q, %q", tagsOf("ip", a), tagsOf("ip", b))
	}
	if msg, _ := lastAudit(t); !strings.Contains(msg, "tagged: y") || !strings.Contains(msg, "10.0.0.2") {
		t.Errorf("audit = %s", msg)
	}
	bulk("tag", float64(y)) // twice is harmless
	if bulk("untag", float64(y)) != "success" || tagsOf("ip", a) != "x" || tagsOf("ip", b) != "" {
		t.Errorf("removing: %q, %q", tagsOf("ip", a), tagsOf("ip", b))
	}
	if bulk("tag") != "error" || bulk("tag", float64(999)) != "error" {
		t.Error("no tag selected must be an error")
	}
	if countQuery("SELECT COUNT(*) FROM ip_addresses WHERE status = 'reserved'") != 1 {
		t.Error("tagging changed a status")
	}
}
