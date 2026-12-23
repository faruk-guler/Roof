// Package netutil ports functions/ping.php + the CIDR helpers of api.php:
// IP math, parallel ping/port scans and multi-layer hostname discovery.
package netutil

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"fantom/internal/snmpx"
)

func Now() string { return time.Now().Format("2006-01-02 15:04:05") }

// IPToU32 parses a dotted IPv4 address (false-like ok for invalid input).
func IPToU32(s string) (uint32, bool) {
	// "::ffff:10.0.0.1" would parse as well and be stored as a second record of
	// the same address.
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil || strings.Contains(s, ":") {
		return 0, false
	}
	v4 := ip.To4()
	if v4 == nil {
		return 0, false
	}
	return uint32(v4[0])<<24 | uint32(v4[1])<<16 | uint32(v4[2])<<8 | uint32(v4[3]), true
}

func U32ToIP(n uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
}

// CIDROverlap mirrors api.php cidr_overlap(): both networks share the same
// address under the shorter mask.
func CIDROverlap(ip1 string, mask1 int, ip2 string, mask2 int) bool {
	u1, ok1 := IPToU32(ip1)
	u2, ok2 := IPToU32(ip2)
	if !ok1 || !ok2 {
		return false
	}
	minMask := mask1
	if mask2 < minMask {
		minMask = mask2
	}
	if minMask < 0 || minMask > 32 {
		return false
	}
	var m uint32
	if minMask > 0 {
		m = ^uint32(0) << (32 - minMask)
	}
	return u1&m == u2&m
}

// IsHostAddress reports whether ip can be given to a device in the subnet: it is
// inside the range and is neither the network nor the broadcast address (/31
// and /32 have neither).
func IsHostAddress(ip, subnet string, mask int) bool {
	if !CIDROverlap(ip, 32, subnet, mask) {
		return false
	}
	if mask >= 31 {
		return true
	}
	u, _ := IPToU32(ip)
	host := u & (^uint32(0) >> mask)
	return host != 0 && host != ^uint32(0)>>mask
}

// IPRange lists host addresses of a subnet (network/broadcast excluded below
// /31), capped at 4096 entries like the PHP version.
func IPRange(subnet string, mask int) []string {
	if mask < 1 || mask > 32 {
		return nil
	}
	u, ok := IPToU32(subnet)
	if !ok {
		return nil
	}
	hostBits := 32 - mask
	var wildcard uint32
	if hostBits == 32 {
		wildcard = 0xFFFFFFFF
	} else {
		wildcard = (1 << hostBits) - 1
	}
	netIP := u &^ wildcard
	start, end := netIP, netIP+wildcard
	if mask < 31 {
		start = netIP + 1
		end = netIP + wildcard - 1
	}
	if end-start > 4095 {
		end = start + 4095
	}
	ips := make([]string, 0, end-start+1)
	// 64-bit counter: a uint32 wraps to 0 after 255.255.255.255 and never ends.
	for i := uint64(start); i <= uint64(end); i++ {
		ips = append(ips, U32ToIP(uint32(i)))
	}
	return ips
}

// IsPrivate mirrors PHP FILTER_VALIDATE_IP with NO_PRIV_RANGE|NO_RES_RANGE
// inverted: true for private/reserved addresses.
func IsPrivate(ip string) bool {
	u, ok := IPToU32(ip)
	if !ok {
		return false
	}
	switch {
	case u>>24 == 10, // 10/8
		u>>20 == 0xAC1,  // 172.16/12
		u>>16 == 0xC0A8, // 192.168/16
		u>>24 == 127,    // loopback
		u>>16 == 0xA9FE, // 169.254/16 link-local
		u>>24 == 0,      // 0/8
		u>>28 >= 14:     // 224/4 multicast + 240/4 reserved
		return true
	}
	return false
}

var macCleaner = regexp.MustCompile(`[^0-9A-Fa-f]`)

// NormalizeMAC reduces any MAC format to plain uppercase hex.
func NormalizeMAC(mac string) string {
	return strings.ToUpper(macCleaner.ReplaceAllString(mac, ""))
}

