package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"fantom/internal/db"
)

func TestScanFillsTheMACFromTheARPTable(t *testing.T) {
	openTestDB(t)
	old := neighborMACs
	arp := map[string]string{"127.0.0.1": "00:0C:29:1C:A5:32"}
	neighborMACs = func() map[string]string { return arp }
	defer func() { neighborMACs = old }()
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('127.0.0.1', 32, 'LO')")
	mustExec(t, "UPDATE settings SET ports_to_scan = '1'")
	mac := func() string {
		if _, _, err := RunScan(sub, "127.0.0.1", 32); err != nil {
			t.Fatal(err)
		}
		row, _ := db.QueryRow("SELECT mac FROM ip_addresses")
		return db.Str(row, "mac")
	}
	if got := mac(); got != "00:0C:29:1C:A5:32" {
		t.Errorf("new host: %q", got)
	}
	mustExec(t, "UPDATE ip_addresses SET mac = ''")
	if got := mac(); got != "00:0C:29:1C:A5:32" {
		t.Errorf("empty MAC is filled: %q", got)
	}
	mustExec(t, "UPDATE ip_addresses SET mac = 'AA:BB:CC:DD:EE:FF'")
	if got := mac(); got != "AA:BB:CC:DD:EE:FF" {
		t.Errorf("a MAC typed in the form must stay: %q", got)
	}
	arp = map[string]string{}
	mustExec(t, "UPDATE ip_addresses SET mac = NULL")
	if got := mac(); got != "" {
		t.Errorf("not in the ARP table: %q", got)
	}
}

// Loopback addresses answer a ping on every platform's 127.0.0.1, so the scan
// can be tested without touching a real network.
func TestRunScanFollowsTheRules(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('127.0.0.1', 32, 'LO')")
	mustExec(t, "UPDATE settings SET ports_to_scan = '1'")

	if _, found, err := RunScan(sub, "127.0.0.1", 32); err != nil || found != 1 {
		t.Fatalf("first scan: discovered %d, err %v", found, err)
	}
	mustExec(t, "UPDATE ip_addresses SET hostname = 'debian-web01', status = 'offline'")
	before := alarms()
	if updated, _, err := RunScan(sub, "127.0.0.1", 32); err != nil || updated != 1 {
		t.Fatalf("second scan: updated %d, err %v", updated, err)
	}
	row, _ := db.QueryRow("SELECT * FROM ip_addresses")
	if db.Str(row, "status") != "active" || db.Str(row, "hostname") != "debian-web01" || alarms() != before+1 {
		t.Errorf("after coming back online: %v", row)
	}

	mustExec(t, "UPDATE ip_addresses SET status = 'reserved'")
	RunScan(sub, "127.0.0.1", 32)
	if row, _ := db.QueryRow("SELECT status FROM ip_addresses"); db.Str(row, "status") != "reserved" {
		t.Error("a scan must not release a reservation")
	}

	release, _ := TryScanLock(sub)
	if _, _, err := RunScan(sub, "127.0.0.1", 32); !errors.Is(err, ErrScanRunning) {
		t.Errorf("parallel scan: %v", err)
	}
	release()
}

