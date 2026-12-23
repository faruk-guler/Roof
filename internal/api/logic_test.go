package api

import (
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"fantom/internal/db"
	"fantom/internal/netutil"
)

func alarms() int { return countQuery("SELECT COUNT(*) FROM events_log WHERE kind = 'alarm'") }

func get(t *testing.T, h func(*Ctx), query string) map[string]any {
	t.Helper()
	c, rec := newCtx("x", "&"+query, "admin", "root")
	h(c)
	return decode(t, rec)
}

func TestOnlyStatusChangesRaiseAlarms(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'A')")
	body := map[string]any{"subnet_id": float64(sub), "ip": "10.0.0.5", "status": "active"}
	run(t, saveIP, "save_ip", body)
	first := alarms()
	body["hostname"] = "renamed"
	run(t, saveIP, "save_ip", body)
	row, _ := db.QueryRow("SELECT * FROM ip_addresses")
	recordProbe(row, true)
	if alarms() != first {
		t.Error("an unchanged status raised an alarm")
	}
	recordProbe(row, false)
	if alarms() != first+1 {
		t.Error("a real change must raise one alarm")
	}
}

func TestLastSeenKeepsItsFormatAndIsRepaired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.sqlite")
	if err := db.Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.DB.Close(); db.DB = nil })
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'A')")
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, last_seen) VALUES (?, '10.0.0.1', '2026-01-02T03:04:05Z')", sub)
	mustExec(t, "PRAGMA user_version = 1")
	db.DB.Close()
	if err := db.Open(path); err != nil {
		t.Fatal(err)
	}
	row, _ := db.QueryRow("SELECT last_seen, CAST(last_seen AS TEXT) AS raw FROM ip_addresses")
	if db.Str(row, "last_seen") != "2026-01-02 03:04:05" || db.Str(row, "raw") != "2026-01-02 03:04:05" {
		t.Errorf("last_seen = %v", row)
	}
}

func TestNetworkAddressIsRefusedButOldRecordsStayVisible(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 29, 'A')")
	for _, ip := range []string{"10.0.0.0", "10.0.0.7", "::ffff:10.0.0.1"} {
		if body := run(t, saveIP, "save_ip", map[string]any{"subnet_id": float64(sub), "ip": ip}); body["status"] != "error" {
			t.Errorf("%s was accepted", ip)
		}
	}
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip) VALUES (?, '10.0.0.0')", sub)
	list, _ := get(t, getIPs, fmt.Sprintf("subnet_id=%d", sub))["ips"].([]any)
	if len(list) != 7 {
		t.Errorf("%d rows, want 6 hosts and the old record", len(list))
	}
}

func TestSameRangeIsAllowedOncePerVRF(t *testing.T) {
	openTestDB(t)
	addNet := func(mask int, name, vrf string) string {
		s, _ := run(t, addSubnet, "add_subnet", map[string]any{"subnet": "10.0.0.0", "mask": float64(mask), "name": name, "vrf": vrf})["status"].(string)
		return s
	}
	if addNet(24, "global", "") != "success" || addNet(24, "b", "Customer-B") != "success" {
		t.Fatal("the same range must be allowed in another VRF")
	}
	if addNet(24, "b2", "customer-b") != "error" || addNet(25, "b3", "Customer-B") != "error" {
		t.Error("overlaps inside one VRF must still be refused")
	}
	if addNet(16, "wide", "") != "success" {
		t.Fatal("wide subnet")
	}
	if countQuery("SELECT COUNT(*) FROM subnets WHERE name = 'b' AND parent_id IS NOT NULL") != 0 ||
		countQuery("SELECT COUNT(*) FROM subnets WHERE name = 'global' AND parent_id IS NOT NULL") != 1 {
		t.Error("only the subnet of the same VRF may move under the new one")
	}
	global, _ := db.QueryRow("SELECT * FROM subnets WHERE name = 'global'")
	custB, _ := db.QueryRow("SELECT * FROM subnets WHERE name = 'b'")
	if AmbiguousVRF(global) || !AmbiguousVRF(custB) {
		t.Error("the poller must scan the global one and skip the other")
	}
}

func TestParentScanLeavesChildAddressesToTheChild(t *testing.T) {
	openTestDB(t)
	parent := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 23, 'P')")
	mustExec(t, "INSERT INTO subnets (subnet, mask, name, parent_id) VALUES ('10.0.0.0', 24, 'C', ?)", parent)
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip) VALUES (?, '10.0.0.9')", parent) // recorded by an earlier release
	ips := ScanRange(parent, "10.0.0.0", 23)
	if len(ips) != 256 || ips[0] != "10.0.0.9" || ips[1] != "10.0.1.0" {
		t.Errorf("%d addresses, first %v", len(ips), ips[:2])
	}
}