var macValid = regexp.MustCompile(`^([0-9A-F]{2}[:-]){5}([0-9A-F]{2})$`)

func ValidMAC(mac string) bool { return macValid.MatchString(mac) }

// ---------------------------------------------------------------------------
// Ping (system ping command, like PHP — no raw socket privileges needed)
// ---------------------------------------------------------------------------

// Limits shared by every scan running at the same time, so parallel scans do
// not start hundreds of ping programs or connections at once.
var (
	pingSlots = make(chan struct{}, 64)
	dialSlots = make(chan struct{}, 256)
)

func PingHost(ip string) bool {
	if _, ok := IPToU32(ip); !ok {
		return false
	}
	pingSlots <- struct{}{}
	defer func() { <-pingSlots }()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "ping", "-n", "1", "-w", "500", ip)
	} else {
		cmd = exec.CommandContext(ctx, "ping", "-c", "1", "-W", "1", ip)
	}
	out, err := cmd.CombinedOutput()
	lower := strings.ToLower(string(out))
	return strings.Contains(lower, "ttl=") || (err == nil && runtime.GOOS != "windows")
}

var (
	errNoReply = errors.New("no reply")
	// "time=12.3 ms", "time<1ms", "süre=12ms": the word is in the language of the system.
	pingTimeRe = regexp.MustCompile(`[=<]\s*(\d+)(?:[.,]\d+)?\s*ms`)
)

// PingTime pings an IPv4 address once and returns the round trip in ms.
func PingTime(ctx context.Context, ip string) (int, error) {
	if _, ok := IPToU32(ip); !ok {
		return 0, errors.New("not an IPv4 address")
	}
	args := []string{"-c", "1", "-W", "2", ip}
	if runtime.GOOS == "windows" {
		args = []string{"-n", "1", "-w", "2000", ip}
	}
	out, err := exec.CommandContext(ctx, "ping", args...).CombinedOutput()
	if errors.Is(err, exec.ErrNotFound) {
		return 0, err
	}
	if ms, ok := readPing(string(out)); ok {
		return ms, nil
	}
	return 0, errNoReply
}

// readPing looks for a reply. Only those carry a TTL: "destination unreachable"
// also comes back as an answer, from a router.
func readPing(out string) (ms int, ok bool) {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(strings.ToLower(line), "ttl=") {
			if m := pingTimeRe.FindStringSubmatch(line); m != nil {
				ms, _ = strconv.Atoi(m[1])
			}
			return ms, true
		}
	}
	return 0, false
}

// PingMultiple runs ping with a 32-worker pool (PHP batch size parity).
func PingMultiple(ips []string) map[string]bool {
	results := make(map[string]bool, len(ips))
	var mu sync.Mutex
	var wg sync.WaitGroup
	queue := make(chan string)
	for w := 0; w < 32; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ip := range queue {
				online := PingHost(ip)
				mu.Lock()
				results[ip] = online
				mu.Unlock()
			}
		}()
	}
	for _, ip := range ips {
		queue <- ip
	}
	close(queue)
	wg.Wait()
	return results
}

// HostnamesMultiple resolves hostnames for many addresses with a 16-worker
// pool. Callers MUST run it outside a database transaction: every probe costs
// up to ~1.5s of DNS/UDP/SNMP round-trips, and holding the single SQLite
// connection that long blocks every other request.
func HostnamesMultiple(ips []string, params snmpx.Params) map[string]string {
	out := make(map[string]string, len(ips))
	if len(ips) == 0 {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	queue := make(chan string)
	for w := 0; w < 16; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ip := range queue {
				name := DeviceHostname(ip, params)
				if name == "" {
					continue
				}
				mu.Lock()
				out[ip] = name
				mu.Unlock()
			}
		}()
	}
	for _, ip := range ips {
		queue <- ip
	}
	close(queue)
	wg.Wait()
	return out
}

// ---------------------------------------------------------------------------
// TCP port scan
// ---------------------------------------------------------------------------

func scanPort(ip string, port int, timeout time.Duration) bool {
	dialSlots <- struct{}{}
	defer func() { <-dialSlots }()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), timeout)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// ScanPortsMultiple scans ip x port targets with a 64-worker pool.
