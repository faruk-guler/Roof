// Monitoring page: availability of web sites, TLS services and TCP ports inside
// and outside the network, and the lifetime of their certificates. The domain
// registrations are in domains.go, the DNS questions in dns.go.
package api

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"fantom/internal/db"
	"fantom/internal/events"
	"fantom/internal/netutil"
)

func init() {
	register("get_monitors", getMonitors)
	register("save_monitor", saveMonitor)
	register("delete_monitor", deleteMonitor)
	register("check_monitor", checkMonitor)
}

const (
	MonitorInterval  = time.Minute
	monitorTimeout   = 10 * time.Second
	certInterval     = time.Hour // certificates change rarely
	monitorWorkers   = 10
	noExpiryAlert    = 99 // last warning step while none was due
	dbTime           = "2006-01-02 15:04:05"
	msgNoInternet    = "No internet connection: public addresses are not being checked"
	msgInternetAgain = "Internet connection is back, public addresses are checked again"
)

// expiryStep returns the warning that is due: 30, 14, 7 or 1 day before the end
// of a certificate or domain, 0 once it has expired.
func expiryStep(days int) int {
	if days < 0 {
		return 0
	}
	for _, step := range []int{1, 7, 14, 30} {
		if days <= step {
			return step
		}
	}
	return noExpiryAlert
}

func expiryText(days int) string {
	switch {
	case days < 0:
		return "has expired"
	case days == 0:
		return "expires within a day"
	}
	return fmt.Sprintf("expires in %d day(s)", days)
}

func expirySeverity(days int) string {
	if days <= 7 {
		return "error"
	}
	return "warn"
}

// Replaced in tests.
var (
	monitorRetryDelay = 5 * time.Second
	haveInternet      = reachInternet
)

// ---------------------------------------------------------------------------
// Checking
// ---------------------------------------------------------------------------

type certInfo struct {
	addr    net.Addr // where it was read
	expires time.Time
	issuer  string
	problem string // "" = valid
}

type siteResult struct {
	up     bool
	err    string
	ms     int
	status int       // HTTP status, 0 when not a web site
	cert   *certInfo // nil = not looked at this time
	answer string    // addresses behind the name
}

// probeSite performs one check. The certificate is judged separately from the
// availability: a site with an expired certificate is up, with a problem.
func probeSite(ctx context.Context, kind, target, expected string, withCert bool) siteResult {
	ctx, cancel := context.WithTimeout(ctx, monitorTimeout)
	defer cancel()
	start := time.Now()
	since := func() int { return int(time.Since(start).Milliseconds()) }

	switch kind {
	case "ping":
		return pingSite(ctx, target)
	case "dns":
		return probeDNS(ctx, target, expected)
	case "tcp":
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
		if err != nil {
			return siteResult{err: plainError(err)}
		}
		defer conn.Close()
		return siteResult{up: true, ms: since(), answer: peerIP(kind, target, conn.RemoteAddr())}
	case "tls":
		cert, err := readCert(ctx, target)
		if err != nil {
			return siteResult{err: plainError(err)}
		}
		return siteResult{up: true, ms: since(), cert: cert, answer: peerIP(kind, target, cert.addr)}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return siteResult{err: "Invalid address"}
	}
	req.Header.Set("User-Agent", "ROOF-monitor")
	var peer net.Addr // of the first connection: a redirect may lead to another server
	if proxy, _ := http.ProxyFromEnvironment(req); proxy == nil {
		req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
			if peer == nil {
				peer = i.Conn.RemoteAddr()
			}
		}}))
	}
	resp, err := monitorClient.Do(req)
	if err != nil {
		return siteResult{err: plainError(err)}
	}
	io.CopyN(io.Discard, resp.Body, 64<<10)
	resp.Body.Close()
	res := siteResult{up: answersOK(resp.StatusCode), ms: since(), status: resp.StatusCode, answer: peerIP(kind, target, peer)}
	if !res.up {
		res.err = fmt.Sprintf("The server answered with HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	if u, _ := url.Parse(target); withCert && u.Scheme == "https" {
		port := u.Port()
		if port == "" {
			port = "443"
		}
		if cert, err := readCert(ctx, net.JoinHostPort(u.Hostname(), port)); err == nil {
			res.cert = cert
		}
	}
	return res
}

