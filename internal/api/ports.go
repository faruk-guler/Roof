// Switch ports: state, traffic and errors of every port of the devices marked
// "Monitor ports", read over SNMP every minute.
//
// Most ports of an access switch go up and down with the PC behind them, so
// only ports with a cable in ROOF raise an alarm, unless somebody has switched
// the alarm of a port on or off.
package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"fantom/internal/db"
	"fantom/internal/events"
	"fantom/internal/netutil"
	"fantom/internal/snmpx"
)

func init() {
	register("get_ports", getPorts)
	register("check_ports", checkPorts)
	register("set_port_alert", setPortAlert)
}

const (
	PortInterval = time.Minute
	portWorkers  = 5
	portFails    = 3  // failed rounds before SNMP counts as lost
	portMisses   = 2  // rounds a port must be absent before it counts as gone
	portFull     = 90 // percent of the line speed
	portRelaxed  = 80
	portBusy     = 5 // rounds above portFull before the warning
)

// portAlertSQL is 1 when port i raises alarms; portCableSQL: it has a cable.
const (
	portCableSQL = `EXISTS (SELECT 1 FROM ports p JOIN links l ON (l.port_a_id = p.id OR l.port_b_id = p.id)
		WHERE p.device_id = i.device_id AND LOWER(p.name) IN (LOWER(i.name), LOWER(i.descr)))`
	portAlertSQL = `COALESCE(i.alert, ` + portCableSQL + `)`
)

// Counters are kept in memory: they only serve to work out the next rate.
type portCounter struct {
	in, out, errs uint64
	wide          bool
	at            time.Time
}

var (
	portCounters = map[int]map[string]portCounter{} // by device; guarded by portMu
	portMu       sync.Mutex
	portLocks    sync.Map // device id -> *sync.Mutex, one round at a time
	portNow      = time.Now
)

const portDeviceSQL = `SELECT d.id, d.name, d.type, d.model, d.ports_watch, d.snmp_community, d.snmp_error, d.snmp_fails, d.snmp_checked, ia.ip
	FROM devices d LEFT JOIN ip_addresses ia ON ia.id = d.ip_id`

// CheckPorts reads the ports of every device marked for it.
func CheckPorts(ctx context.Context) {
	devices, err := db.Query(portDeviceSQL + " WHERE d.ports_watch = 1 AND ia.ip IS NOT NULL ORDER BY d.id")
	if err != nil || len(devices) == 0 {
		return
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, portWorkers)
	for _, device := range devices {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() == nil {
				readPorts(device)
			}
		})
	}
	wg.Wait()
	publishPorts()
}

func publishPorts() { events.Publish("monitor", map[string]any{"id": 0, "ports": true}) }

