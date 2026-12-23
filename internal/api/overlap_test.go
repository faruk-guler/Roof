package api

import (
	"strings"
	"testing"

	"fantom/internal/auth"
	"fantom/internal/db"
)

func TestAddressesOfASmallerSubnetBelongThere(t *testing.T) {
	openTestDB(t)
	parent := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.9.0.0', 23, 'P')")
	child := mustExec(t, "INSERT INTO subnets (subnet, mask, name, parent_id) VALUES ('10.9.1.0', 24, 'C', ?)", parent)
	// recorded before this rule: still listed, so it can be found and released
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip) VALUES (?, '10.9.1.5')", parent)

	body := get(t, getIPs, "subnet_id="+db.Str(map[string]any{"id": parent}, "id"))
	ips := body["ips"].([]any)
	has := func(ip string) bool {
		for _, a := range ips {
			if a.(map[string]any)["ip"] == ip {
				return true
			}
		}
		return false
	}
	if len(ips) != 256 || has("10.9.1.20") || !has("10.9.1.5") || !has("10.9.0.20") || body["hosts"] != float64(256) {
		t.Errorf("listed %d, hosts %v", len(ips), body["hosts"])
	}

	save := func(subnet int, ip string) map[string]any {
		return run(t, saveIP, "save_ip", map[string]any{"subnet_id": float64(subnet), "ip": ip})
	}
	if got := save(parent, "10.9.1.20"); got["status"] != "error" || !strings.Contains(got["message"].(string), "C inside") {
		t.Errorf("parent took a child address: %v", got)
	}
	if save(child, "10.9.1.20")["status"] != "success" || save(parent, "10.9.0.20")["status"] != "success" || save(parent, "10.9.1.5")["status"] != "success" {
		t.Error("allowed saves failed")
	}
}

func TestAnAddressIsWatchedOrPingedNotBoth(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.9.1.0', 24, 'C')")
	mustExec(t, "INSERT INTO monitors (name, kind, target) VALUES ('core', 'ping', '10.9.1.40')")
	watch := func(ip string, on bool) map[string]any {
		return run(t, saveIP, "save_ip", map[string]any{"subnet_id": float64(sub), "ip": ip, "watch": on})
	}
	if got := watch("10.9.1.40", true); got["status"] != "error" || !strings.Contains(got["message"].(string), "core") {
		t.Errorf("new record: %v", got)
	}
	if watch("10.9.1.40", false)["status"] != "success" {
		t.Fatal("without watch")
	}
	if watch("10.9.1.40", true)["status"] != "error" {
		t.Error("existing record turned on")
	}
	if watch("10.9.1.41", true)["status"] != "success" {
		t.Error("another address")
	}
	// already watched before the ping entry came: saving again keeps working
	mustExec(t, "UPDATE ip_addresses SET watch = 1 WHERE ip = '10.9.1.40'")
	if watch("10.9.1.40", true)["status"] != "success" {
		t.Error("an address watched before must stay editable")
	}
}

func TestRootResettingItsOwnPasswordEndsTheDefaultWarning(t *testing.T) {
	openTestDB(t)
	id := countQuery("SELECT id FROM users WHERE username = 'root'")
	o, _ := bulkCtx("update_user", map[string]any{"id": float64(id), "password": "another-pass1"}, "admin", "someone")
	o.Sess.MustChange = true
	updateUser(o)
	if !o.Sess.MustChange {
		t.Error("another user's reset cleared the warning")
	}
	c, rec := bulkCtx("update_user", map[string]any{"id": float64(id), "password": "new-pass-123"}, "admin", "root")
	c.Sess.MustChange = true
	updateUser(c)
	if decode(t, rec)["status"] != "success" || c.Sess.MustChange {
		t.Error("root's own reset must clear the warning")
	}
}

func TestResetRootBringsBackTheFactoryPassword(t *testing.T) {
	openTestDB(t)
	verify := func() bool {
		row, _ := db.QueryRow("SELECT role, password_hash FROM users WHERE username = 'root'")
		return db.Str(row, "role") == "admin" && auth.VerifyPassword(db.Str(row, "password_hash"), "root")
	}
	mustExec(t, "UPDATE users SET password_hash = 'forgotten', role = 'readonly' WHERE username = 'root'")
	if err := db.ResetRoot(); err != nil || !verify() {
		t.Fatalf("changed account: err %v", err)
	}
	mustExec(t, "DELETE FROM users")
	if err := db.ResetRoot(); err != nil || !verify() {
		t.Fatalf("deleted account: err %v", err)
	}
}

func TestNewInstallHasOnlyTheRootAccount(t *testing.T) {
	openTestDB(t)
	rows, _ := db.Query("SELECT username, role FROM users")
	if len(rows) != 1 || db.Str(rows[0], "username") != "root" || db.Str(rows[0], "role") != "admin" {
		t.Errorf("accounts: %v", rows)
	}
}