// peerIP is the address that answered for a name, "" when the target is an
// address already.
func peerIP(kind, target string, peer net.Addr) string {
	if tcp, ok := peer.(*net.TCPAddr); ok && net.ParseIP(targetHost(kind, target)) == nil {
		return tcp.IP.String()
	}
	return ""
}

func pingSite(ctx context.Context, host string) siteResult {
	addrs, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
	if err != nil {
		return siteResult{err: plainError(err)}
	}
	ip, answer := addrs[0].String(), ""
	if ip != host {
		answer = ip
	}
	ms, err := netutil.PingTime(ctx, ip)
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return siteResult{err: "The ping command is missing on the ROOF server"}
	case err != nil:
		return siteResult{err: "No answer to ping (switched off, or it blocks ping)", answer: answer}
	}
	return siteResult{up: true, ms: ms, answer: answer}
}

// monitorClient does not verify certificates: readCert reports on them, and
// nothing confidential is ever sent.
var monitorClient = &http.Client{Transport: &http.Transport{
	Proxy:             http.ProxyFromEnvironment,
	TLSClientConfig:   &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10},
	ForceAttemptHTTP2: true,
	DisableKeepAlives: true,
}}

// answersOK: a page that asks for a login or turns robots away is still up.
func answersOK(status int) bool {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed, http.StatusTooManyRequests:
		return true
	}
	return status < 400
}

func readCert(ctx context.Context, addr string) (*certInfo, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	d := tls.Dialer{Config: &tls.Config{ServerName: host, InsecureSkipVerify: true, MinVersion: tls.VersionTLS10}}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	chain := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(chain) == 0 {
		return nil, errors.New("no certificate")
	}
	leaf := chain[0]
	info := &certInfo{addr: conn.RemoteAddr(), expires: leaf.NotAfter, issuer: leaf.Issuer.CommonName}
	if len(leaf.Issuer.Organization) > 0 {
		info.issuer = leaf.Issuer.Organization[0]
	}
	pool := x509.NewCertPool()
	for _, c := range chain[1:] {
		pool.AddCert(c)
	}
	now := time.Now()
	switch {
	case now.After(leaf.NotAfter):
		info.problem = "Expired"
	case now.Before(leaf.NotBefore):
		info.problem = "Not valid yet"
	case leaf.VerifyHostname(host) != nil:
		info.problem = "Issued for another name"
		if len(leaf.DNSNames) > 0 {
			info.problem += " (" + shortList(leaf.DNSNames) + ")"
		}
	default:
		if _, err := leaf.Verify(x509.VerifyOptions{Intermediates: pool}); err != nil {
			info.problem = "Not trusted (self-signed or incomplete chain)"
		}
	}
	return info, nil
}

// plainError turns a network error into something a person can act on.
func plainError(err error) string {
	var dns *net.DNSError
	var netErr net.Error
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return "The name could not be found (DNS)"
	case errors.As(err, &netErr) && netErr.Timeout(), errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("No answer within %d seconds", int(monitorTimeout.Seconds()))
	}
	// By number: the text of system errors is in the language of the system.
	// The large numbers are the Windows ones, which package syscall does not map.
	var errno syscall.Errno
	if errors.As(err, &errno) {
		switch errno {
		case syscall.ECONNREFUSED, 10061:
			return "The connection was refused"
		case syscall.ECONNRESET, 10054:
			return "The server closed the connection"
		case syscall.ENETUNREACH, syscall.EHOSTUNREACH, 10051, 10065:
			return "The address cannot be reached"
		case syscall.ETIMEDOUT, 10060:
			return "No answer from the address"
		}
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	msg := []rune(err.Error())
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return string(msg)
}

// daysLeft returns the full days left (negative once expired).
func daysLeft(expires time.Time) int {
	return int(math.Floor(time.Until(expires).Hours() / 24))
}

