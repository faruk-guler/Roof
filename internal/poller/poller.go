// Package poller is the built-in replacement for cron_scan.php +
// cron_topology.php: periodic subnet scans and LLDP cable refresh,
// publishing live events to connected browsers over SSE.
package poller

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"fantom/internal/api"
	"fantom/internal/auth"
	"fantom/internal/db"
	"fantom/internal/events"
	"fantom/internal/netutil"
	"fantom/internal/snmpx"
)

// Run checks every 30s whether a scan is due (settings.scan_interval minutes).
// It also prunes the events_log once an hour so the trail stays bounded even
// when automatic scanning is disabled.
func Run(ctx context.Context) {
	var watcher sync.WaitGroup
	defer watcher.Wait()
	watcher.Go(func() { every(ctx, api.WatchInterval, api.CheckWatched) })
	watcher.Go(func() { every(ctx, api.MonitorInterval, api.CheckMonitors) })
	watcher.Go(func() { every(ctx, api.PortInterval, api.CheckPorts) })
	watcher.Go(func() { every(ctx, api.DomainInterval, api.CheckDomains) })

	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	nextPrune := time.Now().Add(time.Hour)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if time.Now().After(nextPrune) {
				db.PruneEventsLog()
				auth.Prune()
				nextPrune = time.Now().Add(time.Hour)
			}
			runOnce(ctx)
		}
	}
}

// every runs the watched-address, monitor and domain checks on their own, so a long
// subnet scan cannot delay them. They work even when automatic scans are off.
func every(ctx context.Context, interval time.Duration, check func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			check(ctx)
		}
	}
}

func runOnce(ctx context.Context) {
	settings, _ := db.QueryRow("SELECT scan_interval, last_scan_time, lldp_auto FROM settings LIMIT 1")
	if settings == nil {
		return
	}
	interval := db.Int(settings, "scan_interval")
	if interval <= 0 {
		return // auto scan disabled
	}
	if last := db.Str(settings, "last_scan_time"); last != "" {
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", last, time.Local); err == nil {
			if time.Since(t) < time.Duration(interval)*time.Minute {
				return // throttled, same as cron_scan.php
			}
		}
	}
	db.Exec("UPDATE settings SET last_scan_time = ?", netutil.Now())

	subnets, _ := db.Query("SELECT * FROM subnets ORDER BY subnet ASC")
	total := len(subnets)
	started := time.Now()
	api.LogEvent("task", "auto_scan", "info", "", 0, 0,
		fmt.Sprintf("Automatic scan started for %d subnet(s)", total))
	// Several subnets at once; the probes share the limits in netutil.
	var mu sync.Mutex
	done := 0
	queue := make(chan map[string]any)
	var wg sync.WaitGroup
	for range parallelSubnets {
		wg.Go(func() {
			for subnet := range queue {
				mu.Lock()
				done++
				step := done
				mu.Unlock()
				scanOne(subnet, step, total)
			}
		})
	}
	for _, subnet := range subnets {
		if ctx.Err() != nil {
			break // shutting down
		}
		queue <- subnet
	}
	close(queue)
	wg.Wait()
	if ctx.Err() != nil {
		return
	}

	if db.Int(settings, "lldp_auto") != 0 && ctx.Err() == nil {
		refreshLldp(api.SNMPSettings())
	}

	db.Exec("UPDATE settings SET last_scan_time = ?", netutil.Now())
	events.Publish("scan_progress", map[string]any{"done": total, "total": total, "phase": "complete"})
	api.LogEvent("task", "auto_scan", "info", "", 0, 0,
		fmt.Sprintf("Automatic scan finished in %s", time.Since(started).Round(time.Second)))
}

// parallelSubnets is how many subnets the automatic scan probes at the same time.
const parallelSubnets = 4

// scanOne probes one subnet of the automatic scan; step counts the subnets begun.
func scanOne(subnet map[string]any, step, total int) {
	subnetID := db.Int(subnet, "id")
	name := db.Str(subnet, "name")
	mask := db.Int(subnet, "mask")
	if mask < api.MinScanMask {
		return
	}
	if api.AmbiguousVRF(subnet) {
		log.Printf("poller: %s (VRF %s) skipped, its range also exists in another VRF; scan it manually", name, db.Str(subnet, "vrf"))
		return
	}
	events.Publish("scan_progress", map[string]any{
		"subnet_id": subnetID, "name": name, "done": step, "total": total, "phase": "scanning",
	})
	// A manual scan may be running, or child subnets cover everything: both fine.
	if _, _, err := api.RunScan(subnetID, db.Str(subnet, "subnet"), mask); err != nil &&
		!errors.Is(err, api.ErrScanRunning) && !errors.Is(err, api.ErrNothingToScan) && !errors.Is(err, api.ErrNoInternet) {
		log.Printf("poller: subnet %d scan error: %v", subnetID, err)
	}
}

// refreshLldp mirrors cron_topology.php: auto-apply fully matched, free
// LLDP port pairs on network devices with a linked IP.
func refreshLldp(global snmpx.Params) {
	devices, err := db.Query(`
		SELECT d.id, d.name, d.snmp_community, ia.ip
		FROM devices d
		JOIN ip_addresses ia ON ia.id = d.ip_id
		WHERE d.type IN ('switch', 'router', 'firewall') AND ia.ip IS NOT NULL AND ia.ip != ''`)
	if err != nil {
		return
	}
	for _, d := range devices {
		deviceID := db.Int(d, "id")
		ip := db.Str(d, "ip")
		neighbors, err := snmpx.LldpNeighbors(ip, global.With(db.Str(d, "snmp_community")))
		if err != nil {
			continue
		}
		suggestions := api.MatchLldp(deviceID, neighbors)
		pairs := [][2]int{}
		for _, s := range suggestions {
			if ready, _ := s["ready"].(bool); !ready {
				continue
			}
			a, _ := s["local_port_id"].(int)
			b, _ := s["remote_port_id"].(int)
			pairs = append(pairs, [2]int{a, b})
		}
		if len(pairs) == 0 {
			continue
		}
		applied, _ := api.ApplyLinkPairs(pairs)
		if applied > 0 {
			log.Printf("poller: LLDP applied %d cable(s) on %s", applied, db.Str(d, "name"))
			api.EmitTopologyChanged()
		}
	}
}
