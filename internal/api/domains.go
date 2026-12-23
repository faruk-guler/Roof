// Domain registrations behind the monitored addresses: when do they expire.
// Asked once a day from the public registries, by RDAP where the registry
// offers it and by WHOIS otherwise. Only the registered name is sent.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"

	"fantom/internal/db"
	"fantom/internal/events"
	"fantom/internal/netutil"
)

const (
	DomainInterval = 10 * time.Minute // looks for due domains; also the retry after a network error
	domainMaxAge   = 24 * time.Hour
	domainTimeout  = 20 * time.Second
	rdapBootstrap  = "https://data.iana.org/rdap/dns.json"
	ianaWhois      = "whois.iana.org"
)

var (
	errNoDate       = errors.New("The registry does not publish the expiry date")
	errNoSuchDomain = errors.New("The domain is not registered")
)

// Replaced in tests.
var (
	lookupDomain     = askRegistry
	startDomainCheck = func(name string) {
		go refreshDomain(context.Background(), name)
	}
)

type domainInfo struct {
	expires   time.Time
	registrar string
}

// registeredDomain returns the name that was registered ("example.com.tr" for
// "www.example.com.tr"), or "" for IP addresses and names that exist only
// inside a network, which must not be sent anywhere.
func registeredDomain(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if net.ParseIP(host) != nil || strings.HasSuffix(host, ".arpa") {
		return ""
	}
	if _, public := publicsuffix.PublicSuffix(host); !public {
		return ""
	}
	name, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil {
		return ""
	}
	return name
}

func monitorDomain(row map[string]any) string {
	return registeredDomain(targetHost(db.Str(row, "kind"), db.Str(row, "target")))
}

// ---------------------------------------------------------------------------
// The daily round
// ---------------------------------------------------------------------------

// CheckDomains asks for every domain not asked within a day, one at a time:
// registries turn away clients that ask too fast.
func CheckDomains(ctx context.Context) {
	rows, err := db.Query("SELECT kind, target FROM monitors")
	if err != nil {
		return
	}
	used := map[string]bool{}
	for _, row := range rows {
		if name := monitorDomain(row); name != "" {
			used[name] = true
		}
	}
	known, err := db.Query("SELECT name FROM domains")
	if err != nil {
		return
	}
	for _, row := range known {
		if name := db.Str(row, "name"); !used[name] {
			db.Exec("DELETE FROM domains WHERE name = ?", name)
		}
	}
	for name := range used {
		if ctx.Err() != nil {
			return
		}
		if domainDue(name) {
			refreshDomain(ctx, name)
		} else {
			warnDomain(name)
		}
	}
}

func domainDue(name string) bool {
	row, _ := db.QueryRow("SELECT checked_at FROM domains WHERE name = ?", name)
	last, err := time.ParseInLocation(dbTime, db.Str(row, "checked_at"), time.Local)
	return err != nil || time.Since(last) >= domainMaxAge
}

func refreshDomain(ctx context.Context, name string) {
	ctx, cancel := context.WithTimeout(ctx, domainTimeout)
	defer cancel()
	info, err := lookupDomain(ctx, name)
	db.Exec("INSERT OR IGNORE INTO domains (name) VALUES (?)", name)
	switch {
	case err == nil:
		db.Exec("UPDATE domains SET expires = ?, registrar = ?, error = NULL, checked_at = ? WHERE name = ?",
			info.expires.Local().Format(dbTime), info.registrar, netutil.Now(), name)
	case errors.Is(err, errNoDate), errors.Is(err, errNoSuchDomain):
		db.Exec("UPDATE domains SET expires = NULL, registrar = ?, error = ?, checked_at = ? WHERE name = ?",
			info.registrar, err.Error(), netutil.Now(), name)
	default: // no answer: keep what is known and try again in the next round
		db.Exec("UPDATE domains SET error = ? WHERE name = ?", "The registry could not be asked: "+plainError(err), name)
	}
	warnDomain(name)
	events.Publish("monitor", map[string]any{"id": 0})
}