// ---------------------------------------------------------------------------
// The minute round
// ---------------------------------------------------------------------------

func probeAll(ctx context.Context, rows []map[string]any) []siteResult {
	out := make([]siteResult, len(rows))
	var wg sync.WaitGroup
	slots := make(chan struct{}, monitorWorkers)
	for i, row := range rows {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			out[i] = probeSite(ctx, db.Str(row, "kind"), db.Str(row, "target"), db.Str(row, "expected"), certDue(row))
		})
	}
	wg.Wait()
	return out
}

func certDue(row map[string]any) bool {
	last, err := time.ParseInLocation(dbTime, db.Str(row, "cert_checked"), time.Local)
	return err != nil || time.Since(last) >= certInterval
}

// CheckMonitors checks every entry. A failure is confirmed by a second try, and
// when nothing on the internet answers the fault is ours: one message instead
// of an alarm per site.
func CheckMonitors(ctx context.Context) {
	rows, err := db.Query("SELECT * FROM monitors WHERE kind != 'domain' ORDER BY id")
	if err != nil || len(rows) == 0 {
		return
	}
	results := probeAll(ctx, rows)

	failed := []int{}
	again := []map[string]any{}
	for i, res := range results {
		if !res.up {
			failed = append(failed, i)
			again = append(again, rows[i])
		}
	}
	if len(failed) > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(monitorRetryDelay):
		}
		for i, res := range probeAll(ctx, again) {
			results[failed[i]] = res
		}
	}

	publicUp, publicDown := false, map[int]bool{}
	for i, res := range results {
		if isInternalTarget(ctx, db.Str(rows[i], "kind"), db.Str(rows[i], "target")) {
			continue
		}
		if res.up {
			publicUp = true
		} else {
			publicDown[i] = true
		}
	}
	online := publicUp || len(publicDown) == 0 || haveInternet(ctx)
	if ctx.Err() != nil {
		return // shutting down: the checks were cut short
	}
	if publicUp || len(publicDown) > 0 {
		noteInternet(online)
	}
	for i, row := range rows {
		if !online && publicDown[i] {
			continue
		}
		storeResult(db.Int(row, "id"), results[i])
	}
}

func targetHost(kind, target string) string {
	if kind == "domain" || kind == "ping" {
		return target
	}
	if kind == "dns" {
		name, _, _ := strings.Cut(target, "@")
		return name
	}
	if kind == "site" {
		if u, err := url.Parse(target); err == nil {
			return u.Hostname()
		}
		return ""
	}
	host, _, _ := net.SplitHostPort(target)
	return host
}

func isInternalTarget(ctx context.Context, kind, target string) bool {
	host := targetHost(kind, target)
	if kind == "dns" { // the server is what has to be reached
		_, host, _ = strings.Cut(target, "@")
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
	}
	if net.ParseIP(host) != nil {
		return netutil.IsPrivate(host)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupHost(ctx, host)
	return err == nil && len(addrs) > 0 && (netutil.IsPrivate(addrs[0]) || addrs[0] == "::1")
}

// reachInternet opens (and closes) a connection to two public DNS services. It
// is asked only when every public site has failed.
func reachInternet(ctx context.Context) bool {
	for _, addr := range []string{"1.1.1.1:443", "8.8.8.8:443"} {
		if conn, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp", addr); err == nil {
			conn.Close()
			return true
		}
	}
	return false
}

var (
	internetMu   sync.Mutex
	internetLost bool
)

func noteInternet(online bool) {
	internetMu.Lock()
	changed := internetLost == online
	internetLost = !online
	internetMu.Unlock()
	if !changed {
		return
	}
	if online {
		announceMonitor(0, "active", "info", msgInternetAgain)
	} else {
		announceMonitor(0, "offline", "error", msgNoInternet)
	}
}

func announceMonitor(id int, status, severity, message string) {
	LogEvent("alarm", "monitor", severity, "", 0, 0, message)
	events.Publish("monitor", map[string]any{"id": id, "status": status, "severity": severity, "message": message})
}

