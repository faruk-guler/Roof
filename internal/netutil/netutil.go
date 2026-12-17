// Package netutil ports functions/ping.php + the CIDR helpers of api.php:
// IP math, parallel ping/port scans and multi-layer hostname discovery.
package netutil

import (
	"bytes"
	"context"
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
	ip := net.ParseIP(strings.TrimSpace(s))
	if ip == nil {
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
	for i := start; i <= end; i++ {
		ips = append(ips, U32ToIP(i))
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

func PingHost(ip string) bool {
	if _, ok := IPToU32(ip); !ok {
		return false
	}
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
// up to ~0.5s of UDP/SNMP round-trips, and holding the single SQLite
// connection that long blocks every other request.
func HostnamesMultiple(ips []string, community string) map[string]string {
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
				name := DeviceHostname(ip, community)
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
// Hostname discovery: mDNS PTR -> NetBIOS -> SNMP sysName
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

// DeviceHostname mirrors getDeviceHostname(): private IPs only, fast UDP
// probes first, SNMP sysName last. Never blocks longer than ~0.5s.
func DeviceHostname(ip, community string) string {
	if _, ok := IPToU32(ip); !ok || !IsPrivate(ip) {
		return ""
	}
	if name := mdnsName(ip); name != "" {
		return name
	}
	if name := netbiosName(ip); name != "" {
		return name
	}
	if name := snmpx.SysName(ip, community, 161); name != "" {
		return cleanHostname(name, ip)
	}
	return ""
}
