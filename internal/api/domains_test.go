package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"fantom/internal/db"
)

func TestRegisteredDomain(t *testing.T) {
	for host, want := range map[string]string{
		"www.example.com": "example.com", "a.b.example.com.tr": "example.com.tr", "Example.DE": "example.de",
		// Never sent outside: addresses and names of the internal network.
		"10.0.0.5": "", "2001:db8::1": "", "server": "", "nas.local": "", "erp.corp.internal": "", "router.home.arpa": "",
		"com.tr": "", "someone.github.io": "",
	} {
		if got := registeredDomain(host); got != want {
			t.Errorf("registeredDomain(%s) = %q, want %q", host, got, want)
		}
	}
}

func TestReadRegistryAnswers(t *testing.T) {
	for _, c := range []struct {
		text, day, registrar string
		err                  error
	}{
		{"** Domain Name: x.com.tr\n** Registrar:\nNIC Handle\t\t: abc1\nOrganization Name\t: Örnek A.Ş.\nAddress\t: Y\n\nCreated on..............: 2001-Aug-23.\nExpires on..............: 2027-Aug-22.\n", "2027-08-22", "Örnek A.Ş.", nil},
		{"Domain Name: X.IO\r\nRegistry Expiry Date: 2027-05-04T12:00:00Z\r\nRegistrar: Some Registrar\r\n", "2027-05-04", "Some Registrar", nil},
		{"Domain Name: X.EDU\nDomain record activated:    19-Dec-2013\nDomain expires:             31-Jul-2028\n", "2028-07-31", "", nil},
		{"Domain: x.de\nStatus: connect\n", "", "", errNoDate},
		{"Domain: x.de\nStatus: free\n", "", "", errNoSuchDomain},
		{"No match found for \"x.com.tr\"", "", "", errNoSuchDomain},
	} {
		info, err := parseWhois(c.text)
		if !errors.Is(err, c.err) || info.registrar != c.registrar || (err == nil && info.expires.Format("2006-01-02") != c.day) {
			t.Errorf("%q = %v, %v", c.text, info, err)
		}
	}
	info, err := parseRDAP([]byte(`{"events":[{"eventAction":"registration","eventDate":"2001-01-01T00:00:00Z"},{"eventAction":"expiration","eventDate":"2028-09-14T04:00:00Z"}],
		"entities":[{"roles":["registrar"],"vcardArray":["vcard",[["version",{},"text","4.0"],["fn",{},"text","Some Registrar"]]]}]}`))
	if err != nil || info.registrar != "Some Registrar" || info.expires.Year() != 2028 {
		t.Errorf("RDAP = %v, %v", info, err)
	}
}

func TestDomainWarnings(t *testing.T) {
	quickMonitors(t)
	const day = 24 * time.Hour
	asked := 0
	var expires time.Time
	var fail error
	old, oldStart := lookupDomain, startDomainCheck
	t.Cleanup(func() { lookupDomain, startDomainCheck = old, oldStart })
	lookupDomain = func(context.Context, string) (domainInfo, error) {
		asked++
		return domainInfo{expires, "Reg"}, fail
	}
	startDomainCheck = func(name string) { refreshDomain(context.Background(), name) }
	check := func(what string, wantAsked, wantAlarms int) {
		t.Helper()
		if asked != wantAsked || alarms() != wantAlarms {
			t.Errorf("%s: asked %d (want %d), alarms %d (want %d)", what, asked, wantAsked, alarms(), wantAlarms)
		}
	}
	again := func(left time.Duration) {
		expires = time.Now().Add(left + time.Hour)
		mustExec(t, "UPDATE domains SET checked_at = NULL")
		CheckDomains(context.Background())
	}

	expires = time.Now().Add(200 * day)
	run(t, saveMonitor, "save_monitor", map[string]any{"kind": "domain", "target": "https://www.example.com/x"})
	check("added", 1, 0)
	row := get(t, getMonitors, "")["monitors"].([]any)[0].(map[string]any)
	if row["target"] != "example.com" || row["domain"] != "example.com" || row["domain_registrar"] != "Reg" || row["domain_days"] != float64(199) && row["domain_days"] != float64(200) {
		t.Errorf("row = %v", row)
	}
	CheckDomains(context.Background())
	check("not asked again within a day", 1, 0)
	again(20 * day)
	check("20 days", 2, 1)
	CheckDomains(context.Background())
	check("not repeated", 2, 1)

	// No answer from the registry: the known date stays.
	fail = errors.New("network")
	mustExec(t, "UPDATE domains SET checked_at = NULL")
	CheckDomains(context.Background())
	if row, _ := db.QueryRow("SELECT * FROM domains"); db.Str(row, "expires") == "" || db.Str(row, "error") == "" || !domainDue("example.com") {
		t.Errorf("after a network error: %v", row)
	}
	fail = nil
	check("network error", 3, 1)

	// A date typed in is used while the registry gives none.
	fail = errNoDate
	id := db.Int(row, "id")
	run(t, saveMonitor, "save_monitor", map[string]any{"id": id, "kind": "domain", "target": "example.com", "domain_expires": time.Now().Add(5 * day).Format("2006-01-02")})
	again(0)
	row = get(t, getMonitors, "")["monitors"].([]any)[0].(map[string]any)
	if row["domain_days"] != float64(5) || row["domain_manual"] == "" || alarms() != 2 {
		t.Errorf("typed date: %v, %d alarms", row, alarms())
	}
	if body := run(t, saveMonitor, "save_monitor", map[string]any{"id": id, "kind": "domain", "target": "example.com", "domain_expires": "soon"}); body["status"] != "error" {
		t.Errorf("bad date accepted: %v", body)
	}

	run(t, deleteMonitor, "delete_monitor", map[string]any{"id": id})
	CheckDomains(context.Background())
	if countQuery("SELECT COUNT(*) FROM domains") != 0 {
		t.Error("a domain nobody uses must be forgotten")
	}
}

// The last day and the expiry itself are two different warnings.
func TestExpirySteps(t *testing.T) {
	for days, want := range map[int]int{200: noExpiryAlert, 31: noExpiryAlert, 30: 30, 15: 30, 14: 14, 7: 7, 2: 7, 1: 1, 0: 1, -1: 0, -9: 0} {
		if got := expiryStep(days); got != want {
			t.Errorf("expiryStep(%d) = %d, want %d", days, got, want)
		}
	}
}
