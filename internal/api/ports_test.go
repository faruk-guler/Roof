package api

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"fantom/internal/db"
	"fantom/internal/snmpx"
	"fantom/internal/snmpx/snmptest"
)

type fakePort struct {
	name, alias string
	kind, admin int
	oper, speed int
	in, errs    uint64
}

// portEntries lays the ports out as a switch does, column by column.
func portEntries(narrow bool, ports ...fakePort) []snmptest.Entry {
	out := []snmptest.Entry{}
	column := func(oid string, kind gosnmp.Asn1BER, value func(fakePort) any) {
		for i, p := range ports {
			out = append(out, snmptest.Entry{OID: fmt.Sprintf(".1.3.6.1.2.1.%s.%d", oid, i+1), Type: kind, Value: value(p)})
		}
	}
	column("2.2.1.2", gosnmp.OctetString, func(p fakePort) any { return "Long" + p.name })
	column("2.2.1.3", gosnmp.Integer, func(p fakePort) any { return p.kind })
	column("2.2.1.7", gosnmp.Integer, func(p fakePort) any { return p.admin })
	column("2.2.1.8", gosnmp.Integer, func(p fakePort) any { return p.oper })
	column("2.2.1.10", gosnmp.Counter32, func(p fakePort) any { return uint32(p.in) })
	column("2.2.1.14", gosnmp.Counter32, func(p fakePort) any { return uint32(p.errs) })
	column("2.2.1.16", gosnmp.Counter32, func(p fakePort) any { return uint32(0) })
	column("31.1.1.1.1", gosnmp.OctetString, func(p fakePort) any { return p.name })
	if !narrow {
		column("31.1.1.1.6", gosnmp.Counter64, func(p fakePort) any { return p.in })
		column("31.1.1.1.10", gosnmp.Counter64, func(p fakePort) any { return uint64(0) })
	}
	column("31.1.1.1.15", gosnmp.Gauge32, func(p fakePort) any { return uint32(p.speed) })
	column("31.1.1.1.18", gosnmp.OctetString, func(p fakePort) any { return p.alias })
	return out
}

// testSwitch is device 1 with a cable on Gi1 and a clock the test moves.
func testSwitch(t *testing.T, entries []snmptest.Entry) (agent *snmptest.Agent, tick func(entries []snmptest.Entry)) {
	t.Helper()
	openTestDB(t)
	portCounters = map[int]map[string]portCounter{}
	clock := time.Now()
	portNow = func() time.Time { return clock }
	t.Cleanup(func() { portNow = time.Now })
	agent = snmptest.Start(t, "secret", entries)
	mustExec(t, "UPDATE settings SET snmp_port = ?, snmp_community = 'other'", agent.Port)
	mustExec(t, "INSERT INTO subnets (id, subnet, mask, name) VALUES (1, '127.0.0.0', 24, 'LO')")
	mustExec(t, "INSERT INTO ip_addresses (id, subnet_id, ip) VALUES (1, 1, '127.0.0.1')")
	mustExec(t, "INSERT INTO devices (id, name, type, ip_id, snmp_community) VALUES (1, 'SW1', 'switch', 1, 'secret'), (2, 'SRV', 'server', NULL, NULL)")
	mustExec(t, "INSERT INTO ports (id, device_id, name) VALUES (1, 1, 'gi1'), (2, 2, 'eth0')")
	mustExec(t, "INSERT INTO links (port_a_id, port_b_id) VALUES (1, 2)")
	save := map[string]any{"id": 1.0, "name": "SW1", "type": "switch", "ip_id": 1.0, "snmp_community": "secret", "ports_watch": true}
	if body := run(t, saveDevice, "save_device", save); body["status"] != "success" {
		t.Fatalf("switch on: %v", body)
	}
	return agent, func(entries []snmptest.Entry) {
		if entries != nil {
			agent.Set(entries)
		}
		clock = clock.Add(time.Minute)
		CheckPorts(context.Background())
	}
}

func portRow(t *testing.T, name string) map[string]any {
	t.Helper()
	row, _ := db.QueryRow("SELECT * FROM interfaces WHERE name = ?", name)
	return row
}

func lastAlarm() string {
	row, _ := db.QueryRow("SELECT message FROM events_log WHERE kind = 'alarm' ORDER BY id DESC LIMIT 1")
	return db.Str(row, "message")
}

