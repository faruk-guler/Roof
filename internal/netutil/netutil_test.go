package netutil

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"testing"
	"time"

	"fantom/internal/snmpx"
)

// The scanner's address math is the part of the codebase that silently produces
// wrong inventories when it is off by one, and it is pure enough to test without
// touching the network.

func TestIPToU32RoundTrip(t *testing.T) {
	for _, ip := range []string{"0.0.0.0", "10.1.2.3", "192.168.255.254", "255.255.255.255"} {
		u, ok := IPToU32(ip)
		if !ok {
			t.Fatalf("%s was rejected", ip)
		}
		if got := U32ToIP(u); got != ip {
			t.Errorf("round trip %s -> %d -> %s", ip, u, got)
		}
	}
	for _, bad := range []string{"", "10.0.0", "10.0.0.256", "fe80::1", "::ffff:10.0.0.1", "not-an-ip"} {
		if _, ok := IPToU32(bad); ok {
			t.Errorf("%q should not parse as IPv4", bad)
		}
	}
}

func TestIPRange(t *testing.T) {
	cases := []struct {
		subnet string
		mask   int
		first  string
		last   string
		count  int
	}{
		{"10.0.0.0", 24, "10.0.0.1", "10.0.0.254", 254}, // network + broadcast excluded
		{"192.168.1.128", 25, "192.168.1.129", "192.168.1.254", 126},
		{"10.0.0.0", 30, "10.0.0.1", "10.0.0.2", 2},
		{"10.0.0.0", 31, "10.0.0.0", "10.0.0.1", 2},                      // RFC 3021: both usable
		{"10.0.0.1", 32, "10.0.0.1", "10.0.0.1", 1},                      // host route
		{"255.255.255.255", 32, "255.255.255.255", "255.255.255.255", 1}, // must not wrap around
		{"255.255.255.254", 31, "255.255.255.254", "255.255.255.255", 2},
		{"10.0.0.0", 8, "10.0.0.1", "10.0.16.0", 4096}, // capped like the PHP version
	}
	for _, c := range cases {
		got := IPRange(c.subnet, c.mask)
		if len(got) != c.count {
			t.Errorf("%s/%d: %d addresses, want %d", c.subnet, c.mask, len(got), c.count)
			continue
		}
		if got[0] != c.first || got[len(got)-1] != c.last {
			t.Errorf("%s/%d: range %s..%s, want %s..%s",
				c.subnet, c.mask, got[0], got[len(got)-1], c.first, c.last)
		}
	}
	// A host address instead of a network address must still be masked down.
	if got := IPRange("10.0.0.7", 24); len(got) != 254 || got[0] != "10.0.0.1" {
		t.Errorf("unaligned network not masked: %v", got[:1])
	}
	for _, mask := range []int{0, -1, 33} {
		if got := IPRange("10.0.0.0", mask); got != nil {
			t.Errorf("mask %d should be rejected, got %d addresses", mask, len(got))
		}
	}
}

func TestCIDROverlap(t *testing.T) {
	inside := [][2]struct {
		ip  string
		msk int
	}{
		{{"10.0.0.5", 32}, {"10.0.0.0", 24}},
		{{"192.168.1.1", 32}, {"192.168.0.0", 23}},
		{{"10.0.0.0", 24}, {"10.0.0.0", 16}},
	}
	for _, c := range inside {
		if !CIDROverlap(c[0].ip, c[0].msk, c[1].ip, c[1].msk) {
			t.Errorf("%s/%d should overlap %s/%d", c[0].ip, c[0].msk, c[1].ip, c[1].msk)
		}
	}
	outside := [][2]struct {
		ip  string
		msk int
	}{
		{{"10.0.1.5", 32}, {"10.0.0.0", 24}},
		{{"192.168.2.1", 32}, {"192.168.0.0", 23}},
		{{"bogus", 32}, {"10.0.0.0", 24}},
	}
	for _, c := range outside {
		if CIDROverlap(c[0].ip, c[0].msk, c[1].ip, c[1].msk) {
			t.Errorf("%s/%d must not overlap %s/%d", c[0].ip, c[0].msk, c[1].ip, c[1].msk)
		}
	}
}

