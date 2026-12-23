package snmpx

import (
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Interface is one physical port (or link aggregation) of a device.
type Interface struct {
	Index        int
	Name         string // ifName, or ifDescr when the device has no names
	Descr        string
	Alias        string // the description typed in on the device
	Admin        int    // 1 = enabled, 2 = disabled
	Oper         int    // 1 = up
	Speed        int    // Mbit/s
	In, Out      uint64 // bytes
	Wide         bool   // 64-bit counters; the others start over every 4 GB
	InErr, OutEr uint64
}

// physical are the interface types worth watching: Ethernet, PPP, DSL, Wi-Fi and
// link aggregation. VLANs, loopbacks and tunnels are left out.
var physical = map[int]bool{6: true, 23: true, 62: true, 69: true, 71: true, 94: true, 96: true, 97: true, 117: true, 161: true, 251: true}

// Interfaces reads the interface tables. It returns an error rather than half
// a list: a missing port would look like a fault.
func Interfaces(host string, params Params) ([]Interface, error) {
	g, err := connect(host, params, 2*time.Second)
	if err != nil {
		return nil, err
	}
	defer g.Conn.Close()
	table := func(oid string) map[int]gosnmp.SnmpPDU {
		out := map[int]gosnmp.SnmpPDU{}
		if err != nil {
			return out // an earlier table failed, do not wait for the others
		}
		var pdus []gosnmp.SnmpPDU
		if g.Version == gosnmp.Version1 {
			pdus, err = g.WalkAll(oid)
		} else {
			pdus, err = g.BulkWalkAll(oid)
		}
		for _, p := range pdus {
			if idx, e := strconv.Atoi(suffix(p.Name, oid)); e == nil {
				out[idx] = p
			}
		}
		return out
	}
	number := func(p gosnmp.SnmpPDU) uint64 {
		if p.Value == nil {
			return 0
		}
		return gosnmp.ToBigInt(p.Value).Uint64()
	}
	text := func(p gosnmp.SnmpPDU) string {
		if p.Value == nil {
			return ""
		}
		return strings.TrimSpace(strings.Trim(strings.ToValidUTF8(valueString(p), ""), "\x00"))
	}

	const ifTable, ifXTable = "1.3.6.1.2.1.2.2.1.", "1.3.6.1.2.1.31.1.1.1."
	types := table(ifTable + "3")
	descr, admin, oper := table(ifTable+"2"), table(ifTable+"7"), table(ifTable+"8")
	if err == nil && len(types) == 0 {
		return nil, errors.New("the device lists no ports")
	}
	names, alias := table(ifXTable+"1"), table(ifXTable+"18")
	speed, fast := table(ifTable+"5"), table(ifXTable+"15")
	inErr, outErr := table(ifTable+"14"), table(ifTable+"20")
	in, out := table(ifXTable+"6"), table(ifXTable+"10")
	in32, out32 := table(ifTable+"10"), table(ifTable+"16")
	if err != nil {
		return nil, err
	}

	list := []Interface{}
	for idx, kind := range types {
		if !physical[int(number(kind))] {
			continue
		}
		if _, ok := oper[idx]; !ok {
			return nil, errors.New("the device sent an incomplete list")
		}
		i := Interface{Index: idx, Name: text(names[idx]), Descr: text(descr[idx]), Alias: text(alias[idx]),
			Admin: int(number(admin[idx])), Oper: int(number(oper[idx])), Speed: int(number(fast[idx])),
			InErr: number(inErr[idx]), OutEr: number(outErr[idx])}
		if i.Name == "" {
			i.Name = i.Descr
		}
		if i.Name == "" {
			i.Name = "Port " + strconv.Itoa(idx)
		}
		if i.Speed == 0 {
			i.Speed = int(number(speed[idx]) / 1_000_000)
		}
		_, wideIn := in[idx]
		_, wideOut := out[idx]
		if i.Wide = wideIn && wideOut; i.Wide {
			i.In, i.Out = number(in[idx]), number(out[idx])
		} else {
			i.In, i.Out = number(in32[idx]), number(out32[idx])
		}
		list = append(list, i)
	}
	sort.Slice(list, func(a, b int) bool { return list[a].Index < list[b].Index })
	seen := map[string]bool{}
	for n := range list { // some devices give two ports the same name
		if key := strings.ToLower(list[n].Name); seen[key] {
			list[n].Name += " #" + strconv.Itoa(list[n].Index)
		} else {
			seen[key] = true
		}
	}
	return list, nil
}