func TestPortStatesTrafficAndAlarms(t *testing.T) {
	gi1 := fakePort{"Gi1", "uplink", 6, 1, 1, 1000, 1000, 5}
	gi2 := fakePort{"Gi2", "", 6, 1, 1, 1000, 0, 0}
	gi3 := fakePort{"Gi3", "", 6, 2, 2, 0, 0, 0}
	vlan := fakePort{"Vlan1", "", 53, 1, 1, 1000, 0, 0}
	_, tick := testSwitch(t, portEntries(false, gi1, gi2, gi3, vlan))

	tick(nil)
	if countQuery("SELECT COUNT(*) FROM interfaces") != 3 {
		t.Error("only physical ports are listed")
	}
	if row := portRow(t, "Gi1"); db.Str(row, "state") != "up" || db.Str(row, "alias") != "uplink" || row["in_bps"] != nil {
		t.Errorf("first round: %v", row)
	}
	if db.Str(portRow(t, "Gi3"), "state") != "disabled" {
		t.Errorf("Gi3 = %v", portRow(t, "Gi3"))
	}

	gi1.in += 60 * 1_000_000 // 8 Mbit/s for a minute
	gi1.errs += 7
	tick(portEntries(false, gi1, gi2, gi3, vlan))
	if row := portRow(t, "Gi1"); db.Int(row, "in_bps") != 8_000_000 || db.Int(row, "errors") != 7 {
		t.Errorf("rates: %v", row)
	}

	// Gi1 has a cable, Gi2 is somebody's PC.
	gi1.oper, gi2.oper = 2, 2
	tick(portEntries(false, gi1, gi2, gi3, vlan))
	tick(nil)
	if alarms() != 1 || lastAlarm() != "SW1 port Gi1 (uplink) is down" {
		t.Errorf("%d alarms, last %q", alarms(), lastAlarm())
	}
	sw := get(t, getMonitors, "")["switches"].([]any)[0].(map[string]any)
	if dump(sw["problems"]) != "[Gi1 (uplink): down]" || sw["up"] != 0.0 || sw["total"] != 3.0 {
		t.Errorf("switch line: %v", sw)
	}
	link := get(t, getMap, "")["links"].([]any)[0].(map[string]any)
	if link["a_state"] != "down" || link["b_state"] != nil {
		t.Errorf("map link: %v", link)
	}
	gi1.oper, gi2.oper = 1, 1
	tick(portEntries(false, gi1, gi2, gi3, vlan))
	if alarms() != 2 || !strings.HasSuffix(lastAlarm(), "is up again") {
		t.Errorf("%d alarms, last %q", alarms(), lastAlarm())
	}

	// The alarm of a port can be switched by hand, both ways.
	run(t, setPortAlert, "set_port_alert", map[string]any{"id": float64(db.Int(portRow(t, "Gi1"), "id")), "on": false})
	run(t, setPortAlert, "set_port_alert", map[string]any{"id": float64(db.Int(portRow(t, "Gi2"), "id")), "on": true})
	gi1.oper, gi2.oper = 2, 2
	tick(portEntries(false, gi1, gi2, gi3, vlan))
	if alarms() != 3 || lastAlarm() != "SW1 port Gi2 is down" {
		t.Errorf("%d alarms, last %q", alarms(), lastAlarm())
	}
	ports := get(t, getPorts, "device_id=1")
	if strings.Contains(dump(ports), "secret") {
		t.Error("the SNMP community is in the answer")
	}
	if first := ports["ports"].([]any)[0].(map[string]any); first["remote"] != "SRV / eth0" || first["problem"] != false {
		t.Errorf("port: %v", first)
	}

	run(t, saveDevice, "save_device", map[string]any{"id": 1.0, "name": "SW1", "ip_id": 1.0, "ports_watch": false})
	if countQuery("SELECT COUNT(*) FROM interfaces") != 0 || len(get(t, getMonitors, "")["switches"].([]any)) != 0 {
		t.Error("switching off must forget the ports")
	}
}

func TestFullLineWarnsOnceAfterFiveMinutes(t *testing.T) {
	p := fakePort{"Gi1", "", 6, 1, 1, 1000, 0, 0}
	_, tick := testSwitch(t, portEntries(false, p))
	tick(nil)
	load := func(percent uint64, rounds int) {
		for range rounds {
			p.in += percent * 10_000_000 / 8 * 60
			tick(portEntries(false, p))
		}
	}
	load(95, 4)
	if alarms() != 0 {
		t.Errorf("warned too early: %q", lastAlarm())
	}
	load(95, 3)
	if alarms() != 1 || lastAlarm() != "SW1 port Gi1 at 95% is nearly full" {
		t.Errorf("%d alarms, last %q", alarms(), lastAlarm())
	}
	load(85, 2)
	if alarms() != 1 {
		t.Error("85% is still too much for an all-clear")
	}
	load(10, 2)
	if alarms() != 2 || !strings.HasSuffix(lastAlarm(), "is no longer full") {
		t.Errorf("%d alarms, last %q", alarms(), lastAlarm())
	}
}

