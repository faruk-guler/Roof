package snmpx_test

import (
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"

	"fantom/internal/snmpx"
	"fantom/internal/snmpx/snmptest"
)

func TestQueriesUseTheConfiguredPortVersionAndCommunity(t *testing.T) {
	const arp = ".1.3.6.1.2.1.4.22.1.2.1."
	entries := []snmptest.Entry{
		{OID: ".1.3.6.1.2.1.1.5.0", Type: gosnmp.OctetString, Value: "core-sw"},
		{OID: arp + "10.0.0.5", Type: gosnmp.OctetString, Value: []byte{0, 1, 2, 3, 4, 5}},
		{OID: arp + "10.0.0.6", Type: gosnmp.OctetString, Value: []byte{0, 1, 2, 3, 4, 6}},
	}
	for name, version := range map[string]gosnmp.SnmpVersion{"v1": gosnmp.Version1, "v2c": gosnmp.Version2c} {
		agent := snmptest.Start(t, "my.secret/1", entries)
		p := snmpx.Params{Community: "my.secret/1", Port: agent.Port, Version: name}

		if got := snmpx.SysName("127.0.0.1", p); got != "core-sw" {
			t.Errorf("%s: SysName = %q", name, got)
		}
		table, err := snmpx.ArpTable("127.0.0.1", p)
		if err != nil || len(table) != 2 || table["10.0.0.6"] != "00:01:02:03:04:06" {
			t.Errorf("%s: ArpTable = %v, %v", name, table, err)
		}
		other := gosnmp.Version1 + gosnmp.Version2c - version
		if agent.Requests(version) == 0 || agent.Requests(other) != 0 {
			t.Errorf("%s: wrong protocol version was used", name)
		}
	}
}

func TestVersion3(t *testing.T) {
	entries := []snmptest.Entry{{OID: ".1.3.6.1.2.1.1.5.0", Type: gosnmp.OctetString, Value: "core-sw"}}
	for i := 1; i <= 25; i++ { // more than one packet
		entries = append(entries, snmptest.Entry{OID: ".1.3.6.1.2.1.4.22.1.2.1.10.0.0." + string(rune('0'+i/10)) + string(rune('0'+i%10)),
			Type: gosnmp.OctetString, Value: []byte{0, 1, 2, 3, 4, byte(i)}})
	}
	try := func(auth, priv string) {
		t.Run(auth+"-"+priv, func(t *testing.T) {
			t.Parallel()
			p := snmpx.Params{Version: "v3", User: "roof", Auth: auth, Priv: priv}
			user := &gosnmp.UsmSecurityParameters{UserName: "roof", AuthenticationProtocol: gosnmp.NoAuth, PrivacyProtocol: gosnmp.NoPriv}
			flags := gosnmp.NoAuthNoPriv
			if auth != "" {
				p.AuthPassword, flags = "auth-password", gosnmp.AuthNoPriv
				user.AuthenticationProtocol, user.AuthenticationPassphrase = snmpx.AuthProtocols[auth], p.AuthPassword
			}
			if priv != "" {
				p.PrivPassword, flags = "priv-password", gosnmp.AuthPriv
				user.PrivacyProtocol, user.PrivacyPassphrase = snmpx.PrivProtocols[priv], p.PrivPassword
			}
			p.Port = snmptest.StartV3(t, flags, user, entries).Port
			if got := snmpx.SysName("127.0.0.1", p); got != "core-sw" {
				t.Errorf("SysName = %q", got)
			}
			if table, err := snmpx.ArpTable("127.0.0.1", p); err != nil || len(table) != 25 {
				t.Errorf("ArpTable = %d rows, %v", len(table), err)
			}

			wrong := []snmpx.Params{}
			if auth != "" {
				bad := p
				bad.User = "somebody"
				wrong = append(wrong, bad)
				bad = p
				bad.AuthPassword = "wrong-password"
				wrong = append(wrong, bad)
			}
			if priv != "" {
				bad := p
				bad.PrivPassword = "wrong-password"
				wrong = append(wrong, bad)
				bad = p
				bad.Priv = ""
				wrong = append(wrong, bad)
			}
			for n, bad := range wrong {
				_, err := snmpx.ArpTable("127.0.0.1", bad)
				if !snmpx.Rejected(err) || !strings.Contains(snmpx.Reason(err, bad), "rejected") {
					t.Errorf("wrong sign-in %d: %v", n, err)
				}
			}
		})
	}
	try("", "")
	for auth := range snmpx.AuthProtocols {
		try(auth, "")
		try(auth, "AES")
	}
	for priv := range snmpx.PrivProtocols {
		if priv != "AES" {
			try("SHA", priv)
			try("SHA256", priv)
		}
	}
}

func TestADeviceWithItsOwnCommunityIsNotReadWithVersion3(t *testing.T) {
	p := snmpx.Params{Version: "v3", User: "roof", Community: "public"}
	if p.With("") != p {
		t.Error("without a community the settings apply")
	}
	if got := p.With("old"); got.Version != "v2c" || got.Community != "old" {
		t.Errorf("With = %+v", got)
	}
	p.Version = "v1"
	if got := p.With("old"); got.Version != "v1" {
		t.Errorf("v1 must stay v1: %+v", got)
	}
}