func ScanPortsMultiple(ips []string, ports []int, timeoutMS int) map[string][]int {
	results := make(map[string][]int, len(ips))
	for _, ip := range ips {
		results[ip] = []int{}
	}
	if len(ips) == 0 || len(ports) == 0 {
		return results
	}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	type target struct {
		ip   string
		port int
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	queue := make(chan target, 64)
	for w := 0; w < 64; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range queue {
				if scanPort(t.ip, t.port, timeout) {
					mu.Lock()
					results[t.ip] = append(results[t.ip], t.port)
					mu.Unlock()
				}
			}
		}()
	}
	for _, ip := range ips {
		for _, p := range ports {
			queue <- target{ip, p}
		}
	}
	close(queue)
	wg.Wait()
	for ip := range results {
		sort.Ints(results[ip])
	}
	return results
}

// ---------------------------------------------------------------------------
// Certificates
// ---------------------------------------------------------------------------

// certDomain returns the domain a certificate was issued for, "*.example.com"
// included, or "" when it only carries a product name or an address.
func certDomain(cert *x509.Certificate) string {
	for _, name := range append([]string{cert.Subject.CommonName}, cert.DNSNames...) {
		name = strings.ToLower(strings.TrimSuffix(name, "."))
		plain := strings.TrimPrefix(name, "*.")
		if strings.Contains(plain, ".") && hostValid.MatchString(plain) && net.ParseIP(plain) == nil {
			return name
		}
	}
	return ""
}

// CertDomains reads the certificate behind each address:port and returns its
// domain by address:port. A service that sent no certificate is missing from the
// result. Nobody has to trust the certificate: it is only read for its name.
func CertDomains(targets []string) map[string]string {
	out := make(map[string]string, len(targets))
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	for _, target := range targets {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			dialer := &net.Dialer{Timeout: 3 * time.Second}
			conn, err := tls.DialWithDialer(dialer, "tcp", target, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10})
			if err != nil {
				return
			}
			defer conn.Close()
			if certs := conn.ConnectionState().PeerCertificates; len(certs) > 0 {
				mu.Lock()
				out[target] = certDomain(certs[0])
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

// ---------------------------------------------------------------------------
// Hostname discovery: DNS, then mDNS PTR -> NetBIOS -> SNMP sysName
// ---------------------------------------------------------------------------

var hostSuffix = regexp.MustCompile(`(?i)\.(local|localdomain|lan|home|internal)$`)
var hostValid = regexp.MustCompile(`^[a-zA-Z0-9_\-.]+$`)

func cleanHostname(name, ip string) string {
	name = hostSuffix.ReplaceAllString(strings.TrimSpace(name), "")
	if name == "" || name == ip || !hostValid.MatchString(name) {
		return ""
	}
	return name
}

func mdnsName(ip string) string {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return ""
	}
	rev := parts[3] + "." + parts[2] + "." + parts[1] + "." + parts[0] + ".in-addr.arpa"
	buf := []byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	for _, label := range strings.Split(rev, ".") {
		buf = append(buf, byte(len(label)))
		buf = append(buf, label...)
	}
	buf = append(buf, 0x00, 0x00, 0x0c, 0x00, 0x01) // PTR, IN

	conn, err := net.DialTimeout("udp", ip+":5353", 100*time.Millisecond)
	if err != nil {
		return ""
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(150 * time.Millisecond))
	if _, err := conn.Write(buf); err != nil {
		return ""
	}
	res := make([]byte, 512)
	n, err := conn.Read(res)
	if err != nil || n < 12 {
		return ""
	}
	res = res[:n]
	// Skip header + question name, then qtype/qclass
	pos := 12
	for pos < len(res) && res[pos] != 0 {
		if res[pos]&0xC0 == 0xC0 {
			pos += 2
			break
		}
		pos += int(res[pos]) + 1
	}
	pos += 5 // null label + qtype(2) + qclass(2)
	if pos+10 > len(res) {
		return ""
	}
	// Answer name (may be a compression pointer)
	if res[pos]&0xC0 == 0xC0 {
		pos += 2
	} else {
		for pos < len(res) && res[pos] != 0 {
			pos += int(res[pos]) + 1
		}
		pos++
	}
	if pos+10 > len(res) {
		return ""
	}
	rtype := int(res[pos])<<8 | int(res[pos+1])
	rdlen := int(res[pos+8])<<8 | int(res[pos+9])
	pos += 10
	if rtype != 12 || pos+rdlen > len(res) {
		return ""
	}
	var name strings.Builder
	p := pos
	for p < pos+rdlen && res[p] > 0 {
		l := int(res[p])
		if l&0xC0 == 0xC0 || p+1+l > pos+rdlen {
			break
		}
		name.Write(res[p+1 : p+1+l])
		name.WriteByte('.')
		p += 1 + l
	}
	return cleanHostname(strings.TrimSuffix(name.String(), "."), ip)
}

func netbiosName(ip string) string {
	packet := []byte{0x80, 0x94, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x20}
	packet = append(packet, []byte("CK"+strings.Repeat("A", 30))...)
	packet = append(packet, 0x00, 0x00, 0x21, 0x00, 0x01)

	conn, err := net.DialTimeout("udp", ip+":137", 100*time.Millisecond)
	if err != nil {
		return ""
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(150 * time.Millisecond))
	if _, err := conn.Write(packet); err != nil {
		return ""
	}
	res := make([]byte, 560)
	n, err := conn.Read(res)
	if err != nil || n < 57 {
		return ""
	}
	numNames := int(res[56])
	if numNames == 0 || n < 57+18*numNames {
		return ""
	}
	name := string(bytes.TrimSpace(res[57:72]))
	if !hostValid.MatchString(name) {
		return ""
	}
	return name
}

var lookupAddr = net.LookupAddr

// CleanPTR repairs a reverse DNS answer. A PTR record written without the
// closing dot gets its zone appended: "web.example.org.218.27.194.in-addr.arpa".
// The zone is cut off again; a name that is nothing but the zone is dropped.
func CleanPTR(name string) string {
	name = strings.TrimSuffix(strings.TrimSpace(name), ".")
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".in-addr.arpa") && lower != "in-addr.arpa" {
		return name
	}
	labels := strings.Split(name, ".")
	labels = labels[:len(labels)-2] // in-addr, arpa
	for len(labels) > 0 {
		if _, err := strconv.Atoi(labels[len(labels)-1]); err != nil {
			break
		}
		labels = labels[:len(labels)-1]
	}
	return strings.Join(labels, ".")
}

