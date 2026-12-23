// Package snmpx wraps gosnmp for ARP discovery, LLDP neighbors and bridge
// FDB walks — the Go equivalent of functions/snmp.php + the ARP walk in
// endpoints/network.php.
package snmpx

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Params says how to reach an SNMP agent. Zero values mean the usual defaults:
// community "public", port 161, SNMP v2c.
type Params struct {
	Community string
	Port      int
	Version   string // "v1", "v2c" or "v3"

	// SNMP v3 only. An empty protocol means that step is not used.
	User               string
	Auth, AuthPassword string
	Priv, PrivPassword string
}

// AuthProtocols and PrivProtocols are the SNMP v3 choices. The two ending in C
// stretch the key the way Cisco devices do.
var (
	AuthProtocols = map[string]gosnmp.SnmpV3AuthProtocol{"MD5": gosnmp.MD5, "SHA": gosnmp.SHA, "SHA224": gosnmp.SHA224,
		"SHA256": gosnmp.SHA256, "SHA384": gosnmp.SHA384, "SHA512": gosnmp.SHA512}
	PrivProtocols = map[string]gosnmp.SnmpV3PrivProtocol{"DES": gosnmp.DES, "AES": gosnmp.AES, "AES192": gosnmp.AES192,
		"AES256": gosnmp.AES256, "AES192C": gosnmp.AES192C, "AES256C": gosnmp.AES256C}
)

// With returns the options for a device that has a community of its own ("" =
// it has none). Communities do not exist in v3, so such a device is read with v2c.
func (p Params) With(community string) Params {
	if community == "" {
		return p
	}
	p.Community = community
	if p.Version == "v3" {
		p.Version = "v2c"
	}
	return p
}

// Rejected tells whether the device answered but refused the SNMP v3 user.
func Rejected(err error) bool {
	if err == nil {
		return false
	}
	for _, e := range []error{gosnmp.ErrUnknownUsername, gosnmp.ErrWrongDigest, gosnmp.ErrDecryption, gosnmp.ErrUnknownSecurityLevel} {
		if errors.Is(err, e) {
			return true
		}
	}
	// The refusal itself is not signed, which gosnmp reports in place of the reason.
	return strings.Contains(err.Error(), "not authentic")
}

// Reason says in plain words why a query failed.
func Reason(err error, p Params) string {
	switch {
	case Rejected(err):
		return "The device rejected the SNMP v3 sign-in. Check the user, the protocols and the passwords in Settings."
	case p.Version == "v3":
		return "No answer over SNMP. Check the SNMP v3 user in Settings, and that the device allows SNMP from this machine."
	}
	return "No answer over SNMP. Check the community, and that the device allows SNMP from this machine."
}

func connect(host string, p Params, timeout time.Duration) (*gosnmp.GoSNMP, error) {
	if p.Port < 1 || p.Port > 65535 {
		p.Port = 161
	}
	if p.Community == "" {
		p.Community = "public"
	}
	version := gosnmp.Version2c
	if p.Version == "v1" {
		version = gosnmp.Version1
	}
	g := &gosnmp.GoSNMP{
		Target:    host,
		Port:      uint16(p.Port),
		Community: p.Community,
		Version:   version,
		Timeout:   timeout,
		Retries:   1,
	}
	if p.Version == "v3" {
		usm := &gosnmp.UsmSecurityParameters{UserName: p.User, AuthenticationProtocol: gosnmp.NoAuth, PrivacyProtocol: gosnmp.NoPriv}
		g.Version, g.SecurityModel, g.MsgFlags, g.SecurityParameters = gosnmp.Version3, gosnmp.UserSecurityModel, gosnmp.NoAuthNoPriv, usm
		if p.Auth != "" {
			g.MsgFlags, usm.AuthenticationProtocol, usm.AuthenticationPassphrase = gosnmp.AuthNoPriv, AuthProtocols[p.Auth], p.AuthPassword
			if p.Priv != "" {
				g.MsgFlags, usm.PrivacyProtocol, usm.PrivacyPassphrase = gosnmp.AuthPriv, PrivProtocols[p.Priv], p.PrivPassword
			}
		}
	}
	if err := g.Connect(); err != nil {
		return nil, err
	}
	return g, nil
}