// domainExpiry prefers the date of the registry over the one typed in.
func domainExpiry(row map[string]any) string {
	if s := db.Str(row, "expires"); s != "" {
		return s
	}
	return db.Str(row, "manual_expires")
}

func warnDomain(name string) {
	row, _ := db.QueryRow("SELECT * FROM domains WHERE name = ?", name)
	expires := domainExpiry(row)
	t, err := time.ParseInLocation(dbTime, expires, time.Local)
	if err != nil {
		return
	}
	last := db.Int(row, "alert")
	if db.Str(row, "alert_for") != expires {
		last = noExpiryAlert // renewed: start over
	}
	days := daysLeft(t)
	step := expiryStep(days)
	db.Exec("UPDATE domains SET alert = ?, alert_for = ? WHERE name = ?", min(step, last), expires, name)
	if step < last {
		announceMonitor(0, "offline", expirySeverity(days), fmt.Sprintf("The domain %s %s", name, expiryText(days)))
	}
}

// ---------------------------------------------------------------------------
// Registries
// ---------------------------------------------------------------------------

var registries = struct {
	sync.Mutex
	rdap   map[string]string // top-level domain -> RDAP address
	loaded time.Time
	whois  map[string]string // top-level domain -> WHOIS server
}{whois: map[string]string{}}

func askRegistry(ctx context.Context, name string) (domainInfo, error) {
	tld := name[strings.LastIndex(name, ".")+1:]
	if base := rdapServer(ctx, tld); base != "" {
		info, err := askRDAP(ctx, base, name)
		if err == nil || errors.Is(err, errNoSuchDomain) {
			return info, err
		}
	}
	server, err := whoisServer(ctx, tld)
	if err != nil {
		return domainInfo{}, err
	}
	if server == "" {
		return domainInfo{}, errNoDate
	}
	text, err := askWhois(ctx, server, name)
	if err != nil {
		return domainInfo{}, err
	}
	return parseWhois(text)
}

func getJSON(ctx context.Context, address string) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, domainTimeout/2) // leaves time for WHOIS
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/rdap+json, application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return body, resp.StatusCode, err
}

// rdapServer looks the registry up in the list IANA publishes, read once a week.
func rdapServer(ctx context.Context, tld string) string {
	registries.Lock()
	defer registries.Unlock()
	if time.Since(registries.loaded) > 7*24*time.Hour {
		var list struct {
			Services [][][]string `json:"services"`
		}
		body, status, err := getJSON(ctx, rdapBootstrap)
		if err == nil && status == http.StatusOK && json.Unmarshal(body, &list) == nil {
			registries.rdap, registries.loaded = map[string]string{}, time.Now()
			for _, s := range list.Services {
				if len(s) < 2 || len(s[1]) == 0 {
					continue
				}
				for _, t := range s[0] {
					registries.rdap[t] = strings.TrimSuffix(s[1][0], "/")
				}
			}
		}
	}
	return registries.rdap[tld]
}

func askRDAP(ctx context.Context, base, name string) (domainInfo, error) {
	body, status, err := getJSON(ctx, base+"/domain/"+name)
	if err != nil {
		return domainInfo{}, err
	}
	if status == http.StatusNotFound {
		return domainInfo{}, errNoSuchDomain
	}
	if status != http.StatusOK {
		return domainInfo{}, fmt.Errorf("HTTP %d", status)
	}
	return parseRDAP(body)
}

