package api

import (
	"context"
	"fmt"
	"net/url"
	"testing"
)

func TestDNSLookupLikeNslookup(t *testing.T) {
	openTestDB(t)
	sub := mustExec(t, "INSERT INTO subnets (subnet, mask, name) VALUES ('192.0.2.0', 24, 'pub')")
	mustExec(t, "INSERT INTO ip_addresses (subnet_id, ip, hostname) VALUES (?, '192.0.2.5', 'web01')", sub)
	old := nslookup
	t.Cleanup(func() { nslookup = old })
	asked := []string{}
	nslookup = func(_ context.Context, q string, reverse bool) []string {
		asked = append(asked, q)
		switch {
		case reverse && q == "192.0.2.5":
			return []string{"web.example.org."}
		case !reverse && q == "portal.example.org":
			return []string{"192.0.2.9", "198.51.100.1", "192.0.2.9"}
		}
		return nil
	}
	lookup := func(q string) string {
		out := []string{}
		for _, a := range get(t, dnsLookup, "q="+url.QueryEscape(q))["answers"].([]any) {
			m := a.(map[string]any)
			out = append(out, fmt.Sprint(m["name"], " ", m["ip"], " ", m["subnet_name"], " ", m["recorded"], " ", m["hostname"]))
		}
		return fmt.Sprint(out)
	}
	if got := lookup("192.0.2.5"); got != "[web.example.org 192.0.2.5 pub true web01]" {
		t.Errorf("address: %s", got)
	}
	if got := lookup("Portal.example.org."); got != "[portal.example.org 192.0.2.9 pub false  portal.example.org 198.51.100.1 <nil> <nil> <nil>]" {
		t.Errorf("name: %s", got)
	}
	asked = nil
	for _, q := range []string{"web01", "a b.org", "http://x.org", "::1"} {
		if got := lookup(q); got != "[]" {
			t.Errorf("%q: %s", q, got)
		}
	}
	if len(asked) != 0 {
		t.Errorf("asked DNS for %v", asked)
	}
}
