// DNS monitors: asks one DNS server for a name and compares the addresses it
// gives with the expected ones. The target is stored as "name@server".
//
// The question is sent directly: the resolver of the system would also look in
// its cache and in the hosts file, and so hide what the server really says.
package api

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// dnsTry is how long one question may take; shortened in tests.
var dnsTry = 2 * time.Second

// parseAddrs reads the expected addresses, separated by commas or spaces.
func parseAddrs(text string) ([]netip.Addr, error) {
	var out []netip.Addr
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(",; \t\r\n", r) }) {
		ip, err := netip.ParseAddr(part)
		if err != nil || ip.Zone() != "" {
			return nil, fmt.Errorf("%q is not an IP address", part)
		}
		out = append(out, ip.Unmap())
	}
	return sortAddrs(out), nil
}

func sortAddrs(ips []netip.Addr) []netip.Addr {
	slices.SortFunc(ips, netip.Addr.Compare)
	return slices.Compact(ips)
}

func joinAddrs(ips []netip.Addr) string {
	out := make([]string, len(ips))
	for i, ip := range ips {
		out[i] = ip.String()
	}
	return strings.Join(out, ", ")
}

func probeDNS(ctx context.Context, target, expected string) siteResult {
	name, server, _ := strings.Cut(target, "@")
	want, err := parseAddrs(expected)
	if err != nil {
		return siteResult{err: err.Error()}
	}
	// Only the kinds of address that are expected count: a name with an
	// expected IPv4 address may have any IPv6 address. Without expectations an
	// IPv6 address will do when there is no IPv4 one.
	ask4 := len(want) == 0 || slices.ContainsFunc(want, netip.Addr.Is4)
	ask6 := slices.ContainsFunc(want, netip.Addr.Is6)

	start := time.Now()
	var got []netip.Addr
	if ask4 {
		if got, err = askDNS(ctx, server, name, dnsmessage.TypeA); err != nil {
			return siteResult{err: err.Error()}
		}
	}
	if ask6 || (len(want) == 0 && len(got) == 0) {
		more, err := askDNS(ctx, server, name, dnsmessage.TypeAAAA)
		if err != nil {
			return siteResult{err: err.Error()}
		}
		got = append(got, more...)
	}
	got = sortAddrs(got)
	res := siteResult{ms: int(time.Since(start).Milliseconds()), answer: joinAddrs(got)}
	switch {
	case len(got) == 0:
		res.err = "The DNS server has no IP address for this name"
	case len(want) > 0 && !slices.Equal(got, want):
		res.err = fmt.Sprintf("The DNS server answers %s instead of %s", res.answer, joinAddrs(want))
	default:
		res.up = true
	}
	return res
}

// askDNS returns the addresses of one type; none is not an error.
func askDNS(ctx context.Context, server, name string, qtype dnsmessage.Type) ([]netip.Addr, error) {
	if _, _, err := net.SplitHostPort(server); err != nil {
		server = net.JoinHostPort(server, "53")
	}
	qname, err := dnsmessage.NewName(strings.TrimSuffix(name, ".") + ".")
	if err != nil {
		return nil, errors.New("Invalid name")
	}
	query := dnsmessage.Message{
		Header:    dnsmessage.Header{ID: uint16(rand.Uint32()), RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: qname, Type: qtype, Class: dnsmessage.ClassINET}},
	}
	packet, err := query.Pack()
	if err != nil {
		return nil, errors.New("Invalid name")
	}

	// UDP packets get lost, so ask twice. A long answer is fetched over TCP.
	reply, err := exchangeDNS(ctx, "udp", server, packet)
	if err != nil {
		reply, err = exchangeDNS(ctx, "udp", server, packet)
	}
	if err == nil && reply.Truncated {
		reply, err = exchangeDNS(ctx, "tcp", server, packet)
	}
	if err != nil {
		var unknown *net.DNSError
		if errors.As(err, &unknown) {
			return nil, errors.New("The DNS server itself could not be found by its name")
		}
		return nil, errors.New("No answer from the DNS server")
	}

	switch reply.RCode {
	case dnsmessage.RCodeSuccess:
	case dnsmessage.RCodeNameError:
		return nil, errors.New("The DNS server does not know this name")
	case dnsmessage.RCodeRefused:
		return nil, errors.New("The DNS server refuses to answer for this name")
	case dnsmessage.RCodeServerFailure:
		return nil, errors.New("The DNS server could not look up this name (server failure)")
	default:
		return nil, fmt.Errorf("The DNS server answered with error %d", reply.RCode)
	}
	var out []netip.Addr
	for _, r := range reply.Answers {
		switch body := r.Body.(type) {
		case *dnsmessage.AResource:
			out = append(out, netip.AddrFrom4(body.A))
		case *dnsmessage.AAAAResource:
			out = append(out, netip.AddrFrom16(body.AAAA).Unmap())
		}
	}
	return out, nil
}

// exchangeDNS sends one packet and waits for the reply that belongs to it.
func exchangeDNS(ctx context.Context, network, server string, packet []byte) (*dnsmessage.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, dnsTry)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, network, server)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)

	id := binary.BigEndian.Uint16(packet)
	if network == "tcp" { // every message is preceded by its length
		packet = append(binary.BigEndian.AppendUint16(nil, uint16(len(packet))), packet...)
	}
	if _, err := conn.Write(packet); err != nil {
		return nil, err
	}
	buf := make([]byte, 65535)
	for {
		var n int
		if network == "tcp" {
			var size [2]byte
			if _, err := io.ReadFull(conn, size[:]); err != nil {
				return nil, err
			}
			n, err = io.ReadFull(conn, buf[:binary.BigEndian.Uint16(size[:])])
		} else {
			n, err = conn.Read(buf)
		}
		if err != nil {
			return nil, err
		}
		var reply dnsmessage.Message
		if reply.Unpack(buf[:n]) == nil && reply.Response && reply.ID == id {
			return &reply, nil
		}
	}
}