// Walk reads a whole subtree (1.5s timeout, 1 retry like PHP).
func Walk(host string, params Params, oid string) ([]gosnmp.SnmpPDU, error) {
	g, err := connect(host, params, 1500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	defer g.Conn.Close()
	if g.Version == gosnmp.Version1 {
		return g.WalkAll(oid) // SNMP v1 has no GetBulk
	}
	return g.BulkWalkAll(oid)
}

func valueString(p gosnmp.SnmpPDU) string {
	switch v := p.Value.(type) {
	case []byte:
		return string(v)
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

// suffix returns the numeric OID part after base ("" when not under base).
func suffix(name, base string) string {
	n := strings.TrimPrefix(name, ".")
	if strings.HasPrefix(n, base+".") {
		return n[len(base)+1:]
	}
	return ""
}

// SysName queries .1.3.6.1.2.1.1.5.0 with a short timeout (hostname discovery).
func SysName(host string, params Params) string {
	g, err := connect(host, params, 200*time.Millisecond)
	if err != nil {
		return ""
	}
	defer g.Conn.Close()
	res, err := g.Get([]string{"1.3.6.1.2.1.1.5.0"})
	if err != nil || len(res.Variables) == 0 {
		return ""
	}
	v := res.Variables[0]
	if v.Type == gosnmp.NoSuchObject || v.Type == gosnmp.NoSuchInstance || v.Type == gosnmp.EndOfMibView {
		return ""
	}
	return strings.TrimSpace(valueString(v))
}

// ArpTable walks ipNetToMediaPhysAddress; returns ip -> "AA:BB:CC:DD:EE:FF".
func ArpTable(host string, params Params) (map[string]string, error) {
	base := "1.3.6.1.2.1.4.22.1.2"
	pdus, err := Walk(host, params, base)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, p := range pdus {
		s := suffix(p.Name, base)
		parts := strings.Split(s, ".")
		if len(parts) < 4 {
			continue
		}
		ipParts := parts[len(parts)-4:]
		ok := true
		for _, b := range ipParts {
			n, err := strconv.Atoi(b)
			if err != nil || n < 0 || n > 255 {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		ip := strings.Join(ipParts, ".")
		var mac string
		if raw, isBytes := p.Value.([]byte); isBytes && len(raw) == 6 {
			hexs := make([]string, 6)
			for i, b := range raw {
				hexs[i] = fmt.Sprintf("%02X", b)
			}
			mac = strings.Join(hexs, ":")
		} else {
			clean := regexp.MustCompile(`[^0-9A-Fa-f]`).ReplaceAllString(valueString(p), "")
			if len(clean) == 12 {
				clean = strings.ToUpper(clean)
				mac = strings.Join([]string{clean[0:2], clean[2:4], clean[4:6], clean[6:8], clean[8:10], clean[10:12]}, ":")
			}
		}
		if mac != "" {
			out[ip] = mac
		}
	}
	return out, nil
}

// IfNames maps ifIndex -> interface name (ifName with ifDescr fallback).
func IfNames(host string, params Params) map[int]string {
	names := map[int]string{}
	collect := func(base string) {
		pdus, err := Walk(host, params, base)
		if err != nil {
			return
		}
		for _, p := range pdus {
			s := suffix(p.Name, base)
			if idx, err := strconv.Atoi(s); err == nil {
				names[idx] = strings.TrimSpace(valueString(p))
			}
		}
	}
	collect("1.3.6.1.2.1.31.1.1.1.1") // ifName
	if len(names) == 0 {
		collect("1.3.6.1.2.1.2.2.1.2") // ifDescr
	}
	return names
}

// bridgeMap maps dot1dBasePort -> ifIndex.
func bridgeMap(host string, params Params) map[int]int {
	base := "1.3.6.1.2.1.17.1.4.1.2"
	out := map[int]int{}
	pdus, err := Walk(host, params, base)
	if err != nil {
		return out
	}
	for _, p := range pdus {
		s := suffix(p.Name, base)
		if bp, err := strconv.Atoi(s); err == nil {
			ifIdx, _ := strconv.Atoi(strings.TrimSpace(valueString(p)))
			out[bp] = ifIdx
		}
	}
	return out
}

type Neighbor struct {
	LocalPort      string `json:"local_port"`
	RemoteSys      string `json:"remote_sys"`
	RemotePort     string `json:"remote_port"`
	RemotePortDesc string `json:"remote_port_desc"`
}

var hexLooking = regexp.MustCompile(`^([0-9A-Fa-f]{2}[ :.-]?){4,}$`)

// LldpNeighbors walks the LLDP remote table (.9 sysName, .7 portId, .8 portDesc).
// Index: <timeMark>.<localPortNum>.<remIndex>.
func LldpNeighbors(host string, params Params) ([]Neighbor, error) {
	base := "1.0.8802.1.1.2.1.4.1.1"
	sysPdus, err := Walk(host, params, base+".9")
	if err != nil {
		return nil, err
	}
	if len(sysPdus) == 0 {
		return nil, fmt.Errorf("no LLDP remote table entries")
	}
	portVals := map[string]string{}
	if pdus, err := Walk(host, params, base+".7"); err == nil {
		for _, p := range pdus {
			portVals[suffix(p.Name, base+".7")] = strings.TrimSpace(valueString(p))
		}
	}
	descVals := map[string]string{}
	if pdus, err := Walk(host, params, base+".8"); err == nil {
		for _, p := range pdus {
			descVals[suffix(p.Name, base+".8")] = strings.TrimSpace(valueString(p))
		}
	}
	ifNames := IfNames(host, params)
	bmap := bridgeMap(host, params)

	neighbors := []Neighbor{}
	for _, p := range sysPdus {
		s := suffix(p.Name, base+".9")
		parts := strings.Split(s, ".")
		if len(parts) != 3 {
			continue
		}
		localNum, _ := strconv.Atoi(parts[1])
		localName := ifNames[localNum]
		if localName == "" {
			if idx, ok := bmap[localNum]; ok {
				localName = ifNames[idx]
			}
		}
		if localName == "" {
			localName = "Port " + strconv.Itoa(localNum)
		}
		remotePort := portVals[s]
		remoteDesc := descVals[s]
		// Port id can arrive as raw hex bytes (MAC-based ids); prefer readable desc
		if remotePort == "" || hexLooking.MatchString(remotePort) {
			if remoteDesc != "" {
				remotePort = remoteDesc
			}
		}
		neighbors = append(neighbors, Neighbor{
			LocalPort:      localName,
			RemoteSys:      strings.TrimSpace(valueString(p)),
			RemotePort:     remotePort,
			RemotePortDesc: remoteDesc,
		})
	}
	return neighbors, nil
}

type FdbEntry struct {
	Mac  string `json:"mac"`
	Port string `json:"port"`
}

// BridgeFdb walks dot1dTpFdbPort; index = 6 decimal MAC bytes.
func BridgeFdb(host string, params Params) ([]FdbEntry, error) {
	base := "1.3.6.1.2.1.17.4.3.1.2"
	pdus, err := Walk(host, params, base)
	if err != nil {
		return nil, err
	}
	ifNames := IfNames(host, params)
	bmap := bridgeMap(host, params)

	entries := []FdbEntry{}
	for _, p := range pdus {
		s := suffix(p.Name, base)
		bytesParts := strings.Split(s, ".")
		if len(bytesParts) != 6 {
			continue
		}
		hexs := make([]string, 6)
		ok := true
		for i, b := range bytesParts {
			n, err := strconv.Atoi(b)
			if err != nil || n < 0 || n > 255 {
				ok = false
				break
			}
			hexs[i] = fmt.Sprintf("%02X", n)
		}
		if !ok {
			continue
		}
		mac := strings.Join(hexs, ":")
		if mac == "00:00:00:00:00:00" {
			continue
		}
		bp, _ := strconv.Atoi(strings.TrimSpace(valueString(p)))
		ifIdx, found := bmap[bp]
		if !found {
			ifIdx = bp
		}
		portName := ifNames[ifIdx]
		if portName == "" {
			portName = "Port " + strconv.Itoa(bp)
		}
		entries = append(entries, FdbEntry{Mac: mac, Port: portName})
	}
	return entries, nil
}