func TestIsHostAddress(t *testing.T) {
	for _, c := range []struct {
		ip, subnet string
		mask       int
		want       bool
	}{
		{"10.0.0.1", "10.0.0.0", 24, true}, {"10.0.0.254", "10.0.0.0", 24, true},
		{"10.0.0.0", "10.0.0.0", 24, false}, {"10.0.0.255", "10.0.0.0", 24, false},
		{"10.0.1.0", "10.0.0.0", 16, true}, {"10.0.0.0", "10.0.0.0", 31, true},
		{"10.0.0.7", "10.0.0.7", 32, true}, {"10.0.1.1", "10.0.0.0", 24, false},
	} {
		if got := IsHostAddress(c.ip, c.subnet, c.mask); got != c.want {
			t.Errorf("IsHostAddress(%s, %s/%d) = %v", c.ip, c.subnet, c.mask, got)
		}
	}
}

func TestNamesComeFromDNSFirst(t *testing.T) {
	defer func(old func(string) ([]string, error)) { lookupAddr = old }(lookupAddr)
	for _, ip := range []string{"192.0.2.1", "127.0.0.9"} { // public, internal
		for want, answer := range map[string][]string{
			"srv-dosya.kurum.local": {"host.docker.internal.", "srv-dosya.kurum.local."},
			"mail.example.org":      {"mail.example.org."},
		} {
			lookupAddr = func(string) ([]string, error) { return answer, nil }
			if got := DeviceHostname(ip, snmpx.Params{Port: 1}); got != want {
				t.Errorf("%s: name = %q, want %q", ip, got, want)
			}
		}
	}
	lookupAddr = func(string) ([]string, error) { return nil, errors.New("no such host") }
	if got := DeviceHostname("192.0.2.1", snmpx.Params{}); got != "" {
		t.Errorf("name = %q", got)
	}
	lookupAddr = func(string) ([]string, error) { time.Sleep(4 * time.Second); return []string{"late."}, nil }
	start := time.Now()
	if got := DeviceHostname("192.0.2.1", snmpx.Params{}); got != "" || time.Since(start) > 2500*time.Millisecond {
		t.Errorf("a DNS server that does not answer: %q after %v", got, time.Since(start))
	}
}

func TestIsPrivate(t *testing.T) {
	private := []string{"10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"127.0.0.1", "169.254.9.9", "224.0.0.1", "0.0.0.0"}
	for _, ip := range private {
		if !IsPrivate(ip) {
			t.Errorf("%s should count as private/reserved", ip)
		}
	}
	public := []string{"8.8.8.8", "172.15.0.1", "172.32.0.1", "192.167.1.1", "1.1.1.1", "11.0.0.1"}
	for _, ip := range public {
		if IsPrivate(ip) {
			t.Errorf("%s should count as public", ip)
		}
	}
	if IsPrivate("fe80::1") || IsPrivate("nonsense") {
		t.Error("non-IPv4 input must not be treated as private")
	}
}

func TestMACHelpers(t *testing.T) {
	if got := NormalizeMAC("aa:bb-cc dd.ee:ff"); got != "AABBCCDDEEFF" {
		t.Errorf("NormalizeMAC = %s", got)
	}
	// ValidMAC is uppercase-only and requires separators, while NormalizeMAC
	// strips them: callers must uppercase first, which is what save_ip does
	// before validating the user's input.
	for _, ok := range []string{"AA:BB:CC:DD:EE:FF", "AA-BB-CC-DD-EE-FF"} {
		if !ValidMAC(ok) {
			t.Errorf("%s should be a valid MAC", ok)
		}
	}
	for _, bad := range []string{"aa:bb:cc:dd:ee:ff", "AABBCCDDEEFF", "AA:BB:CC:DD:EE", "GG:BB:CC:DD:EE:FF", ""} {
		if ValidMAC(bad) {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestHostnamesMultipleEmptyInput(t *testing.T) {
	// No addresses means no probes at all, so this must return instantly.
	if got := HostnamesMultiple(nil, snmpx.Params{}); len(got) != 0 {
		t.Errorf("expected an empty map, got %v", got)
	}
}

func TestCertDomain(t *testing.T) {
	for _, c := range []struct {
		cn   string
		sans []string
		want string
	}{
		{"*.Example.org", []string{"example.org"}, "*.example.org"},
		{"", []string{"192.0.2.1", "www.example.org"}, "www.example.org"},
		{"192.168.1.1", nil, ""}, {"localhost", nil, ""}, {"TRAEFIK DEFAULT CERT", nil, ""}, {"Router v1.2", nil, ""},
	} {
		cert := &x509.Certificate{Subject: pkix.Name{CommonName: c.cn}, DNSNames: c.sans}
		if got := certDomain(cert); got != c.want {
			t.Errorf("%q %v = %q, want %q", c.cn, c.sans, got, c.want)
		}
	}
}
