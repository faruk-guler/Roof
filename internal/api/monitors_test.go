package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fantom/internal/db"
)

func quickMonitors(t *testing.T) {
	t.Helper()
	openTestDB(t)
	delay, inet := monitorRetryDelay, haveInternet
	monitorRetryDelay = 0
	internetLost = false
	t.Cleanup(func() { monitorRetryDelay, haveInternet, internetLost = delay, inet, false })
}

// tlsServer serves HTTPS with a self-signed certificate of the given lifetime.
func tlsServer(t *testing.T, name string, validFor time.Duration) *httptest.Server {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name, Organization: []string{"Test CA"}},
		NotBefore: time.Now().Add(-90 * 24 * time.Hour), NotAfter: time.Now().Add(validFor)}
	if ip := net.ParseIP(name); ip != nil {
		tmpl.IPAddresses = []net.IP{ip}
	} else {
		tmpl.DNSNames = []string{name}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

func siteRow(t *testing.T) map[string]any {
	t.Helper()
	row, _ := db.QueryRow("SELECT * FROM monitors")
	if row == nil {
		t.Fatal("no monitor row")
	}
	return row
}

func TestMonitorUpDownAndBack(t *testing.T) {
	quickMonitors(t)
	var status, hits atomic.Int32
	status.Store(200)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	if body := run(t, saveMonitor, "save_monitor", map[string]any{"kind": "site", "target": srv.URL + "/", "name": "Mine"}); body["status"] != "success" {
		t.Fatalf("add = %v", body)
	}
	if row := siteRow(t); db.Str(row, "state") != "up" || db.Str(row, "http_status") != "200" || alarms() != 0 {
		t.Fatalf("first check: %v", row)
	}

	status.Store(503)
	hits.Store(0)
	CheckMonitors(context.Background())
	if row := siteRow(t); db.Str(row, "state") != "down" || !strings.Contains(db.Str(row, "error"), "503") {
		t.Errorf("down: %v", row)
	}
	if hits.Load() != 2 {
		t.Errorf("a failure must be confirmed by a second try, got %d request(s)", hits.Load())
	}
	CheckMonitors(context.Background())
	if alarms() != 1 {
		t.Errorf("%d alarms while it stays down, want 1", alarms())
	}
	status.Store(403) // asks for a login or blocks robots: the site is there
	CheckMonitors(context.Background())
	if db.Str(siteRow(t), "state") != "up" || alarms() != 2 {
		t.Errorf("back: %v, %d alarms", siteRow(t), alarms())
	}
}

func TestCertificateWarnings(t *testing.T) {
	quickMonitors(t)
	const day = 24 * time.Hour
	for _, c := range []struct {
		name    string
		host    string
		life    time.Duration
		days    int
		problem string
		alarm   string
	}{
		{"fresh", "127.0.0.1", 80*day + time.Hour, 80, "Not trusted", "certificate problem"},
		{"month", "127.0.0.1", 20*day + time.Hour, 20, "Not trusted", "expires in 20 day(s)"},
		{"week", "127.0.0.1", 5*day + time.Hour, 5, "Not trusted", "expires in 5 day(s)"},
		{"expired", "127.0.0.1", -2 * day, -2, "Expired", "has expired"},
		{"other name", "example.org", 80*day + time.Hour, 80, "Issued for another name (example.org)", "another name"},
	} {
		mustExec(t, "DELETE FROM monitors")
		mustExec(t, "DELETE FROM events_log")
		srv := tlsServer(t, c.host, c.life)
		run(t, saveMonitor, "save_monitor", map[string]any{"kind": "site", "target": srv.URL, "name": c.name})
		row := get(t, getMonitors, "")["monitors"].([]any)[0].(map[string]any)
		if row["state"] != "up" {
			t.Errorf("%s: a certificate problem does not make the site down: %v", c.name, row)
		}
		if got := row["cert_days"]; got != float64(c.days) && got != float64(c.days-1) {
			t.Errorf("%s: %v days, want %d", c.name, got, c.days)
		}
		if p, _ := row["cert_problem"].(string); !strings.HasPrefix(p, c.problem) || row["cert_issuer"] != "Test CA" {
			t.Errorf("%s: %v / %v", c.name, row["cert_problem"], row["cert_issuer"])
		}
		if countQuery("SELECT COUNT(*) FROM events_log WHERE kind = 'alarm' AND message LIKE ?", "%"+c.alarm+"%") != 1 {
			t.Errorf("%s: no single alarm about %q", c.name, c.alarm)
		}
		n := alarms()
		mustExec(t, "UPDATE monitors SET cert_checked = NULL")
		CheckMonitors(context.Background())
		if alarms() != n {
			t.Errorf("%s: the same warning was repeated", c.name)
		}
	}
}

// Each step is announced once, the expiry itself included.
func TestCertificateWarnsOnTheLastDayAndWhenExpired(t *testing.T) {
	quickMonitors(t)
	id := mustExec(t, "INSERT INTO monitors (name, target) VALUES ('W', 'https://example.com')")
	end := time.Now().Add(5 * time.Hour)
	store := func(c certInfo) {
		row, _ := db.QueryRow("SELECT * FROM monitors WHERE id = ?", id)
		storeCert(row, "W", c, "2026-01-01 00:00:00")
	}
	store(certInfo{expires: end})
	store(certInfo{expires: end})
	if alarms() != 1 {
		t.Fatalf("last day: %d alarms, want 1", alarms())
	}
	end = time.Now().Add(-time.Hour)
	mustExec(t, "UPDATE monitors SET cert_expires = ?", end.Format(dbTime)) // the same certificate, some hours later
	store(certInfo{expires: end, problem: "Expired"})
	store(certInfo{expires: end, problem: "Expired"})
	if alarms() != 2 || countQuery("SELECT COUNT(*) FROM events_log WHERE message LIKE '%has expired%'") != 1 {
		t.Errorf("expired: %d alarms, want 2", alarms())
	}
}

func TestTLSAndPortTargets(t *testing.T) {
	quickMonitors(t)
	srv := tlsServer(t, "127.0.0.1", 60*24*time.Hour)
	addr := srv.Listener.Addr().String()
	for _, kind := range []string{"tls", "tcp"} {
		run(t, saveMonitor, "save_monitor", map[string]any{"kind": kind, "target": addr})
	}
	if countQuery("SELECT COUNT(*) FROM monitors WHERE state = 'up'") != 2 || countQuery("SELECT COUNT(*) FROM monitors WHERE cert_expires IS NOT NULL") != 1 {
		t.Error("both must be up, and only the TLS entry has a certificate")
	}
	srv.Close()
	CheckMonitors(context.Background())
	if countQuery("SELECT COUNT(*) FROM monitors WHERE state = 'down'") != 2 {
		t.Error("closed port must be down")
	}
	if n := countQuery("SELECT COUNT(*) FROM monitors WHERE error = 'The connection was refused'"); n != 2 {
		t.Errorf("%d plain error texts, want 2: %v", n, siteRow(t)["error"])
	}
}

func TestPingMonitor(t *testing.T) {
	quickMonitors(t)
	run(t, saveMonitor, "save_monitor", map[string]any{"kind": "ping", "target": "127.0.0.1"})
	if row := siteRow(t); db.Str(row, "state") != "up" || db.Str(row, "name") != "127.0.0.1" {
		t.Errorf("local address: %v", row)
	}
	mustExec(t, "UPDATE monitors SET target = 'nas.invalid'")
	haveInternet = func(context.Context) bool { return true }
	CheckMonitors(context.Background())
	if row := siteRow(t); db.Str(row, "state") != "down" || alarms() != 1 {
		t.Errorf("unknown name: %v, %d alarms", row, alarms())
	}
}

func TestLostInternetIsReportedOnce(t *testing.T) {
	quickMonitors(t)
	// .invalid never resolves, so these fail like public sites without internet.
	for _, h := range []string{"a.invalid", "b.invalid"} {
		mustExec(t, "INSERT INTO monitors (name, kind, target, state) VALUES (?, 'site', ?, 'up')", h, "https://"+h)
	}
	haveInternet = func(context.Context) bool { return false }
	CheckMonitors(context.Background())
	CheckMonitors(context.Background())
	if countQuery("SELECT COUNT(*) FROM monitors WHERE state = 'up'") != 2 || alarms() != 1 {
		t.Errorf("without internet the sites keep their state, %d alarms", alarms())
	}
	if get(t, getMonitors, "")["internet_lost"] != true {
		t.Error("the page must say that the connection is lost")
	}
	haveInternet = func(context.Context) bool { return true }
	CheckMonitors(context.Background())
	if countQuery("SELECT COUNT(*) FROM monitors WHERE state = 'down'") != 2 || alarms() != 4 {
		t.Errorf("with internet they are really down, %d alarms", alarms())
	}
}

func TestWatchedAddressesAreListed(t *testing.T) {
	quickMonitors(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('10.0.0.0', 24, 'Office')")
	for _, r := range [][]any{
		{"10.0.0.1", "active", 1, "2026-01-01 00:00:00", 1}, {"10.0.0.2", "offline", 0, nil, 1},
		{"10.0.0.3", "reserved", 0, nil, 1}, {"10.0.0.4", "reserved", 0, "2026-01-01 00:00:00", 1},
		{"10.0.0.5", "active", nil, nil, 1}, {"10.0.0.6", "offline", 0, nil, 0},
	} {
		mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, status, reachable, last_seen, watch) VALUES (?, ?, ?, ?, ?, ?)", append([]any{sub}, r...)...)
	}
	got := ""
	for _, a := range get(t, getMonitors, "")["addresses"].([]any) {
		row := a.(map[string]any)
		got += row["ip"].(string)[7:] + row["state"].(string) + " "
		if row["subnet_name"] != "Office" {
			t.Errorf("subnet: %v", row)
		}
	}
	if got != "1up 2down 3new 4down 5new " {
		t.Errorf("addresses = %q", got)
	}
	if body := run(t, saveMonitor, "save_monitor", map[string]any{"kind": "ping", "target": "10.0.0.1"}); body["status"] == "success" {
		t.Error("a watched address was added a second time")
	}
}

func TestNetworkOf(t *testing.T) {
	for _, c := range [][4]string{
		{"ping", "10.0.0.5", "", "internal"}, {"tcp", "8.8.8.8:53", "", "public"}, {"tcp", "[fd00::1]:22", "", "internal"},
		{"ping", "nas.corp.local", "192.168.1.4", "internal"}, {"ping", "example.com", "93.184.215.14", "public"}, {"ping", "nas.corp.local", "", ""},
	} {
		if got := networkOf(map[string]any{"kind": c[0], "target": c[1], "answer": c[2]}); got != c[3] {
			t.Errorf("networkOf(%v) = %q", c, got)
		}
	}
}

// Forms without the date field must not clear a date typed in elsewhere.
func TestDomainDateSurvivesOtherForms(t *testing.T) {
	quickMonitors(t)
	mustExec(t, "INSERT INTO domains (name, manual_expires, checked_at) VALUES ('example.com', '2030-01-01 23:59:59', ?)", time.Now().Format(dbTime))
	id := mustExec(t, "INSERT INTO monitors (name, kind, target) VALUES ('P', 'tcp', 'a.example.com:1')")
	run(t, saveMonitor, "save_monitor", map[string]any{"id": id, "kind": "tcp", "target": "a.example.com:1", "name": "Q"})
	if countQuery("SELECT COUNT(*) FROM domains WHERE manual_expires IS NOT NULL") != 1 {
		t.Error("the date was cleared")
	}
}

func TestNormalizeTarget(t *testing.T) {
	for _, c := range [][3]string{
		{"site", "Example.com", "https://example.com"}, {"site", "http://example.com:8080/a?b=1#x", "http://example.com:8080/a?b=1"},
		{"site", "example.com/", "https://example.com"}, {"tls", "mail.example.com:993", "mail.example.com:993"},
		{"tls", "example.com", "example.com:443"}, {"tcp", "203.0.113.5:22", "203.0.113.5:22"},
		{"site", "ftp://example.com", ""}, {"site", "https://user:pw@example.com", ""}, {"site", "javascript:alert(1)", ""},
		{"ping", "10.0.0.5", "10.0.0.5"}, {"ping", "https://Example.com/x", "example.com"}, {"ping", "10.0.0.5:22", ""}, {"ping", "-n", ""}, {"ping", "::1", ""},
		{"tcp", "203.0.113.5", ""}, {"tcp", "example.com:99999", ""}, {"site", "", ""}, {"tls", "bad host:443", ""},
	} {
		got, err := normalizeTarget(c[0], c[1])
		if got != c[2] || (err == nil) != (c[2] != "") {
			t.Errorf("normalizeTarget(%s, %q) = %q, %v; want %q", c[0], c[1], got, err, c[2])
		}
	}
}

func TestMonitorsAreReadOnlyForViewers(t *testing.T) {
	openTestDB(t)
	viewer, _ := signIn(t, "viewer", "readonly")
	for _, action := range []string{"save_monitor", "delete_monitor", "check_monitor"} {
		if body := viewer(action, true); !strings.Contains(dump(body), "Unauthorized") {
			t.Errorf("%s = %v", action, body)
		}
	}
	if body := viewer("get_monitors", false); body["status"] != "success" {
		t.Errorf("get_monitors = %v", body)
	}
}

func TestMonitorsAndInventoryKnowEachOther(t *testing.T) {
	quickMonitors(t)
	listen := func(srv *httptest.Server) string {
		_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
		return port
	}
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	secure := tlsServer(t, "localhost", 90*24*time.Hour)
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name) VALUES (1, '127.0.0.0', 8, 'Wide'), (2, '127.0.0.0', 24, 'Servers')")
	mustExec(t, "INSERT INTO ip_addresses (id, subnet_id, ip, hostname) VALUES (1, 1, '127.0.0.1', 'wide'), (2, 2, '127.0.0.1', 'srv-erp')")
	mustExec(t, "INSERT INTO devices (name, ip_id) VALUES ('ERP server', 2)")
	mustExec(t, "INSERT INTO monitors (id, name, kind, target) VALUES (1, 'web', 'site', ?), (2, 'cert', 'tls', ?), (3, 'port', 'tcp', ?), (4, 'gone', 'ping', '10.9.9.9'), (5, 'reg', 'domain', 'example.com')",
		"http://localhost:"+listen(plain), "localhost:"+listen(secure), "127.0.0.1:"+listen(plain))
	check := func(id float64) { run(t, checkMonitor, "check_monitor", map[string]any{"id": id}) }
	for id := 1.0; id <= 3; id++ {
		check(id)
	}

	hosts := func(name string) []any {
		for _, m := range get(t, getMonitors, "")["monitors"].([]any) {
			if m := m.(map[string]any); m["name"] == name {
				list, _ := m["hosts"].([]any)
				return list
			}
		}
		return nil
	}
	for _, name := range []string{"web", "cert", "port"} {
		list := hosts(name)
		if len(list) != 1 {
			t.Fatalf("%s: hosts = %v", name, list)
		}
		record, _ := list[0].(map[string]any)["record"].(map[string]any)
		if record["hostname"] != "srv-erp" || record["device_name"] != "ERP server" || record["subnet_name"] != "Servers" {
			t.Errorf("%s: record = %v", name, record)
		}
	}
	if list := hosts("gone"); len(list) != 1 || list[0].(map[string]any)["record"] != nil {
		t.Errorf("an address outside the inventory: %v", list)
	}

	found := 0
	for _, ip := range get(t, getIPs, "subnet_id=2")["ips"].([]any) {
		if list, _ := ip.(map[string]any)["monitors"].([]any); len(list) == 3 {
			found++
		} else if len(list) != 0 {
			t.Errorf("monitors = %v", list)
		}
	}
	if found != 1 {
		t.Error("the address must list its three monitors")
	}

	plain.Close() // the server fails: the address stays known
	check(1)
	if row, _ := db.QueryRow("SELECT state, answer FROM monitors WHERE id = 1"); db.Str(row, "state") != "down" || db.Str(row, "answer") != "127.0.0.1" {
		t.Errorf("after the failure: %v", row)
	}
	run(t, saveMonitor, "save_monitor", map[string]any{"id": 1.0, "kind": "tcp", "name": "web", "target": "nowhere.invalid:1"})
	if row, _ := db.QueryRow("SELECT answer FROM monitors WHERE id = 1"); db.Str(row, "answer") != "" {
		t.Errorf("another target must forget the address: %v", row)
	}
}
