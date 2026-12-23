// Package snmptest is a tiny read-only SNMP agent for tests. Nothing in the
// program imports it, so it is not part of the binary.
package snmptest

import (
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gosnmp/gosnmp"
)

// Entry is one object the agent serves; entries must be in OID order.
type Entry struct {
	OID   string // with a leading dot
	Type  gosnmp.Asn1BER
	Value any
}

type Agent struct {
	Port int

	mu       sync.Mutex
	entries  []Entry
	versions map[gosnmp.SnmpVersion]int
	v3       *gosnmp.GoSNMP // nil = v1 and v2c
}

// Requests returns how many requests arrived with the given version.
func (a *Agent) Requests(v gosnmp.SnmpVersion) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.versions[v]
}

// Set replaces what the agent serves.
func (a *Agent) Set(entries []Entry) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = entries
}

// Start serves entries on a free port of 127.0.0.1 until the test ends.
// Requests with another community are ignored, as real devices do.
func Start(t *testing.T, community string, entries []Entry) *Agent {
	t.Helper()
	return start(t, community, nil, entries)
}

// StartV3 serves entries to one SNMP v3 user only.
func StartV3(t *testing.T, flags gosnmp.SnmpV3MsgFlags, user *gosnmp.UsmSecurityParameters, entries []Entry) *Agent {
	t.Helper()
	return start(t, "", V3(flags, user), entries)
}

// V3 describes the user for Serve.
func V3(flags gosnmp.SnmpV3MsgFlags, user *gosnmp.UsmSecurityParameters) *gosnmp.GoSNMP {
	user.AuthoritativeEngineID, user.AuthoritativeEngineBoots, user.AuthoritativeEngineTime = "\x80\x00\x1f\x88\x04roof", 3, 1000
	return &gosnmp.GoSNMP{Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, MsgFlags: flags, SecurityParameters: user}
}

func start(t *testing.T, community string, v3 *gosnmp.GoSNMP, entries []Entry) *Agent {
	t.Helper()
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return Serve(conn, community, v3, entries)
}

// Serve answers on conn until it is closed.
func Serve(conn net.PacketConn, community string, v3 *gosnmp.GoSNMP, entries []Entry) *Agent {
	a := &Agent{Port: conn.LocalAddr().(*net.UDPAddr).Port, versions: map[gosnmp.SnmpVersion]int{}, entries: entries, v3: v3}
	go func() {
		buf := make([]byte, 65535)
		for {
			n, peer, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			packet := append([]byte(nil), buf[:n]...)
			if v3 != nil {
				if out := a.answerV3(packet); out != nil {
					conn.WriteTo(out, peer)
				}
				continue
			}
			req, err := (&gosnmp.GoSNMP{}).SnmpDecodePacket(packet)
			if err != nil {
				continue
			}
			a.mu.Lock()
			a.versions[req.Version]++
			entries := a.entries
			a.mu.Unlock()
			if req.Community != community || len(req.Variables) == 0 {
				continue
			}
			if out, err := answer(req, entries).MarshalMsg(); err == nil {
				conn.WriteTo(out, peer)
			}
		}
	}()
	return a
}

// answerV3 follows RFC 3414: a request without the engine ID, or one that does
// not match the user, gets an unsigned report; the others a sealed answer.
func (a *Agent) answerV3(packet []byte) []byte {
	report := func(counter string, id uint32) []byte {
		usm := a.v3.SecurityParameters.Copy().(*gosnmp.UsmSecurityParameters)
		usm.UserName = ""
		out, _ := (&gosnmp.SnmpPacket{Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel, MsgFlags: gosnmp.NoAuthNoPriv,
			SecurityParameters: usm, ContextEngineID: usm.AuthoritativeEngineID, MsgID: id, PDUType: gosnmp.Report,
			Variables: []gosnmp.SnmpPDU{{Name: ".1.3.6.1.6.3.15.1.1." + counter + ".0", Type: gosnmp.Counter32, Value: uint32(1)}}}).MarshalMsg()
		return out
	}
	req, err := a.v3.UnmarshalTrap(packet, true) // checks user and signature, and decrypts
	if err != nil {
		return report("5", 0) // usmStatsWrongDigests
	}
	if req.SecurityParameters.(*gosnmp.UsmSecurityParameters).UserName == "" {
		return report("4", req.MsgID) // usmStatsUnknownEngineIDs
	}
	if req.MsgFlags&gosnmp.AuthPriv != a.v3.MsgFlags {
		return report("1", req.MsgID) // usmStatsUnsupportedSecLevels
	}
	a.mu.Lock()
	a.versions[gosnmp.Version3]++
	entries := a.entries
	a.mu.Unlock()
	res := answer(req, entries)
	res.MsgID, res.MsgFlags, res.SecurityModel = req.MsgID, a.v3.MsgFlags, gosnmp.UserSecurityModel
	res.SecurityParameters, res.ContextEngineID = a.v3.SecurityParameters.Copy(), req.ContextEngineID
	if a.v3.MsgFlags == gosnmp.AuthPriv {
		if err := a.v3.SecurityParameters.InitPacket(res); err != nil {
			return nil
		}
	}
	out, _ := res.MarshalMsg()
	return out
}

func answer(req *gosnmp.SnmpPacket, entries []Entry) *gosnmp.SnmpPacket {
	res := &gosnmp.SnmpPacket{Version: req.Version, Community: req.Community,
		PDUType: gosnmp.GetResponse, RequestID: req.RequestID}
	oid := req.Variables[0].Name
	limit := 1
	if req.PDUType == gosnmp.GetBulkRequest {
		limit = 10
	}
	for _, e := range entries {
		match := less(oid, e.OID)
		if req.PDUType == gosnmp.GetRequest {
			match = oid == e.OID
		}
		if match && len(res.Variables) < limit {
			res.Variables = append(res.Variables, gosnmp.SnmpPDU{Name: e.OID, Type: e.Type, Value: e.Value})
		}
	}
	if len(res.Variables) == 0 {
		if req.Version == gosnmp.Version1 {
			res.Error, res.ErrorIndex = gosnmp.NoSuchName, 1
			res.Variables = []gosnmp.SnmpPDU{{Name: oid, Type: gosnmp.Null}}
		} else {
			res.Variables = []gosnmp.SnmpPDU{{Name: oid, Type: gosnmp.EndOfMibView}}
		}
	}
	return res
}

func less(a, b string) bool {
	x, y := strings.Split(strings.Trim(a, "."), "."), strings.Split(strings.Trim(b, "."), ".")
	for i := 0; i < len(x) && i < len(y); i++ {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m < n
		}
	}
	return len(x) < len(y)
}