func parseRDAP(body []byte) (domainInfo, error) {
	var doc struct {
		Events []struct {
			Action string `json:"eventAction"`
			Date   string `json:"eventDate"`
		} `json:"events"`
		Entities []struct {
			Roles []string `json:"roles"`
			VCard []any    `json:"vcardArray"`
		} `json:"entities"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return domainInfo{}, err
	}
	var info domainInfo
	for _, e := range doc.Entities {
		if strings.Contains(strings.Join(e.Roles, " "), "registrar") && len(e.VCard) == 2 {
			fields, _ := e.VCard[1].([]any)
			for _, f := range fields {
				if p, _ := f.([]any); len(p) == 4 && p[0] == "fn" {
					info.registrar, _ = p[3].(string)
				}
			}
		}
	}
	for _, e := range doc.Events {
		if e.Action == "expiration" {
			if t, ok := parseDate(e.Date); ok {
				info.expires = t
				return info, nil
			}
		}
	}
	return info, errNoDate
}

func whoisServer(ctx context.Context, tld string) (string, error) {
	registries.Lock()
	server, known := registries.whois[tld]
	registries.Unlock()
	if known {
		return server, nil
	}
	text, err := askWhois(ctx, ianaWhois, tld)
	if err != nil {
		return "", err
	}
	if m := regexp.MustCompile(`(?m)^whois:[ \t]*(\S+)`).FindStringSubmatch(text); m != nil {
		server = m[1]
	}
	registries.Lock()
	registries.whois[tld] = server
	registries.Unlock()
	return server, nil
}

func askWhois(ctx context.Context, server, query string) (string, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(server, "43"))
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	if _, err := fmt.Fprintf(conn, "%s\r\n", query); err != nil {
		return "", err
	}
	body, err := io.ReadAll(io.LimitReader(conn, 256<<10))
	if len(body) == 0 && err == nil {
		err = errors.New("empty answer")
	}
	return strings.ToValidUTF8(string(body), "?"), err
}

var (
	whoisExpiry = regexp.MustCompile(`(?im)^[ \t]*(?:registry expiry date|registrar registration expiration date|` +
		`(?:domain )?expir(?:y|es|ation|e)(?:[ \t-]*(?:date|on|at|time))?|paid-till|renewal date|valid until)[ \t.]*:[ \t]*(\S.*)$`)
	whoisRegistrar = regexp.MustCompile(`(?im)^[ \t]*(?:sponsoring )?registrar(?: name)?[ \t]*:[ \t]*(\S.*)$`)
	// .tr lists the registrar as a block of its own.
	whoisRegistrarTR = regexp.MustCompile(`(?s)\*\* Registrar:.*?Organization Name[ \t]*:[ \t]*([^\r\n]+)`)
	whoisMissing     = regexp.MustCompile(`(?im)no match|not found|no entries found|no data found|^[ \t]*(?:domain )?status:[ \t]*(?:free|available)`)
)

func parseWhois(text string) (domainInfo, error) {
	var info domainInfo
	for _, re := range []*regexp.Regexp{whoisRegistrar, whoisRegistrarTR} {
		if m := re.FindStringSubmatch(text); m != nil && info.registrar == "" {
			info.registrar = strings.TrimSpace(m[1])
		}
	}
	for _, m := range whoisExpiry.FindAllStringSubmatch(text, -1) {
		if t, ok := parseDate(m[1]); ok {
			info.expires = t
			return info, nil
		}
	}
	if whoisMissing.MatchString(text) {
		return info, errNoSuchDomain
	}
	return info, errNoDate
}

// parseDate reads the date formats registries use. A date without a time lasts
// until the end of that day.
func parseDate(s string) (time.Time, bool) {
	s = strings.TrimRight(strings.TrimSpace(s), ".")
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	day, _, _ := strings.Cut(s, " ")
	for _, layout := range []string{"2006-01-02", "2006-Jan-02", "02-Jan-2006", "2006.01.02", "2006/01/02", "02.01.2006", "02/01/2006", "20060102"} {
		if t, err := time.ParseInLocation(layout, day, time.Local); err == nil {
			return t.Add(24*time.Hour - time.Second), true
		}
	}
	return time.Time{}, false
}