// readPorts does one round for one device and returns the number of ports.
func readPorts(device map[string]any) (int, error) {
	id, name := db.Int(device, "id"), db.Str(device, "name")
	lock, _ := portLocks.LoadOrStore(id, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()

	params := SNMPSettings().With(db.Str(device, "snmp_community"))
	list, err := snmpx.Interfaces(db.Str(device, "ip"), params)
	fresh, _ := db.QueryRow("SELECT ports_watch, snmp_fails FROM devices WHERE id = ?", id)
	if db.Int(fresh, "ports_watch") != 1 {
		return 0, errors.New("Port monitoring was switched off")
	}
	fails := db.Int(fresh, "snmp_fails")
	if err != nil {
		text := snmpx.Reason(err, params)
		if msg := err.Error(); strings.HasPrefix(msg, "the device") {
			text = strings.ToUpper(msg[:1]) + msg[1:]
		}
		db.Exec("UPDATE devices SET snmp_error = ?, snmp_fails = ?, snmp_checked = ? WHERE id = ?", text, fails+1, netutil.Now(), id)
		if fails+1 == portFails {
			announceMonitor(0, "offline", "warn", name+" no longer answers over SNMP, its ports are not checked")
		}
		return 0, errors.New(text)
	}
	messages, err := storePorts(id, list)
	if err != nil {
		return 0, errors.New("Could not save the ports")
	}
	db.Exec("UPDATE devices SET snmp_error = NULL, snmp_fails = 0, snmp_checked = ? WHERE id = ?", netutil.Now(), id)
	if fails >= portFails {
		announceMonitor(0, "active", "info", name+" answers over SNMP again")
	}
	for _, m := range messages {
		m.send(name)
	}
	return len(list), nil
}

// portNews collects ports with the same news, so that a failed line card is one
// message and not forty.
type portNews struct {
	status, severity, one, many string
	ports                       []string
}

func (n portNews) send(device string) {
	switch count := len(n.ports); {
	case count == 0:
	case count == 1:
		announceMonitor(0, n.status, n.severity, fmt.Sprintf("%s port %s %s", device, n.ports[0], n.one))
	case count <= 6:
		announceMonitor(0, n.status, n.severity, fmt.Sprintf("%s: %d ports %s: %s", device, count, n.many, strings.Join(n.ports, ", ")))
	default:
		announceMonitor(0, n.status, n.severity, fmt.Sprintf("%s: %d ports %s: %s and %d more", device, count, n.many, strings.Join(n.ports[:5], ", "), count-5))
	}
}

func portState(p snmpx.Interface) string {
	switch {
	case p.Admin == 2:
		return "disabled"
	case p.Oper == 1:
		return "up"
	}
	return "down"
}

// portRate returns bits per second between two readings, nil when unknown.
func portRate(before, now uint64, wide bool, speed int, seconds float64) any {
	if now < before {
		if wide {
			return nil // the device was restarted
		}
		now += 1 << 32
	}
	// A 32-bit counter can start over more than once a minute on a fast line.
	if !wide && (speed >= 500 || seconds > 180) {
		return nil
	}
	bps := float64(now-before) * 8 / seconds
	if speed > 0 && bps > float64(speed)*1e6*1.2 {
		return nil // impossible: the counter was reset
	}
	return int64(bps)
}

// portLoad is the busier direction in percent of the line speed.
func portLoad(row map[string]any) int {
	speed := db.Int(row, "speed")
	if speed == 0 || db.Str(row, "state") != "up" {
		return 0
	}
	return max(db.Int(row, "in_bps"), db.Int(row, "out_bps")) / (speed * 10_000)
}

func portLabelOf(name, alias string) string {
	if alias != "" && alias != name {
		return name + " (" + alias + ")"
	}
	return name
}

func storePorts(deviceID int, list []snmpx.Interface) ([]portNews, error) {
	rows, err := db.Query("SELECT i.*, "+portAlertSQL+" AS alerting FROM interfaces i WHERE i.device_id = ?", deviceID)
	if err != nil {
		return nil, err
	}
	known := map[string]map[string]any{}
	for _, row := range rows {
		known[db.Str(row, "name")] = row
	}
	portMu.Lock()
	last := portCounters[deviceID]
	portMu.Unlock()

	down := portNews{"offline", "error", "is down", "are down", nil}
	up := portNews{"active", "info", "is up again", "are up again", nil}
	full := portNews{"offline", "warn", "is nearly full", "are nearly full", nil}
	free := portNews{"active", "info", "is no longer full", "are no longer full", nil}
	counters := map[string]portCounter{}
	now := netutil.Now()

	err = db.Tx(func(tx *sql.Tx) error {
		for _, p := range list {
			old := known[p.Name]
			delete(known, p.Name)
			state, before := portState(p), db.Str(old, "state")
			alerting := db.Int(old, "alerting") == 1
			label := portLabelOf(p.Name, p.Alias)

			count := portCounter{p.In, p.Out, p.InErr + p.OutEr, p.Wide, portNow()}
			var in, out, errs any
			busy := db.Int(old, "busy")
			if prev, ok := last[p.Name]; ok && prev.wide == p.Wide {
				seconds := count.at.Sub(prev.at).Seconds()
				if seconds < 5 { // "Check now" right after a round: keep the numbers
					count = prev
					in, out, errs = old["in_bps"], old["out_bps"], old["errors"]
				} else {
					in = portRate(prev.in, p.In, p.Wide, p.Speed, seconds)
					out = portRate(prev.out, p.Out, p.Wide, p.Speed, seconds)
					if count.errs >= prev.errs {
						errs = int64(count.errs - prev.errs)
					}
					load := portLoad(map[string]any{"speed": p.Speed, "state": state, "in_bps": in, "out_bps": out})
					switch {
					case load >= portFull && seconds >= 30:
						busy++
						if busy == portBusy && alerting {
							full.ports = append(full.ports, fmt.Sprintf("%s at %d%%", label, load))
						}
					case load < portRelaxed:
						if busy >= portBusy && alerting && state == "up" {
							free.ports = append(free.ports, label)
						}
						busy = 0
					}
				}
			}
			counters[p.Name] = count

			changedAt := db.Str(old, "changed_at")
			if state != before {
				changedAt = now
				switch wasDown := before == "down" || before == "missing"; {
				case !alerting || old == nil:
				case state == "down" && before == "up":
					down.ports = append(down.ports, label)
				case state == "up" && wasDown:
					up.ports = append(up.ports, label)
				}
			}
			if _, err := tx.Exec(`INSERT INTO interfaces (device_id, name, if_index, descr, alias, speed, state, changed_at, in_bps, out_bps, errors, busy)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(device_id, name) DO UPDATE SET if_index = excluded.if_index, descr = excluded.descr, alias = excluded.alias,
					speed = excluded.speed, state = excluded.state, changed_at = excluded.changed_at, in_bps = excluded.in_bps,
					out_bps = excluded.out_bps, errors = excluded.errors, busy = excluded.busy, missed = 0`,
				deviceID, p.Name, p.Index, p.Descr, p.Alias, p.Speed, state, changedAt, in, out, errs, busy); err != nil {
				return err
			}
		}
		// Ports the device no longer lists: a pulled module, or a stack member
		// that is off. The ones that matter stay visible.
		for name, row := range known {
			var err error
			switch missed := db.Int(row, "missed") + 1; {
			case missed < portMisses:
				_, err = tx.Exec("UPDATE interfaces SET missed = ? WHERE id = ?", missed, db.Int(row, "id"))
			case db.Int(row, "alerting") != 1:
				_, err = tx.Exec("DELETE FROM interfaces WHERE id = ?", db.Int(row, "id"))
			case db.Str(row, "state") != "missing":
				if db.Str(row, "state") == "up" {
					down.ports = append(down.ports, portLabelOf(name, db.Str(row, "alias")))
				}
				_, err = tx.Exec("UPDATE interfaces SET state = 'missing', changed_at = ?, in_bps = NULL, out_bps = NULL, errors = NULL, busy = 0 WHERE id = ?", now, db.Int(row, "id"))
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	portMu.Lock()
	portCounters[deviceID] = counters
	portMu.Unlock()
	return []portNews{down, up, full, free}, nil
}

// setPortsWatch switches port monitoring of a device on or off; off also
// forgets its ports.
func setPortsWatch(deviceID int, on bool) error {
	if on {
		_, err := db.Exec("UPDATE devices SET ports_watch = 1 WHERE id = ?", deviceID)
		return err
	}
	portMu.Lock()
	delete(portCounters, deviceID)
	portMu.Unlock()
	return execAll(deviceID,
		"UPDATE devices SET ports_watch = 0, snmp_error = NULL, snmp_fails = 0, snmp_checked = NULL WHERE id = ?",
		"DELETE FROM interfaces WHERE device_id = ?")
}

// ---------------------------------------------------------------------------
// API
// ---------------------------------------------------------------------------

// portProblem: something that should work does not.
func portProblem(row map[string]any) bool {
	state := db.Str(row, "state")
	return db.Int(row, "alerting") == 1 && (state == "down" || state == "missing" || db.Int(row, "busy") >= portBusy)
}

// monitoredSwitches is the list on the Monitoring page: one line per device.
func monitoredSwitches() []map[string]any {
	devices, _ := db.Query(portDeviceSQL + " WHERE d.ports_watch = 1 ORDER BY d.name COLLATE NOCASE")
	out := []map[string]any{}
	if len(devices) == 0 {
		return out
	}
	// The alarm setting costs a lookup per port, so ask it only where it matters.
	rows, _ := db.Query(`SELECT i.device_id, i.name, i.alias, i.speed, i.state, i.in_bps, i.out_bps, i.busy,
		CASE WHEN i.state IN ('down', 'missing') OR i.busy > 0 THEN ` + portAlertSQL + ` ELSE 0 END AS alerting
		FROM interfaces i JOIN devices d ON d.id = i.device_id AND d.ports_watch = 1 ORDER BY i.if_index`)
	byDevice := map[int][]map[string]any{}
	for _, row := range rows {
		byDevice[db.Int(row, "device_id")] = append(byDevice[db.Int(row, "device_id")], row)
	}
	for _, d := range devices {
		line := map[string]any{"id": db.Int(d, "id"), "name": db.Str(d, "name"), "ip": db.Str(d, "ip"),
			"error": db.Str(d, "snmp_error"), "checked_at": db.Str(d, "snmp_checked"), "lost": portsLost(d)}
		up, total, best, bestName, problems := 0, 0, -1, "", []string{}
		for _, row := range byDevice[db.Int(d, "id")] {
			total++
			label := portLabelOf(db.Str(row, "name"), db.Str(row, "alias"))
			if db.Str(row, "state") == "up" {
				up++
				if load := portLoad(row); db.Str(row, "in_bps") != "" && load > best {
					best, bestName = load, label
				}
			}
			if portProblem(row) {
				what := "down"
				if db.Str(row, "state") == "up" {
					what = "nearly full"
				}
				problems = append(problems, label+": "+what)
			}
		}
		line["up"], line["total"], line["busiest"], line["busiest_load"], line["problems"] = up, total, bestName, best, problems
		out = append(out, line)
	}
	return out
}

// portsLost: the numbers are old because the device does not answer.
func portsLost(device map[string]any) bool {
	return db.Str(device, "ip") == "" || db.Int(device, "snmp_fails") >= portFails
}

func getPorts(c *Ctx) {
	id := c.QInt("device_id")
	device, _ := db.QueryRow(portDeviceSQL+" WHERE d.id = ?", id)
	if device == nil {
		c.Error("Device not found")
		return
	}
	device["lost"] = portsLost(device)
	delete(device, "snmp_community")
	rows, err := db.Query("SELECT i.*, "+portAlertSQL+" AS alerting FROM interfaces i WHERE i.device_id = ? ORDER BY i.if_index, i.id", id)
	if err != nil {
		c.Error("Could not load ports")
		return
	}
	cables, _ := db.Query(`SELECT LOWER(p.name) AS port, rd.name AS device, rp.name AS remote
		FROM ports p JOIN links l ON (l.port_a_id = p.id OR l.port_b_id = p.id)
		JOIN ports rp ON rp.id = CASE WHEN l.port_a_id = p.id THEN l.port_b_id ELSE l.port_a_id END
		JOIN devices rd ON rd.id = rp.device_id WHERE p.device_id = ?`, id)
	remote := map[string]string{}
	for _, row := range cables {
		remote[db.Str(row, "port")] = db.Str(row, "device") + " / " + db.Str(row, "remote")
	}
	for _, row := range rows {
		row["load"], row["problem"] = portLoad(row), portProblem(row)
		row["remote"] = remote[strings.ToLower(db.Str(row, "name"))]
		if row["remote"] == "" {
			row["remote"] = remote[strings.ToLower(db.Str(row, "descr"))]
		}
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	c.Success("", map[string]any{"device": device, "ports": rows})
}

func checkPorts(c *Ctx) {
	device, _ := db.QueryRow(portDeviceSQL+" WHERE d.id = ?", c.Int("device_id"))
	switch {
	case device == nil:
		c.Error("Device not found")
		return
	case db.Int(device, "ports_watch") != 1:
		c.Error("Port monitoring is off for this device")
		return
	case db.Str(device, "ip") == "":
		c.Error("Link an IP address to this device first")
		return
	}
	n, err := readPorts(device)
	publishPorts()
	if err != nil {
		c.Error(db.Str(device, "name") + ": " + err.Error())
		return
	}
	c.Audit(0, db.Str(device, "name"))
	c.Success(fmt.Sprintf("%d ports read", n), nil)
}

func setPortAlert(c *Ctx) {
	id, on := c.Int("id"), 0
	if c.Str("on") == "1" {
		on = 1
	}
	row, _ := db.QueryRow("SELECT i.name, i.alias, d.name AS device FROM interfaces i JOIN devices d ON d.id = i.device_id WHERE i.id = ?", id)
	if row == nil {
		c.Error("Port not found")
		return
	}
	if _, err := db.Exec("UPDATE interfaces SET alert = ? WHERE id = ?", on, id); err != nil {
		c.Error("Could not save the alarm")
		return
	}
	publishPorts()
	c.Audit(0, db.Str(row, "device")+" port "+portLabelOf(db.Str(row, "name"), db.Str(row, "alias")))
	c.Success("Port alarm "+onOff(on), nil)
}
