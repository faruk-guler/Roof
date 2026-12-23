package netutil

import (
	"context"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// NeighborMACs reads this machine's ARP table: ip -> "AA:BB:CC:DD:EE:FF".
// Only hosts on the same network segment are in it; a ping or a port probe
// adds them, so it is read right after a scan. Addresses behind a router never
// appear, their MAC stays with that router (SNMP button).
func NeighborMACs() map[string]string {
	var out []byte
	if runtime.GOOS == "windows" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, _ = exec.CommandContext(ctx, "arp", "-a").Output()
	} else {
		out, _ = os.ReadFile("/proc/net/arp")
	}
	found := parseNeighbors(string(out))
	// This machine is not in its own ARP table: its cards give its MACs.
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if len(iface.HardwareAddr) != 6 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
				found[ipn.IP.To4().String()] = strings.ToUpper(iface.HardwareAddr.String())
			}
		}
	}
	return found
}

var neighborLine = regexp.MustCompile(`(\d{1,3}(?:\.\d{1,3}){3})\s.*?\b([0-9A-Fa-f]{2}(?:[:-][0-9A-Fa-f]{2}){5})\b`)

// parseNeighbors reads "arp -a" (Windows, any language) and /proc/net/arp
// (Linux). Empty, broadcast and multicast entries are skipped.
func parseNeighbors(out string) map[string]string {
	found := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		m := neighborLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if _, ok := IPToU32(m[1]); !ok {
			continue
		}
		mac := strings.ToUpper(strings.ReplaceAll(m[2], "-", ":"))
		switch {
		case mac == "00:00:00:00:00:00", mac == "FF:FF:FF:FF:FF:FF",
			strings.HasPrefix(mac, "01:00:5E"), strings.HasPrefix(mac, "33:33"):
			continue
		}
		found[m[1]] = mac
	}
	return found
}