// storeResult saves a check and announces what changed since the last one.
func storeResult(id int, res siteResult) {
	row, _ := db.QueryRow("SELECT * FROM monitors WHERE id = ?", id)
	if row == nil {
		return // deleted meanwhile
	}
	now, name := netutil.Now(), db.Str(row, "name")
	before, state := db.Str(row, "state"), "down"
	if res.up {
		state = "up"
	}
	answer := res.answer
	if answer == "" && !res.up && db.Str(row, "kind") != "dns" {
		answer = db.Str(row, "answer") // still tells which server is down
	}
	changedAt := db.Str(row, "changed_at")
	if before != state {
		changedAt = now
	}
	db.Exec(`UPDATE monitors SET state = ?, error = ?, response_ms = ?, http_status = ?, answer = ?, checked_at = ?, changed_at = ? WHERE id = ?`,
		state, res.err, res.ms, res.status, answer, now, changedAt, id)
	switch {
	case before != "down" && state == "down":
		announceMonitor(id, "offline", "error", fmt.Sprintf("%s is down: %s", name, res.err))
	case before == "down" && state == "up":
		announceMonitor(id, "active", "info", name+" is up again")
	}

	if res.cert != nil {
		storeCert(row, name, *res.cert, now)
	}
	events.Publish("monitor", map[string]any{"id": id})
}

func storeCert(row map[string]any, name string, cert certInfo, now string) {
	days := daysLeft(cert.expires)
	step := expiryStep(days)
	expires := cert.expires.Local().Format(dbTime)
	last := db.Int(row, "cert_alert")
	if expires != db.Str(row, "cert_expires") {
		last = noExpiryAlert // a new certificate starts over
	}
	db.Exec(`UPDATE monitors SET cert_expires = ?, cert_issuer = ?, cert_problem = ?, cert_checked = ?, cert_alert = ? WHERE id = ?`,
		expires, cert.issuer, cert.problem, now, min(step, last), db.Int(row, "id"))

	if step < last {
		announceMonitor(db.Int(row, "id"), "offline", expirySeverity(days), name+": the certificate "+expiryText(days))
	}
	if cert.problem != "" && cert.problem != "Expired" && cert.problem != db.Str(row, "cert_problem") {
		announceMonitor(db.Int(row, "id"), "offline", "warn", fmt.Sprintf("%s: certificate problem: %s", name, cert.problem))
	}
}

// ---------------------------------------------------------------------------
// API
// ---------------------------------------------------------------------------

func getMonitors(c *Ctx) {
	rows, err := db.Query("SELECT * FROM monitors ORDER BY name COLLATE NOCASE")
	if err != nil {
		c.Error("Could not load monitors")
		return
	}
	attachTags("monitor", rows...)
	attachHosts(rows)
	for _, row := range rows {
		row["cert_days"] = nil
		if t, err := time.ParseInLocation(dbTime, db.Str(row, "cert_expires"), time.Local); err == nil {
			row["cert_days"] = daysLeft(t)
		}
		addDomain(row)
		row["network"] = networkOf(row)
	}
	internetMu.Lock()
	lost := internetLost
	internetMu.Unlock()
	c.Success("", map[string]any{"monitors": rows, "addresses": watchedAddresses(), "switches": monitoredSwitches(), "internet_lost": lost && len(rows) > 0})
}

