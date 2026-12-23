// DNS lookup, like nslookup: the addresses of a name or the name of an address,
// and where each of them is in ROOF. Only the DNS server of this machine is asked.
package api

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"fantom/internal/db"
	"fantom/internal/netutil"
)

func init() {
	register("dns_lookup", dnsLookup)
}

const lookupTimeout = 3 * time.Second

// Replaced in tests. Windows does not stop a DNS question at the deadline, so
// the answer is waited for here.
var nslookup = func(ctx context.Context, q string, reverse bool) []string {
	answer := make(chan []string, 1)
	go func() {
		var list []string
		if reverse {
			list, _ = net.DefaultResolver.LookupAddr(ctx, q)
		} else {
			addrs, _ := net.DefaultResolver.LookupNetIP(ctx, "ip4", q)
			for _, a := range addrs {
				list = append(list, a.Unmap().String())
			}
		}
		answer <- list
	}()
	select {
	case list := <-answer:
		return list
	case <-ctx.Done():
		return nil
	}
}

// homeOf returns the subnet an address belongs to and its record, if any. The
// smallest subnet wins, and the global table before a VRF.
func homeOf(ip string) (subnet, record map[string]any) {
	rows, _ := db.Query("SELECT id, name, subnet, mask FROM subnets ORDER BY mask DESC, TRIM(COALESCE(vrf, '')) != '', id")
	for _, row := range rows {
		if netutil.IsHostAddress(ip, db.Str(row, "subnet"), db.Int(row, "mask")) {
			record, _ = db.QueryRow("SELECT id, hostname FROM ip_addresses WHERE subnet_id = ? AND ip = ?", db.Int(row, "id"), ip)
			return row, record
		}
	}
	return nil, nil
}

func dnsLookup(c *Ctx) {
	q := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(c.Q("q")), "."))
	ctx, cancel := context.WithTimeout(c.R.Context(), lookupTimeout)
	defer cancel()
	type pair struct{ name, ip string }
	pairs := []pair{}
	if addr, err := netip.ParseAddr(q); err == nil {
		if addr.Is4() {
			for _, name := range nslookup(ctx, q, true) {
				pairs = append(pairs, pair{strings.TrimSuffix(name, "."), q})
			}
		}
	} else if len(q) <= 253 && strings.Contains(q, ".") && !strings.ContainsAny(q, " /:@") {
		for _, ip := range nslookup(ctx, q, false) {
			pairs = append(pairs, pair{q, ip})
		}
	}
	answers := []map[string]any{}
	for _, p := range pairs {
		a := map[string]any{"name": p.name, "ip": p.ip}
		if subnet, record := homeOf(p.ip); subnet != nil {
			a["subnet_id"], a["subnet_name"] = db.Int(subnet, "id"), db.Str(subnet, "name")
			a["recorded"], a["hostname"] = record != nil, db.Str(record, "hostname")
		}
		if !slices.ContainsFunc(answers, func(b map[string]any) bool { return b["name"] == a["name"] && b["ip"] == a["ip"] }) {
			answers = append(answers, a)
		}
	}
	c.Success("", map[string]any{"answers": answers})
}
