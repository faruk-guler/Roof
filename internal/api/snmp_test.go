package api

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"fantom/internal/db"
	"fantom/internal/snmpx/snmptest"
)

func TestSnmpDiscoverUsesSettingsAndKeepsTheDatabaseFree(t *testing.T) {
	openTestDB(t)
	entries := []snmptest.Entry{}
	for i := 2; i <= 61; i++ {
		entries = append(entries, snmptest.Entry{OID: fmt.Sprintf(".1.3.6.1.2.1.4.22.1.2.1.127.0.0.%d", i),
			Type: gosnmp.OctetString, Value: []byte{0, 0, 0, 0, 0, byte(i)}})
	}
	entries = append(entries, snmptest.Entry{OID: ".1.3.6.1.2.1.4.22.1.2.1.127.0.9.9",
		Type: gosnmp.OctetString, Value: []byte{9, 9, 9, 9, 9, 9}}) // another network
	agent := snmptest.Start(t, "from-settings", entries)
	mustExec(t, "UPDATE settings SET snmp_community = 'from-settings', snmp_port = ?, snmp_version = 'v1'", agent.Port)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('127.0.0.0', 24, 'LO')")
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, status, hostname) VALUES (?, '127.0.0.2', 'reserved', 'typed-by-hand')", sub)
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, status) VALUES (?, '127.0.0.3', 'active')", sub)

	c, rec := bulkCtx("snmp_discover", map[string]any{}, "admin", "root")
	c.R.URL.RawQuery = fmt.Sprintf("action=snmp_discover&subnet_id=%d&router_ip=127.0.0.1", sub)
	done := make(chan struct{})
	go func() { defer close(done); snmpDiscover(c) }()

	slowest := time.Duration(0)
	for running := true; running; {
		select {
		case <-done:
			running = false
		case <-time.After(20 * time.Millisecond):
			start := time.Now()
			countQuery("SELECT COUNT(*) FROM subnets")
			if d := time.Since(start); d > slowest {
				slowest = d
			}
		}
	}
	body := decode(t, rec)
	if body["status"] != "success" || body["discovered"] != float64(58) || body["updated"] != float64(2) {
		t.Fatalf("snmp_discover = %v", body)
	}
	if slowest > time.Second {
		t.Errorf("another query had to wait %v during discovery", slowest)
	}
	if agent.Requests(gosnmp.Version1) == 0 || agent.Requests(gosnmp.Version2c) != 0 {
		t.Error("the configured SNMP version was not used")
	}
	row, _ := db.QueryRow("SELECT status, hostname, mac FROM ip_addresses WHERE ip = '127.0.0.2'")
	if db.Str(row, "status") != "reserved" || db.Str(row, "hostname") != "typed-by-hand" || db.Str(row, "mac") != "00:00:00:00:00:02" {
		t.Errorf("reserved row = %v", row)
	}
	if n := countQuery("SELECT COUNT(*) FROM events_log WHERE kind = 'alarm' AND message LIKE '127.0.0.3 %'"); n != 0 {
		t.Error("an unchanged address must not raise an event")
	}
}

func TestSettingsRejectUnsupportedSnmpVersion(t *testing.T) {
	openTestDB(t)
	c, rec := bulkCtx("save_settings", map[string]any{"snmp_version": "v4"}, "admin", "root")
	saveSettings(c)
	if body := decode(t, rec); body["status"] != "error" {
		t.Errorf("v4 must be refused: %v", body)
	}
	mustExec(t, "UPDATE settings SET snmp_version = 'v3'") // stored by an earlier release
	c, _ = bulkCtx("save_settings", map[string]any{"scan_interval": float64(0)}, "admin", "root")
	saveSettings(c)
	if got := SNMPSettings().Version; got != "v2c" {
		t.Errorf("version = %s, want v2c", got)
	}
}

