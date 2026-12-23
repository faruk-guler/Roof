package api

import (
	"context"
	"testing"

	"fantom/internal/db"
)

func theRow(t *testing.T) map[string]any {
	t.Helper()
	row, err := db.QueryRow("SELECT *, " + downSQL + " AS down FROM ip_addresses")
	if err != nil || row == nil {
		t.Fatalf("row: %v %v", row, err)
	}
	return row
}

func TestReservedAddressShowsWhetherItAnswers(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'A')")
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, status) VALUES (?, '10.0.0.5', 'reserved')", sub)
	step := func(name string, up bool, down string, alarm int) {
		t.Helper()
		before := alarms()
		recordProbe(theRow(t), up)
		row := theRow(t)
		if db.Str(row, "status") != "reserved" || db.Str(row, "down") != down || alarms()-before != alarm {
			t.Errorf("%s: status %v, down %v, %d alarm(s)", name, row["status"], row["down"], alarms()-before)
		}
	}
	step("waiting for its device", false, "0", 0)
	step("first seen", true, "0", 0)
	step("still there", true, "0", 0)
	step("went down", false, "1", 1)
	step("still down", false, "1", 0)
	step("came back", true, "0", 1)

	recordProbe(theRow(t), false)
	list, _ := get(t, getSubnets, "")["subnets"].([]any)
	if n := list[0].(map[string]any)["offline_ips"]; n != float64(1) {
		t.Errorf("the overview must count it as offline, got %v", n)
	}
	if n := get(t, getStats, "")["ips_offline"]; n != float64(1) {
		t.Errorf("stats: ips_offline = %v", n)
	}
}

func TestWatchedAddressIsChecked(t *testing.T) {
	openTestDB(t)
	old := watchRetryDelay
	watchRetryDelay = 0
	defer func() { watchRetryDelay = old }()
	mustExec(t, "UPDATE settings SET ports_to_scan = '1'")
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('127.0.0.0', 24, 'LO')")
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, status, watch) VALUES (?, '127.0.0.1', 'offline', 1)", sub)
	CheckWatched(context.Background())
	if row := theRow(t); db.Str(row, "status") != "active" || db.Str(row, "last_seen") == "" {
		t.Errorf("answering host: %v", row)
	}

	// 0.0.0.0/8 is never routed, so nothing answers.
	mustExec(t, "UPDATE ip_addresses SET ip = '0.0.0.9'")
	mustExec(t, "DELETE FROM events_log")
	CheckWatched(context.Background())
	if row := theRow(t); db.Str(row, "status") != "offline" {
		t.Errorf("silent host: %v", row)
	}
	if countQuery("SELECT COUNT(*) FROM events_log WHERE severity = 'error'") != 1 {
		t.Error("a watched address going down must be an error event")
	}

	mustExec(t, "UPDATE ip_addresses SET ip = '127.0.0.1', watch = 0")
	CheckWatched(context.Background())
	if db.Str(theRow(t), "status") != "offline" {
		t.Error("an address that is not watched was probed")
	}
}

func TestWatchIsSavedAndKept(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'A')")
	body := map[string]any{"subnet_id": float64(sub), "ip": "10.0.0.5", "watch": true}
	run(t, saveIP, "save_ip", body)
	delete(body, "watch")
	body["hostname"] = "router"
	run(t, saveIP, "save_ip", body)
	if db.Str(theRow(t), "watch") != "1" {
		t.Error("an edit without the option switched watching off")
	}
	body["watch"] = false
	run(t, saveIP, "save_ip", body)
	if db.Str(theRow(t), "watch") != "0" {
		t.Error("watching was not switched off")
	}
}
