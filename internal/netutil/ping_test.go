package netutil

import "testing"

func TestReadPing(t *testing.T) {
	for _, c := range []struct {
		out string
		ms  int
		ok  bool
	}{
		{"Reply from 10.0.0.5: bytes=32 time=12ms TTL=57", 12, true},
		{"10.0.0.5 cevabı: bayt=32 süre<1ms TTL=128\r\n\r\nEn Az = 7ms", 1, true},
		{"64 bytes from 10.0.0.5: icmp_seq=1 ttl=64 time=3.45 ms", 3, true},
		{"Reply from 10.0.0.1: Destination host unreachable.", 0, false},
		{"Request timed out.", 0, false},
	} {
		if ms, ok := readPing(c.out); ms != c.ms || ok != c.ok {
			t.Errorf("%q = %d, %v", c.out, ms, ok)
		}
	}
}
