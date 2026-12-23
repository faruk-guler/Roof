package netutil

import (
	"maps"
	"testing"
)

func TestParseNeighbors(t *testing.T) {
	windows := `
Interface: 192.168.44.1 --- 0xa
  Internet Address      Physical Address      Type
  192.168.44.130        00-0c-29-1c-a5-32     dynamic
  192.168.44.255        ff-ff-ff-ff-ff-ff     static
  224.0.0.22            01-00-5e-00-00-16     static
`
	turkish := `
Arabirim: 192.168.1.10 --- 0x5
  Internet Adresi       Fiziksel Adres        Tür
  192.168.1.1           a4-2b-b0-11-22-33     dinamik
`
	linux := `IP address       HW type     Flags       HW address            Mask     Device
192.168.1.20     0x1         0x2         52:54:00:ab:cd:ef     *        eth0
192.168.1.21     0x1         0x0         00:00:00:00:00:00     *        eth0
`
	cases := []struct {
		name, out string
		want      map[string]string
	}{
		{"windows", windows, map[string]string{"192.168.44.130": "00:0C:29:1C:A5:32"}},
		{"turkish", turkish, map[string]string{"192.168.1.1": "A4:2B:B0:11:22:33"}},
		{"linux", linux, map[string]string{"192.168.1.20": "52:54:00:AB:CD:EF"}},
		{"empty", "", map[string]string{}},
	}
	for _, c := range cases {
		if got := parseNeighbors(c.out); !maps.Equal(got, c.want) {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	for _, mac := range parseNeighbors(windows + turkish + linux) {
		if !ValidMAC(mac) {
			t.Errorf("not a valid MAC for the form: %s", mac)
		}
	}
}

func TestCleanPTR(t *testing.T) {
	for in, want := range map[string]string{
		"web01.example.org.":                         "web01.example.org",
		"www.example.edu.tr.218.27.194.in-addr.arpa": "www.example.edu.tr",
		"host.example.org.27.194.IN-ADDR.ARPA.":      "host.example.org",
		"66.218.27.194.in-addr.arpa":                 "",
		"plain":                                      "plain",
	} {
		if got := CleanPTR(in); got != want {
			t.Errorf("CleanPTR(%q) = %q, want %q", in, got, want)
		}
	}
}