// watchedAddresses lists the addresses of the subnets with "Watch this address".
func watchedAddresses() []map[string]any {
	rows, _ := db.Query(`SELECT i.*, s.name AS subnet_name,
		CASE WHEN i.reachable = 1 THEN 'up'
			WHEN i.reachable = 0 AND (i.status != 'reserved' OR i.last_seen IS NOT NULL) THEN 'down'
			ELSE 'new' END AS state
		FROM ip_addresses i JOIN subnets s ON s.id = i.subnet_id WHERE i.watch = 1 ORDER BY i.id`)
	attachTags("ip", rows...)
	attachMonitors(rows)
	for _, row := range rows {
		row["network"] = "public"
		if netutil.IsPrivate(db.Str(row, "ip")) {
			row["network"] = "internal"
		}
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	return rows
}

// monitorIPs lists the addresses a monitor leads to, as far as they are known.
func monitorIPs(row map[string]any) []string {
	kind := db.Str(row, "kind")
	if host := targetHost(kind, db.Str(row, "target")); kind != "dns" && net.ParseIP(host) != nil {
		return []string{host}
	}
	if answer := db.Str(row, "answer"); answer != "" {
		return strings.Split(answer, ", ")
	}
	return nil
}

// attachHosts adds the addresses of each monitor with their inventory records.
func attachHosts(monitors []map[string]any) {
	ips := []any{}
	for _, m := range monitors {
		for _, ip := range monitorIPs(m) {
			ips = append(ips, ip)
		}
	}
	if len(ips) == 0 {
		return
	}
	records, _ := db.Query(`SELECT i.*, s.name AS subnet_name, (SELECT name FROM devices WHERE ip_id = i.id ORDER BY id LIMIT 1) AS device_name
		FROM ip_addresses i JOIN subnets s ON s.id = i.subnet_id
		WHERE i.ip IN (?`+strings.Repeat(", ?", len(ips)-1)+") ORDER BY s.mask, i.id DESC", ips...)
	attachTags("ip", records...)
	attachMonitors(records)
	byIP := map[string]map[string]any{}
	for _, r := range records {
		byIP[db.Str(r, "ip")] = r // the smallest subnet comes last and wins
	}
	for _, m := range monitors {
		hosts := []map[string]any{}
		for _, ip := range monitorIPs(m) {
			host := map[string]any{"ip": ip}
			if r := byIP[ip]; r != nil {
				host["record"] = r
			}
			hosts = append(hosts, host)
		}
		m["hosts"] = hosts
	}
}

// attachMonitors adds to addresses the monitors that lead to them.
func attachMonitors(addresses []map[string]any) {
	if len(addresses) == 0 {
		return
	}
	rows, _ := db.Query("SELECT id, name, kind, target, answer, state FROM monitors WHERE kind != 'domain' ORDER BY name COLLATE NOCASE, id")
	byIP := map[string][]map[string]any{}
	for _, m := range rows {
		for _, ip := range monitorIPs(m) {
			byIP[ip] = append(byIP[ip], map[string]any{"id": m["id"], "name": m["name"], "kind": m["kind"], "state": m["state"]})
		}
	}
	for _, a := range addresses {
		if list := byIP[db.Str(a, "ip")]; list != nil {
			a["monitors"] = list
		}
	}
}

// networkOf tells whether a server is inside or outside; "" while the address
// behind its name is not known.
func networkOf(row map[string]any) string {
	ip := net.ParseIP(targetHost(db.Str(row, "kind"), db.Str(row, "target")))
	if ip == nil {
		ip = net.ParseIP(db.Str(row, "answer"))
	}
	switch {
	case ip == nil:
		return ""
	case ip.IsPrivate(), ip.IsLoopback(), ip.IsLinkLocalUnicast(), netutil.IsPrivate(ip.String()):
		return "internal"
	}
	return "public"
}

// addDomain adds what is known about the registration behind the address.
func addDomain(row map[string]any) {
	name := monitorDomain(row)
	row["domain"] = name
	if name == "" {
		return
	}
	d, _ := db.QueryRow("SELECT * FROM domains WHERE name = ?", name)
	expires := domainExpiry(d)
	row["domain_expires"], row["domain_registrar"], row["domain_error"] = expires, db.Str(d, "registrar"), db.Str(d, "error")
	manual, _, _ := strings.Cut(db.Str(d, "manual_expires"), " ")
	row["domain_manual"], row["domain_days"] = manual, nil
	if t, err := time.ParseInLocation(dbTime, expires, time.Local); err == nil {
		row["domain_days"] = daysLeft(t)
	}
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)

// normalizeTarget checks what the user typed and returns the stored form.
func normalizeTarget(kind, input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" || len(input) > 500 {
		return "", errors.New("Address is required")
	}
	badHost := errors.New("Invalid address")
	validHost := func(h string) bool { return hostRe.MatchString(h) || net.ParseIP(h) != nil }

	if kind == "domain" {
		if _, rest, ok := strings.Cut(input, "://"); ok {
			input = rest
		}
		input, _, _ = strings.Cut(input, "/")
		if name := registeredDomain(input); name != "" && validHost(name) {
			return name, nil
		}
		return "", errors.New("This is not a public domain name")
	}
	if kind == "site" {
		if !strings.Contains(input, "://") {
			input = "https://" + input
		}
		u, err := url.Parse(input)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !validHost(u.Hostname()) {
			return "", badHost
		}
		if u.User != nil {
			return "", errors.New("Remove the username and password from the address")
		}
		u.Fragment = ""
		u.Host = strings.ToLower(u.Host)
		if u.Path == "/" {
			u.Path = ""
		}
		return u.String(), nil
	}

	if kind == "ping" {
		if u, err := url.Parse(input); err == nil && u.Hostname() != "" {
			input = u.Hostname() // a pasted web address
		}
		if ip := net.ParseIP(input); ip != nil && ip.To4() == nil {
			return "", errors.New("Ping works with IPv4 addresses only")
		}
		if !validHost(input) {
			return "", errors.New("Enter an IP address or a name, without a port")
		}
		return strings.ToLower(input), nil
	}

	if kind == "dns" {
		name, server, _ := strings.Cut(input, "@")
		name = strings.TrimSuffix(strings.TrimSpace(name), ".")
		if !hostRe.MatchString(name) || net.ParseIP(name) != nil {
			return "", errors.New("Enter the name to look up, for example erp.company.local")
		}
		server = strings.TrimSpace(server)
		if host, port, err := net.SplitHostPort(server); err == nil {
			n, err := strconv.Atoi(port)
			if err != nil || n < 1 || n > 65535 || !validHost(host) {
				return "", errors.New("Invalid DNS server")
			}
			if n == 53 {
				server = host
			}
		} else if !validHost(server) {
			return "", errors.New("Enter the IP address of the DNS server")
		}
		return strings.ToLower(name + "@" + server), nil
	}

	host, port, err := net.SplitHostPort(input)
	if err != nil {
		if kind == "tcp" {
			return "", errors.New("Add the port as well, for example 203.0.113.5:22")
		}
		host, port = strings.Trim(input, "[]"), "443"
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || !validHost(host) {
		return "", badHost
	}
	return net.JoinHostPort(strings.ToLower(host), port), nil
}

func saveMonitor(c *Ctx) {
	id := c.Int("id")
	kind := c.Str("kind")
	if kind != "site" && kind != "tls" && kind != "tcp" && kind != "ping" && kind != "dns" && kind != "domain" {
		c.Error("Invalid type")
		return
	}
	input, expected := c.Str("target"), ""
	if kind == "dns" {
		input += "@" + c.Str("dns_server")
		ips, err := parseAddrs(c.Str("expected"))
		if err != nil {
			c.Error(err.Error())
			return
		}
		expected = joinAddrs(ips)
	}
	target, err := normalizeTarget(kind, input)
	if err != nil {
		c.Error(err.Error())
		return
	}
	domain, manual := registeredDomain(targetHost(kind, target)), ""
	if day := c.Str("domain_expires"); day != "" && domain != "" {
		t, err := time.ParseInLocation("2006-01-02", day, time.Local)
		if err != nil {
			c.Error("Invalid expiry date")
			return
		}
		manual = t.Format("2006-01-02") + " 23:59:59"
	}
	name := strings.TrimSpace(c.Str("name"))
	if name == "" {
		name = targetHost(kind, target)
	}
	if row, _ := db.QueryRow("SELECT name FROM monitors WHERE kind = ? AND target = ? AND id != ?", kind, target, id); row != nil {
		c.Error(fmt.Sprintf("This address is already in the list (%s)", db.Str(row, "name")))
		return
	}

	if kind == "ping" {
		if row, _ := db.QueryRow("SELECT s.name FROM ip_addresses i JOIN subnets s ON s.id = i.subnet_id WHERE i.watch = 1 AND i.ip = ?", target); row != nil {
			c.Error(fmt.Sprintf("This address is already watched (subnet %s)", db.Str(row, "name")))
			return
		}
	}

	verb, isNew, tags := "added", id == 0, ""
	if id == 0 {
		res, err := db.Exec("INSERT INTO monitors (name, kind, target, expected) VALUES (?, ?, ?, ?)", name, kind, target, expected)
		if err != nil {
			c.Error("Could not save the monitor")
			return
		}
		newID, _ := res.LastInsertId()
		id = int(newID)
		tags, err = c.saveTags("monitor", id)
		c.Audit(0, name, target, tags)
	} else {
		old, _ := db.QueryRow("SELECT * FROM monitors WHERE id = ?", id)
		if old == nil {
			c.Error("Monitor not found")
			return
		}
		if db.Str(old, "target") != target || db.Str(old, "kind") != kind {
			// Another address: what is known about the old one no longer applies.
			_, err = db.Exec(`UPDATE monitors SET name = ?, kind = ?, target = ?, expected = ?, state = 'new', answer = '', error = NULL, cert_expires = NULL,
				cert_issuer = NULL, cert_problem = NULL, cert_checked = NULL, cert_alert = ? WHERE id = ?`, name, kind, target, expected, noExpiryAlert, id)
		} else {
			_, err = db.Exec("UPDATE monitors SET name = ?, expected = ? WHERE id = ?", name, expected, id)
		}
		if err != nil {
			c.Error("Could not save the monitor")
			return
		}
		verb = "updated"
		tags, err = c.saveTags("monitor", id)
		c.Audit(0, name, change("name", db.Str(old, "name"), name), change("address", db.Str(old, "target"), target),
			change("expected IP", db.Str(old, "expected"), expected), tags)
	}
	if err != nil {
		c.Error(msgTagsNotSaved)
		return
	}
	if domain != "" {
		db.Exec("INSERT OR IGNORE INTO domains (name) VALUES (?)", domain)
		if manual != "" || (!isNew && c.Has("domain_expires")) { // a new entry without a date keeps the one of its neighbours
			db.Exec("UPDATE domains SET manual_expires = NULLIF(?, '') WHERE name = ?", manual, domain)
		}
		if domainDue(domain) {
			startDomainCheck(domain)
		} else {
			warnDomain(domain)
		}
	}
	if kind != "domain" {
		storeResult(id, probeSite(c.R.Context(), kind, target, expected, true))
	}
	c.Success(fmt.Sprintf("Monitor %s", verb), map[string]any{"id": id})
}

func checkMonitor(c *Ctx) {
	row, _ := db.QueryRow("SELECT * FROM monitors WHERE id = ?", c.Int("id"))
	if row == nil {
		c.Error("Monitor not found")
		return
	}
	domain := monitorDomain(row)
	if domain != "" {
		startDomainCheck(domain)
	}
	if db.Str(row, "kind") == "domain" {
		c.Audit(0, db.Str(row, "name"))
		c.Success("Asking the registry of "+domain, nil)
		return
	}
	res := probeSite(c.R.Context(), db.Str(row, "kind"), db.Str(row, "target"), db.Str(row, "expected"), true)
	storeResult(db.Int(row, "id"), res)
	c.Audit(0, db.Str(row, "name"))
	if res.up {
		c.Success(fmt.Sprintf("%s is up (%d ms)", db.Str(row, "name"), res.ms), nil)
	} else {
		c.Success(db.Str(row, "name")+" is down: "+res.err, nil)
	}
}

func deleteMonitor(c *Ctx) {
	id := c.Int("id")
	name := nameOf("monitors", id)
	if name == "" {
		c.Error("Monitor not found")
		return
	}
	if err := execAll(id, "DELETE FROM monitors WHERE id = ?"); err != nil {
		c.Error("Could not delete the monitor")
		return
	}
	c.Audit(0, name)
	c.Success("Monitor deleted", nil)
}
