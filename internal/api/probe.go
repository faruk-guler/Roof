package api

import (
	"context"
	"time"

	"fantom/internal/db"
	"fantom/internal/events"
	"fantom/internal/netutil"
)

// downSQL is true for an address that should answer but does not. A reserved
// address counts only after it has been seen once: until then it is simply
// waiting for its device.
const downSQL = "(status = 'offline' OR (status = 'reserved' AND reachable = 0 AND last_seen IS NOT NULL))"

func upWord(up bool) string {
	if up {
		return "active"
	}
	return "offline"
}

// judge applies one probe result to a stored address: the status to keep (a
// reservation always stays reserved) and whether this is a change worth an
// event. The first look at a reserved address is not a change.
func judge(row map[string]any, up bool) (status string, changed bool) {
	before := db.Str(row, "status")
	if before == "reserved" {
		seen := db.Str(row, "last_seen") != ""
		if up {
			return before, seen && db.Str(row, "reachable") == "0"
		}
		return before, db.Str(row, "reachable") == "1"
	}
	return upWord(up), before != upWord(up)
}

// recordProbe stores the result of probing one address (ping button, port scan,
// watch) and announces a change.
func recordProbe(row map[string]any, up bool) {
	status, changed := judge(row, up)
	if up {
		db.Exec("UPDATE ip_addresses SET status = ?, reachable = 1, misses = 0, last_seen = ? WHERE id = ?", status, netutil.Now(), db.Int(row, "id"))
	} else {
		db.Exec("UPDATE ip_addresses SET status = ?, reachable = 0 WHERE id = ?", status, db.Int(row, "id"))
	}
	if changed {
		EmitIPStatus(db.Str(row, "ip"), db.Int(row, "subnet_id"), upWord(up), db.Str(row, "hostname"))
	}
}

// WatchInterval is how often watched addresses are checked.
const WatchInterval = time.Minute

// watchRetryDelay separates the two pings a watched address must miss.
var watchRetryDelay = 3 * time.Second

// CheckWatched probes every watched address. One lost ping proves nothing, so
// an address is called down only after a second ping and the port scan failed
// as well; hosts that block ping are still recognised by an open port.
func CheckWatched(ctx context.Context) {
	rows, err := db.Query("SELECT ip FROM ip_addresses WHERE watch = 1")
	if err != nil || len(rows) == 0 {
		return
	}
	ips := []string{}
	for _, row := range rows {
		ips = append(ips, db.Str(row, "ip"))
	}
	up := netutil.PingMultiple(ips)
	silent := func() []string {
		out := []string{}
		for _, ip := range ips {
			if !up[ip] {
				out = append(out, ip)
			}
		}
		return out
	}
	if missing := silent(); len(missing) > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(watchRetryDelay):
		}
		for ip, ok := range netutil.PingMultiple(missing) {
			up[ip] = ok
		}
		for ip, open := range netutil.ScanPortsMultiple(silent(), settingsPorts(), 350) {
			if len(open) > 0 {
				up[ip] = true
			}
		}
	}
	if offTheNet(ctx, ips, func(ip string) bool { return up[ip] }) {
		for _, ip := range ips {
			if !netutil.IsPrivate(ip) {
				delete(up, ip) // keeps the state from before
			}
		}
	}
	if ctx.Err() != nil {
		return // shutting down: the probes may have been cut short
	}

	// Read again: the user may have edited or released addresses meanwhile.
	rows, _ = db.Query("SELECT * FROM ip_addresses WHERE watch = 1")
	for _, row := range rows {
		if ok, probed := up[db.Str(row, "ip")]; probed {
			recordProbe(row, ok)
		}
	}
	events.Publish("monitor", map[string]any{"id": 0}) // the Monitoring page lists them
}
