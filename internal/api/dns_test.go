package api

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"fantom/internal/db"
)

// dnsServer answers like a company DNS server, on UDP and TCP.
func dnsServer(t *testing.T, erp *atomic.Value) string {
	t.Helper()
	dnsTry = 300 * time.Millisecond
	t.Cleanup(func() { dnsTry = 2 * time.Second })
	answer := func(packet []byte, udp bool) []byte {
		var q dnsmessage.Message
		if q.Unpack(packet) != nil || len(q.Questions) != 1 {
			return nil
		}
		ask := q.Questions[0]
		m := dnsmessage.Message{Header: dnsmessage.Header{ID: q.ID, Response: true}, Questions: q.Questions}
		add := func(ip string) {
			h := dnsmessage.ResourceHeader{Name: ask.Name, Class: dnsmessage.ClassINET, TTL: 60}
			if p := net.ParseIP(ip); p.To4() != nil && ask.Type == dnsmessage.TypeA {
				m.Answers = append(m.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AResource{A: [4]byte(p.To4())}})
			} else if p.To4() == nil && ask.Type == dnsmessage.TypeAAAA {
				m.Answers = append(m.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AAAAResource{AAAA: [16]byte(p)}})
			}
		}
		switch ask.Name.String() {
		case "erp.corp.local.":
			add(erp.Load().(string))
			add("fd00::5")
		case "two.corp.local.":
			add("10.0.0.8")
			add("10.0.0.7")
		case "six.corp.local.":
			add("fd00::6")
		case "long.corp.local.":
			if m.Truncated = udp; !udp {
				add("10.0.0.9")
			}
		case "empty.corp.local.":
		case "silent.corp.local.":
			return nil
		case "refused.corp.local.":
			m.RCode = dnsmessage.RCodeRefused
		default:
			m.RCode = dnsmessage.RCodeNameError
		}
		out, _ := m.Pack()
		return out
	}

	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := net.Listen("tcp4", udp.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udp.Close(); tcp.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			if out := answer(buf[:n], true); out != nil {
				udp.WriteTo([]byte("not a DNS message"), from) // must be skipped
				udp.WriteTo(out, from)
			}
		}
	}()
	go func() {
		for {
			conn, err := tcp.Accept()
			if err != nil {
				return
			}
			var size [2]byte
			io.ReadFull(conn, size[:])
			buf := make([]byte, binary.BigEndian.Uint16(size[:]))
			io.ReadFull(conn, buf)
			out := answer(buf, false)
			conn.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(out))), out...))
			conn.Close()
		}
	}()
	return udp.LocalAddr().String()
}

func TestProbeDNS(t *testing.T) {
	var erp atomic.Value
	erp.Store("10.0.0.5")
	server := dnsServer(t, &erp)
	for _, c := range []struct{ name, expected, answer, err string }{
		{"erp", "", "10.0.0.5", ""},
		{"erp", "10.0.0.5", "10.0.0.5", ""}, // its IPv6 address does not matter
		{"erp", "10.0.0.5, fd00::5", "10.0.0.5, fd00::5", ""},
		{"erp", "10.0.0.6", "10.0.0.5", "answers 10.0.0.5 instead of 10.0.0.6"},
		{"two", "10.0.0.7 10.0.0.8", "10.0.0.7, 10.0.0.8", ""},
		{"two", "10.0.0.7", "10.0.0.7, 10.0.0.8", "instead of 10.0.0.7"},
		{"six", "", "fd00::6", ""},
		{"long", "10.0.0.9", "10.0.0.9", ""},
		{"empty", "", "", "has no IP address"},
		{"nobody", "", "", "does not know this name"},
		{"refused", "", "", "refuses"},
		{"silent", "", "", "No answer from the DNS server"},
	} {
		res := probeDNS(context.Background(), c.name+".corp.local@"+server, c.expected)
		if res.up != (c.err == "") || res.answer != c.answer || !strings.Contains(res.err, c.err) {
			t.Errorf("%s, expected %q: %+v", c.name, c.expected, res)
		}
	}
}

func TestDNSMonitor(t *testing.T) {
	quickMonitors(t)
	var erp atomic.Value
	erp.Store("10.0.0.5")
	server := dnsServer(t, &erp)
	entry := map[string]any{"kind": "dns", "target": "ERP.corp.local", "dns_server": server, "expected": "10.0.0.5"}
	if body := run(t, saveMonitor, "save_monitor", entry); body["status"] != "success" {
		t.Fatalf("add = %v", body)
	}
	row := siteRow(t)
	if db.Str(row, "state") != "up" || db.Str(row, "name") != "erp.corp.local" || db.Str(row, "answer") != "10.0.0.5" || alarms() != 0 {
		t.Fatalf("first check: %v", row)
	}

	erp.Store("10.0.0.66")
	CheckMonitors(context.Background())
	CheckMonitors(context.Background())
	if row = siteRow(t); db.Str(row, "state") != "down" || !strings.Contains(db.Str(row, "error"), "10.0.0.66 instead of 10.0.0.5") || alarms() != 1 {
		t.Errorf("changed address: %v, %d alarms", row, alarms())
	}

	// The server moved on purpose: the new address is entered and checked at once.
	entry["id"], entry["expected"] = row["id"], "10.0.0.66"
	run(t, saveMonitor, "save_monitor", entry)
	if row = siteRow(t); db.Str(row, "state") != "up" || db.Str(row, "expected") != "10.0.0.66" {
		t.Errorf("after the edit: %v", row)
	}

	for _, bad := range []map[string]any{
		{"target": "a.corp.local", "dns_server": ""},
		{"target": "a.corp.local", "dns_server": "10.0.0.1:99999"},
		{"target": "10.0.0.5", "dns_server": "10.0.0.1"},
		{"target": "a.corp.local", "dns_server": "10.0.0.1", "expected": "10.0.0"},
	} {
		bad["kind"] = "dns"
		if body := run(t, saveMonitor, "save_monitor", bad); body["status"] == "success" {
			t.Errorf("accepted: %v", bad)
		}
	}
	if countQuery("SELECT COUNT(*) FROM monitors") != 1 {
		t.Error("a refused entry was saved")
	}
}

func TestDNSTarget(t *testing.T) {
	for in, want := range map[string]string{
		"Erp.Corp.local.@10.0.0.1": "erp.corp.local@10.0.0.1", "erp@dc1.corp.local:5353": "erp@dc1.corp.local:5353",
		"erp@10.0.0.1:53": "erp@10.0.0.1", "erp@fd00::1": "erp@fd00::1", "erp@[fd00::1]:5353": "erp@[fd00::1]:5353",
		"erp@": "", "@10.0.0.1": "", "erp@a b": "", "https://erp@10.0.0.1": "", "erp": "",
	} {
		if got, err := normalizeTarget("dns", in); got != want || (err == nil) != (want != "") {
			t.Errorf("normalizeTarget(dns, %q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if !isInternalTarget(context.Background(), "dns", "example.com@10.0.0.1") || isInternalTarget(context.Background(), "dns", "erp.local@8.8.8.8:53") {
		t.Error("the DNS server decides whether internet is needed, not the name")
	}
	if targetHost("dns", "www.example.com@10.0.0.1") != "www.example.com" {
		t.Error("the domain is that of the name")
	}
}