func TestScanReadsTheDomainFromTheCertificate(t *testing.T) {
	openTestDB(t)
	srv := httptest.NewTLSServer(http.NotFoundHandler()) // certificate for example.com
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	old := certPorts
	certPorts = []int{port}
	defer func() { certPorts = old }()
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('127.0.0.1', 32, 'LO')")
	mustExec(t, "UPDATE settings SET ports_to_scan = ?", strconv.Itoa(port))
	scanned := func() string {
		if _, _, err := RunScan(sub, "127.0.0.1", 32); err != nil {
			t.Fatal(err)
		}
		row, _ := db.QueryRow("SELECT cert_name FROM ip_addresses")
		return db.Str(row, "cert_name")
	}
	if got := scanned(); got != "example.com" {
		t.Errorf("new address: %q", got)
	}
	mustExec(t, "UPDATE ip_addresses SET cert_name = 'old.example.org', hostname = 'web01'")
	if got := scanned(); got != "example.com" {
		t.Errorf("known address: %q", got)
	}
	if row, _ := db.QueryRow("SELECT hostname FROM ip_addresses"); db.Str(row, "hostname") != "web01" {
		t.Errorf("the certificate replaced the name: %v", row)
	}
	if list := get(t, searchAction, "q=example.com")["ips"].([]any); len(list) != 1 {
		t.Errorf("search found %d addresses", len(list))
	}

	// The port still answers but sends no certificate: the last one stays.
	srv.Close()
	plain, err := net.Listen("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Skip("port was taken meanwhile")
	}
	go func() {
		for {
			conn, err := plain.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	if got := scanned(); got != "example.com" {
		t.Errorf("without an answer: %q", got)
	}
	plain.Close()
	if got := scanned(); got != "" {
		t.Errorf("port closed: %q", got)
	}
}

func TestRunScanMarksSilentHostsOffline(t *testing.T) {
	quickMonitors(t)
	haveInternet = func(context.Context) bool { return true }
	// TEST-NET-1 is reserved for documentation; nothing answers there.
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('192.0.2.1', 32, 'T')")
	mustExec(t, "UPDATE settings SET ports_to_scan = '1'")
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, status, ports, last_seen) VALUES (?, '192.0.2.1', 'active', '80', '2026-01-01 00:00:00')", sub)
	before := alarms()
	// One silent scan proves nothing: the address stays active, no alarm.
	if updated, _, err := RunScan(sub, "192.0.2.1", 32); err != nil || updated != 0 {
		t.Fatalf("first miss: updated %d, err %v", updated, err)
	}
	if row, _ := db.QueryRow("SELECT * FROM ip_addresses"); db.Str(row, "status") != "active" || db.Str(row, "ports") != "80" || alarms() != before {
		t.Errorf("after one miss: %v", row)
	}
	// An answer in between starts the count again.
	mustExec(t, "UPDATE ip_addresses SET misses = 0")
	RunScan(sub, "192.0.2.1", 32)
	if row, _ := db.QueryRow("SELECT status FROM ip_addresses"); db.Str(row, "status") != "active" {
		t.Error("a single miss after an answer must not turn it offline")
	}
	// Missed scans close together are not enough: it answered a minute ago.
	mustExec(t, "UPDATE ip_addresses SET misses = 5, last_seen = ?", time.Now().Add(-time.Minute).Format(time.DateTime))
	RunScan(sub, "192.0.2.1", 32)
	if row, _ := db.QueryRow("SELECT status, misses FROM ip_addresses"); db.Str(row, "status") != "active" || db.Int(row, "misses") != 6 {
		t.Errorf("recent answer: %v", row)
	}
	mustExec(t, "UPDATE ip_addresses SET last_seen = '2026-01-01 00:00:00'")
	if updated, _, err := RunScan(sub, "192.0.2.1", 32); err != nil || updated != 1 {
		t.Fatalf("updated %d, err %v", updated, err)
	}
	row, _ := db.QueryRow("SELECT * FROM ip_addresses")
	if db.Str(row, "status") != "offline" || row["ports"] != nil || db.Str(row, "last_seen") != "2026-01-01 00:00:00" || alarms() != before+1 {
		t.Errorf("row = %v", row)
	}
	if updated, _, _ := RunScan(sub, "192.0.2.1", 32); updated != 0 {
		t.Error("an address that stays offline needs no update")
	}
}

func TestPublicSubnetsAreScannedLikeInternalOnes(t *testing.T) {
	quickMonitors(t)
	mustExec(t, "UPDATE settings SET ports_to_scan = '1'")
	old := watchRetryDelay
	watchRetryDelay = 0
	defer func() { watchRetryDelay = old }()
	// 192.0.2.0/24 is reserved for documentation, nobody is behind it.
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('192.0.2.4', 30, 'WAN')")
	if got := run(t, saveIP, "save_ip", map[string]any{"subnet_id": float64(sub), "ip": "192.0.2.5", "watch": true}); got["status"] != "success" {
		t.Fatalf("watching a public address: %v", got)
	}
	mustExec(t, "UPDATE ip_addresses SET status = 'active', reachable = 1")
	mustExec(t, "DELETE FROM events_log")
	if list := get(t, getMonitors, "")["addresses"].([]any); list[0].(map[string]any)["network"] != "public" {
		t.Errorf("Monitoring: %v", list)
	}
	scan := func() string {
		c, rec := newCtx("scan_subnet", fmt.Sprintf("&subnet_id=%d", sub), "admin", "root")
		scanSubnet(c)
		return fmt.Sprint(decode(t, rec)["message"])
	}

	haveInternet = func(context.Context) bool { return false }
	if got := scan(); !strings.HasPrefix(got, "No internet") {
		t.Errorf("without internet: %s", got)
	}
	CheckWatched(context.Background())
	if countQuery("SELECT reachable FROM ip_addresses") != 1 || alarms() != 0 {
		t.Error("a lost connection must not turn public addresses offline")
	}

	haveInternet = func(context.Context) bool { return true }
	CheckWatched(context.Background())
	if countQuery("SELECT reachable FROM ip_addresses") != 0 || alarms() != 1 {
		t.Error("with internet the silent address is offline")
	}
	if got := scan(); !strings.HasPrefix(got, "Scan complete") {
		t.Errorf("with internet: %s", got)
	}
}
