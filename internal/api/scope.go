package api

import (
	"strings"

	"fantom/internal/db"
	"fantom/internal/netutil"
)

// sameVRF compares two VRF names; an empty name is the global table. Address
// ranges only collide inside one VRF.
func sameVRF(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// childCover returns a test for addresses that belong to a smaller subnet
// inside this one. They are recorded there; filing them here too listed and
// counted every device twice.
func childCover(subnetID int, network string, mask int) func(ip string) bool {
	self, _ := db.QueryRow("SELECT vrf FROM subnets WHERE id = ?", subnetID)
	rows, _ := db.Query("SELECT subnet, mask, vrf FROM subnets WHERE id != ? AND mask > ?", subnetID, mask)
	children := []map[string]any{}
	for _, row := range rows {
		if sameVRF(db.Str(row, "vrf"), db.Str(self, "vrf")) &&
			netutil.CIDROverlap(network, mask, db.Str(row, "subnet"), db.Int(row, "mask")) {
			children = append(children, row)
		}
	}
	return func(ip string) bool {
		for _, child := range children {
			if netutil.CIDROverlap(ip, 32, db.Str(child, "subnet"), db.Int(child, "mask")) {
				return true
			}
		}
		return false
	}
}

// childOf returns the name of the smaller subnet inside this one that ip
// belongs to, or "".
func childOf(subnetID int, network string, mask int, ip string) string {
	if !childCover(subnetID, network, mask)(ip) {
		return ""
	}
	self, _ := db.QueryRow("SELECT vrf FROM subnets WHERE id = ?", subnetID)
	rows, _ := db.Query("SELECT name, subnet, mask, vrf FROM subnets WHERE id != ? AND mask > ? ORDER BY mask DESC", subnetID, mask)
	for _, row := range rows {
		if sameVRF(db.Str(row, "vrf"), db.Str(self, "vrf")) && netutil.CIDROverlap(ip, 32, db.Str(row, "subnet"), db.Int(row, "mask")) {
			return db.Str(row, "name")
		}
	}
	return ""
}

// ScanRange lists the addresses a scan of the subnet should probe: its own ones
// plus records that already exist here, so old entries do not go stale.
func ScanRange(subnetID int, network string, mask int) []string {
	covered := childCover(subnetID, network, mask)
	known := map[string]bool{}
	rows, _ := db.Query("SELECT ip FROM ip_addresses WHERE subnet_id = ?", subnetID)
	for _, row := range rows {
		known[db.Str(row, "ip")] = true
	}
	out := []string{}
	for _, ip := range netutil.IPRange(network, mask) {
		if known[ip] || !covered(ip) {
			out = append(out, ip)
		}
	}
	return out
}

// AmbiguousVRF reports a subnet that shares its range with a subnet of another
// VRF. A probe leaves through one routing table only, so an automatic scan
// would file the same devices under every VRF. The global subnet (no VRF name)
// is scanned; the named ones are left to an explicit manual scan.
func AmbiguousVRF(subnet map[string]any) bool {
	if strings.TrimSpace(db.Str(subnet, "vrf")) == "" {
		return false
	}
	rows, _ := db.Query("SELECT subnet, mask, vrf FROM subnets WHERE id != ?", db.Int(subnet, "id"))
	for _, row := range rows {
		if !sameVRF(db.Str(row, "vrf"), db.Str(subnet, "vrf")) &&
			netutil.CIDROverlap(db.Str(subnet, "subnet"), db.Int(subnet, "mask"), db.Str(row, "subnet"), db.Int(row, "mask")) {
			return true
		}
	}
	return false
}