// dnsName starts a reverse lookup with the DNS server of this machine. The full
// name is kept. The caller limits the wait: Windows does not let a running
// lookup be cancelled.
func dnsName(ip string) <-chan string {
	answer := make(chan string, 1)
	go func() {
		names, _ := lookupAddr(ip)
		for _, name := range names {
			name = CleanPTR(name)
			// Docker writes names of its own into the hosts file.
			if name != "" && name != ip && name != "localhost" && hostValid.MatchString(name) && !strings.HasSuffix(name, ".docker.internal") {
				answer <- name
				return
			}
		}
		answer <- ""
	}()
	return answer
}

// DeviceHostname prefers the name in DNS. Meanwhile an internal device is asked
// itself, in case DNS does not know it; a public one is not, so that no SNMP
// community leaves the internal network. Takes at most about 1.5s.
func DeviceHostname(ip string, params snmpx.Params) string {
	if _, ok := IPToU32(ip); !ok {
		return ""
	}
	limit, dns, own := time.After(1500*time.Millisecond), dnsName(ip), ""
	if IsPrivate(ip) {
		own = ownName(ip, params)
	}
	select {
	case name := <-dns:
		if name != "" {
			return name
		}
	case <-limit:
	}
	return own
}

// ownName: fast UDP probes first, SNMP sysName last.
func ownName(ip string, params snmpx.Params) string {
	if name := mdnsName(ip); name != "" {
		return name
	}
	if name := netbiosName(ip); name != "" {
		return name
	}
	if name := snmpx.SysName(ip, params); name != "" {
		return cleanHostname(name, ip)
	}
	return ""
}
