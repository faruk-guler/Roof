// Monitor tab backend: utilisation snapshots per subnet.
//
// RecordSubnetStats is called after every scan (poller and manual scan_subnet).
// It writes a subnet_stats row only when the counts actually changed and never
// more than once a minute, so an idle network produces no rows at all and the
// stored history reads as a sequence of real state changes.
package api

import (
	"strconv"
	"time"

	"fantom/internal/db"
)

func init() {
	register("get_subnet_history", getSubnetHistory)
}

// statsMinInterval blocks duplicate samples while one scan cycle emits many
// status changes for the same subnet.
const statsMinInterval = time.Minute

// subnetCounts holds one utilisation sample.
type subnetCounts struct {
	Total    int `json:"total"`
	Active   int `json:"active"`
	Offline  int `json:"offline"`
	Reserved int `json:"reserved"`
	Free     int `json:"free"`
}

// countSubnet computes the same numbers the object pane header shows: the host
// capacity from the mask, the per-status row counts, and the remaining free
// addresses.
func countSubnet(subnetID int) (subnetCounts, bool) {
	subnet, err := db.QueryRow("SELECT subnet, mask FROM subnets WHERE id = ?", subnetID)
	if err != nil || subnet == nil {
		return subnetCounts{}, false
	}
	mask := db.Int(subnet, "mask")
	if mask < 0 || mask > 32 {
		return subnetCounts{}, false
	}
	total := 1 << uint(32-mask)
	if mask < 31 {
		total -= 2 // network + broadcast address are not assignable
	}
	if total < 1 {
		total = 1
	}

	c := subnetCounts{Total: total}
	rows, err := db.Query("SELECT status, COUNT(*) AS n FROM ip_addresses WHERE subnet_id = ? GROUP BY status", subnetID)
	if err != nil {
		return subnetCounts{}, false
	}
	for _, row := range rows {
		switch db.Str(row, "status") {
		case "active":
			c.Active = db.Int(row, "n")
		case "offline":
			c.Offline = db.Int(row, "n")
		case "reserved":
			c.Reserved = db.Int(row, "n")
		}
	}
	if free := total - (c.Active + c.Offline + c.Reserved); free > 0 {
		c.Free = free
	}
	return c, true
}

// RecordSubnetStats stores one snapshot when it differs from the newest one.
func RecordSubnetStats(subnetID int) {
	cur, ok := countSubnet(subnetID)
	if !ok {
		return
	}
	last, _ := db.QueryRow(
		"SELECT ts, total, active, offline, reserved, free FROM subnet_stats WHERE subnet_id = ? ORDER BY id DESC LIMIT 1",
		subnetID)
	if last != nil {
		same := db.Int(last, "total") == cur.Total &&
			db.Int(last, "active") == cur.Active &&
			db.Int(last, "offline") == cur.Offline &&
			db.Int(last, "reserved") == cur.Reserved &&
			db.Int(last, "free") == cur.Free
		if same {
			return
		}
		if ts, err := time.ParseInLocation("2006-01-02 15:04:05", db.Str(last, "ts"), time.Local); err == nil {
			if time.Since(ts) < statsMinInterval {
				return
			}
		}
	}
	db.Exec(`INSERT INTO subnet_stats (subnet_id, total, active, offline, reserved, free)
		VALUES (?, ?, ?, ?, ?, ?)`,
		subnetID, cur.Total, cur.Active, cur.Offline, cur.Reserved, cur.Free)
}

// getSubnetHistory returns the stored samples for a time range plus the live
// counts, so the chart always ends at "now" even when nothing changed recently.
func getSubnetHistory(c *Ctx) {
	subnetID := c.QInt("subnet_id")
	if subnetID <= 0 {
		c.Error("Invalid Subnet ID")
		return
	}
	hours := c.QInt("hours")
	if hours <= 0 {
		hours = 24
	}
	if hours > 720 { // 30 days, matching the retention window
		hours = 720
	}

	cur, ok := countSubnet(subnetID)
	if !ok {
		c.Error("Subnet not found")
		return
	}
	history, err := db.Query(`SELECT ts, total, active, offline, reserved, free
		FROM subnet_stats WHERE subnet_id = ? AND ts >= datetime('now','localtime',?)
		ORDER BY ts ASC LIMIT 500`, subnetID, "-"+strconv.Itoa(hours)+" hours")
	if err != nil {
		c.Error("Could not load utilisation history")
		return
	}

	lastScan := ""
	if settings, err := db.QueryRow("SELECT last_scan_time FROM settings LIMIT 1"); err == nil && settings != nil {
		lastScan = db.Str(settings, "last_scan_time")
	}

	c.Success("History loaded", map[string]any{
		"history": history, "current": cur, "hours": hours,
		"last_scan": lastScan, "subnet_id": subnetID,
	})
}