func TestSNMPv3Settings(t *testing.T) {
	openTestDB(t)
	save := func(extra map[string]any) string {
		t.Helper()
		body := map[string]any{"snmp_version": "v3", "snmp_user": "roof", "snmp_auth": "SHA256", "snmp_auth_pass": "auth-password",
			"snmp_priv": "AES", "snmp_priv_pass": "priv-password"}
		for k, v := range extra {
			body[k] = v
		}
		res := run(t, saveSettings, "save_settings", body)
		if res["status"] == "success" {
			return ""
		}
		return fmt.Sprint(res["message"])
	}
	for want, extra := range map[string]map[string]any{
		"user name":               {"snmp_user": " "},
		"Unknown":                 {"snmp_auth": "SHA3"},
		"needs authentication":    {"snmp_auth": ""},
		"authentication password": {"snmp_auth_pass": "short"},
		"encryption password":     {"snmp_priv_pass": ""},
	} {
		if got := save(extra); !strings.Contains(got, want) {
			t.Errorf("%v: %q", extra, got)
		}
	}
	if SNMPSettings().Version != "v2c" {
		t.Fatal("a refused form must change nothing")
	}
	if got := save(nil); got != "" {
		t.Fatal(got)
	}
	p := SNMPSettings()
	if p.Version != "v3" || p.User != "roof" || p.Auth != "SHA256" || p.AuthPassword != "auth-password" || p.Priv != "AES" || p.PrivPassword != "priv-password" {
		t.Errorf("stored: %+v", p)
	}

	// Empty passwords and forms without these fields keep what is stored.
	if got := save(map[string]any{"snmp_auth_pass": "", "snmp_priv_pass": "", "snmp_user": "roof2"}); got != "" {
		t.Fatal(got)
	}
	run(t, saveSettings, "save_settings", map[string]any{"scan_interval": float64(30)})
	if p = SNMPSettings(); p.Version != "v3" || p.User != "roof2" || p.AuthPassword != "auth-password" || p.PrivPassword != "priv-password" {
		t.Errorf("kept: %+v", p)
	}

	for _, role := range []string{"admin", "readonly"} {
		c, rec := newCtx("get_settings", "", role, "someone")
		getSettings(c)
		text := rec.Body.String()
		if strings.Contains(text, "-password") || strings.Contains(text, "roof2") != (role == "admin") {
			t.Errorf("%s sees %s", role, text)
		}
	}
	if rows, _ := db.Query("SELECT * FROM events_log"); strings.Contains(fmt.Sprint(rows), "-password") {
		t.Error("a password is in the audit trail")
	}

	// Without encryption the password that is no longer needed goes away.
	if got := save(map[string]any{"snmp_priv": "", "snmp_priv_pass": ""}); got != "" || SNMPSettings().PrivPassword != "" {
		t.Errorf("authentication only: %q, %+v", got, SNMPSettings())
	}
	if got := save(map[string]any{"snmp_version": "v2c"}); got != "" || SNMPSettings().Version != "v2c" {
		t.Errorf("back to v2c: %q", got)
	}
}

func TestPortsOverSNMPv3(t *testing.T) {
	openTestDB(t)
	agent := snmptest.StartV3(t, gosnmp.AuthPriv, &gosnmp.UsmSecurityParameters{UserName: "roof",
		AuthenticationProtocol: gosnmp.SHA256, AuthenticationPassphrase: "auth-password",
		PrivacyProtocol: gosnmp.AES256, PrivacyPassphrase: "priv-password"},
		portEntries(false, fakePort{"Gi1", "", 6, 1, 1, 1000, 5, 0}, fakePort{"Gi2", "", 6, 1, 2, 1000, 0, 0}))
	mustExec(t, `UPDATE settings SET snmp_version = 'v3', snmp_port = ?, snmp_user = 'roof', snmp_auth = 'SHA256', snmp_auth_pass = 'auth-password',
		snmp_priv = 'AES256', snmp_priv_pass = 'wrong-password'`, agent.Port)
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name) VALUES (1, '127.0.0.0', 24, 'LO')")
	mustExec(t, "INSERT INTO ip_addresses (id, subnet_id, ip) VALUES (1, 1, '127.0.0.1')")
	mustExec(t, "INSERT INTO devices (id, name, type, ip_id, ports_watch) VALUES (1, 'SW1', 'switch', 1, 1)")

	if body := run(t, checkPorts, "check_ports", map[string]any{"device_id": 1.0}); !strings.Contains(fmt.Sprint(body["message"]), "rejected the SNMP v3") {
		t.Errorf("wrong password: %v", body)
	}
	mustExec(t, "UPDATE settings SET snmp_priv_pass = 'priv-password'")
	if body := run(t, checkPorts, "check_ports", map[string]any{"device_id": 1.0}); body["message"] != "2 ports read" {
		t.Errorf("right password: %v", body)
	}
	mustExec(t, "UPDATE devices SET snmp_community = 'old'")
	run(t, checkPorts, "check_ports", map[string]any{"device_id": 1.0})
	row, _ := db.QueryRow("SELECT snmp_error FROM devices")
	if !strings.Contains(db.Str(row, "snmp_error"), "Check the community") {
		t.Errorf("a device with its own community is read with v2c: %v", row)
	}
}