func TestVanishedPortsAndSilentSwitch(t *testing.T) {
	ports := []fakePort{}
	for i := 1; i <= 9; i++ {
		ports = append(ports, fakePort{fmt.Sprint("Gi", i), "", 6, 1, 1, 1000, 0, 0})
	}
	agent, tick := testSwitch(t, portEntries(false, ports...))
	tick(nil)
	mustExec(t, "UPDATE interfaces SET alert = 1 WHERE name != 'Gi9'")
	tick(portEntries(false, fakePort{"Mgmt", "", 6, 1, 1, 100, 0, 0}))
	if alarms() != 0 {
		t.Error("a port missing once is no alarm yet")
	}
	tick(nil)
	tick(nil)
	if alarms() != 1 || !strings.Contains(lastAlarm(), "8 ports are down") || !strings.Contains(lastAlarm(), "and 3 more") {
		t.Errorf("%d alarms, last %q", alarms(), lastAlarm())
	}
	if countQuery("SELECT COUNT(*) FROM interfaces WHERE state = 'missing'") != 8 || portRow(t, "Gi9") != nil {
		t.Error("ports that matter stay in the list, the others go")
	}

	n := alarms()
	agent.Set(nil) // answers, but has no ports
	for range 4 {
		tick(nil)
	}
	if alarms() != n+1 || !strings.Contains(lastAlarm(), "no longer answers over SNMP") {
		t.Errorf("%d new alarms, last %q", alarms()-n, lastAlarm())
	}
	if sw := get(t, getMonitors, "")["switches"].([]any)[0].(map[string]any); sw["lost"] != true || sw["error"] != "The device lists no ports" {
		t.Errorf("switch line: %v", sw)
	}
	tick(portEntries(false, ports...))
	if countQuery("SELECT COUNT(*) FROM events_log WHERE message LIKE '%answers over SNMP again'") != 1 {
		t.Errorf("last %q", lastAlarm())
	}
}

func TestPortRate(t *testing.T) {
	const g32 = 1 << 32
	for _, c := range []struct {
		before, now uint64
		wide        bool
		speed       int
		seconds     float64
		want        any
	}{
		{0, 7_500_000, true, 1000, 60, int64(1_000_000)},
		{g32 - 500_000, 250_000, false, 100, 60, int64(100_000)}, // the 32-bit counter started over
		{0, 1000, false, 1000, 60, nil},                          // 32 bits cannot follow a gigabit line
		{9_000_000, 10, true, 1000, 60, nil},                     // restarted
		{0, 1 << 50, true, 1000, 60, nil},
		{0, 0, true, 0, 60, int64(0)},
	} {
		if got := portRate(c.before, c.now, c.wide, c.speed, c.seconds); got != c.want {
			t.Errorf("portRate(%+v) = %v", c, got)
		}
	}
}

func TestInterfacesOverSNMPv1(t *testing.T) {
	agent := snmptest.Start(t, "public", portEntries(true, fakePort{"A", "", 6, 1, 1, 100, 42, 0}, fakePort{"A", "", 6, 1, 2, 100, 0, 0}))
	list, err := snmpx.Interfaces("127.0.0.1", snmpx.Params{Port: agent.Port, Version: "v1"})
	if err != nil || len(list) != 2 || list[0].In != 42 || list[0].Wide || list[1].Name != "A #2" {
		t.Errorf("list = %+v, %v", list, err)
	}
}

func TestPortMonitoringNeedsAnAddressAndAnAdmin(t *testing.T) {
	openTestDB(t)
	if body := run(t, saveDevice, "save_device", map[string]any{"name": "X", "ports_watch": true}); body["status"] != "error" || countQuery("SELECT COUNT(*) FROM devices") != 0 {
		t.Errorf("without an address: %v", body)
	}
	viewer, _ := signIn(t, "viewer", "readonly")
	for _, action := range []string{"check_ports", "set_port_alert"} {
		if body := viewer(action, true); !strings.Contains(dump(body), "Unauthorized") {
			t.Errorf("%s = %v", action, body)
		}
	}
}