func TestRealHostnamesAreNotJunk(t *testing.T) {
	for _, name := range []string{"debian-web01", "test-server", "nginx1", "latest"} {
		if junkHostname.MatchString(name) {
			t.Errorf("%s would be erased by a scan", name)
		}
	}
	for _, title := range []string{"Apache2 Debian Default Page", "Welcome to nginx!"} {
		if !junkHostname.MatchString(title) {
			t.Errorf("%q is a page title", title)
		}
	}
}

func TestSettingsAndPasswordsAreValidated(t *testing.T) {
	openTestDB(t)
	for _, v := range []any{float64(-5), float64(999999), "abc"} {
		if body := run(t, saveSettings, "save_settings", map[string]any{"scan_interval": v}); body["status"] != "error" {
			t.Errorf("interval %v was accepted", v)
		}
	}
	if countQuery("SELECT scan_interval FROM settings") != 15 || countQuery("SELECT lldp_auto FROM settings") != 0 {
		t.Error("new installs start with 15 minutes and manual cabling")
	}
	body := run(t, addUser, "add_user", map[string]any{"username": "ali", "password": strings.Repeat("ş", 40), "role": "readonly"})
	if msg, _ := body["message"].(string); !strings.Contains(msg, "72") {
		t.Errorf("long password: %v", body)
	}
}

func TestLogoutNeedsPost(t *testing.T) {
	openTestDB(t)
	call, cookie := signIn(t, "viewer", "readonly")
	if body := call("logout", false); body["status"] != "error" {
		t.Errorf("GET logout = %v", body)
	}
	req := httptest.NewRequest("POST", "/api.php?action=logout", nil)
	req.AddCookie(cookie)
	Handler(httptest.NewRecorder(), req)
	if body := call("get_stats", false); body["status"] != "error" {
		t.Error("POST logout did not end the session")
	}
}

func TestDeletingKeepsTheRestConsistent(t *testing.T) {
	openTestDB(t)
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name) VALUES (1, '10.0.0.0', 8, 'top')")
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name, parent_id) VALUES (2, '10.0.0.0', 16, 'middle', 1)")
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name, parent_id) VALUES (3, '10.0.0.0', 24, 'leaf', 2)")
	run(t, deleteSubnet, "delete_subnet", map[string]any{"id": float64(2)})
	if countQuery("SELECT parent_id FROM subnets WHERE id = 3") != 1 || countQuery("SELECT COUNT(*) FROM subnets") != 2 {
		t.Error("the child must move under the remaining master subnet")
	}
	run(t, deleteSubnet, "delete_subnet", map[string]any{"id": float64(1)})
	if countQuery("SELECT COUNT(*) FROM subnets WHERE id = 3 AND parent_id IS NULL") != 1 {
		t.Error("the child of a root subnet becomes a root")
	}

	mustExec(t, "INSERT INTO locations (id, name) VALUES (1, 'site')")
	mustExec(t, "INSERT INTO locations (id, name, parent_id) VALUES (2, 'room', 1)")
	mustExec(t, "INSERT INTO racks (id, location_id, name) VALUES (1, 2, 'R')")
	mustExec(t, "INSERT INTO devices (rack_id, name, u_start) VALUES (1, 'SW', 7)")
	run(t, deleteLocation, "delete_location", map[string]any{"id": float64(1)})
	if countQuery("SELECT COUNT(*) FROM devices WHERE rack_id IS NULL AND u_start IS NULL") != 1 || countQuery("SELECT COUNT(*) FROM racks") != 0 {
		t.Error("the device must stay, without its old rack position")
	}
}

func TestSearchTreatsSpecialCharactersLiterally(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'A')")
	for i, d := range []string{`DOMAIN\user`, "100%", "a_b"} {
		mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, description) VALUES (?, ?, ?)", sub, fmt.Sprintf("10.0.0.%d", i+1), d)
	}
	for q, want := range map[string]int{`N%5Cu`: 1, "%5C": 1, "%25": 1, "_": 1} {
		if ips, _ := get(t, searchAction, "q="+q)["ips"].([]any); len(ips) != want {
			t.Errorf("search %q found %d, want %d", q, len(ips), want)
		}
	}
}

func TestNowMatchesTheStoredFormat(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'A')")
	now := netutil.Now()
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, last_seen) VALUES (?, '10.0.0.1', ?)", sub, now)
	if row, _ := db.QueryRow("SELECT last_seen FROM ip_addresses"); db.Str(row, "last_seen") != now {
		t.Errorf("stored %s, read %v", now, row)
	}
}
