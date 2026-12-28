package egress_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/weaveplatform/infraweave/internal/platform/egress"
)

func guard(t *testing.T, ranges ...string) *egress.Guard {
	t.Helper()
	g, err := egress.New(ranges)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func blocked(err error) bool {
	_, ok := errors.AsType[*egress.Blocked](err)
	return ok
}

func TestUnitAddressesThatAreAlwaysBlocked(t *testing.T) {
	g := guard(t)
	for _, addr := range []string{
		"127.0.0.1", "127.8.9.10", "::1", "0.0.0.0", "::", "169.254.169.254", "169.254.1.1", "fe80::1", "fe80::1%eth0", "fd00:ec2::254", "168.63.129.16", "::ffff:168.63.129.16",
		"224.0.0.1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", "::ffff:0.0.0.0", "::127.0.0.1", "::169.254.169.254",
		"64:ff9b::7f00:1", "64:ff9b::a9fe:a9fe",
	} {
		if err := g.Check(netip.MustParseAddr(addr)); !blocked(err) {
			t.Errorf("%s is allowed: %v", addr, err)
		}
	}
	if err := g.Check(netip.Addr{}); !blocked(err) {
		t.Errorf("no address is allowed: %v", err)
	}
	for _, addr := range []string{"10.0.0.1", "192.0.2.1", "168.63.129.17", "::ffff:192.0.2.1", "2001:db8::1", "fd00:ec2::253", "64:ff9b::c000:201"} {
		if err := g.Check(netip.MustParseAddr(addr)); err != nil {
			t.Errorf("%s is blocked: %v", addr, err)
		}
	}
}

func TestUnitRangesAreBlockedInEveryForm(t *testing.T) {
	g := guard(t, "10.0.0.0/8", "::ffff:192.168.7.9/120", "2001:db8::/32")
	for addr, want := range map[string]bool{
		"10.1.2.3": true, "::ffff:10.1.2.3": true, "64:ff9b::a01:203": true, "192.168.7.200": true, "2001:db8:1::1": true,
		"11.0.0.1": false, "192.168.8.1": false, "2001:db9::1": false,
	} {
		if err := g.Check(netip.MustParseAddr(addr)); blocked(err) != want {
			t.Errorf("%s: %v, want blocked %v", addr, err, want)
		}
	}
	for _, text := range []string{"10.0.0.0", "nonsense", "::ffff:0.0.0.0/80"} {
		if _, err := egress.New([]string{text}); !errors.Is(err, egress.ErrRange) {
			t.Errorf("%q is accepted: %v", text, err)
		}
	}
}

// own is an address of this machine that is neither loopback nor
// link-local.
func own(t *testing.T) netip.Addr {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if addr, ok := netip.AddrFromSlice(n.IP); ok && addr.Unmap().Is4() && addr.Unmap().IsGlobalUnicast() {
				return addr.Unmap()
			}
		}
	}
	t.Fatal("this machine has no address of its own")
	return netip.Addr{}
}

// names answers each question for a name's IPv4 address with the next of
// addrs, and keeps answering the last.
func names(t *testing.T, addrs ...netip.Addr) (*net.Resolver, *atomic.Int32) {
	t.Helper()
	conn, err := (&net.ListenConfig{}).ListenPacket(t.Context(), "udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	var asked atomic.Int32
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			var msg dnsmessage.Message
			if msg.Unpack(buf[:n]) != nil || len(msg.Questions) != 1 {
				continue
			}
			msg.Response, msg.RecursionAvailable, msg.Additionals = true, true, nil
			if q := msg.Questions[0]; q.Type == dnsmessage.TypeA {
				i := min(int(asked.Add(1)), len(addrs)) - 1
				msg.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: q.Name, Type: q.Type, Class: q.Class},
					Body:   &dnsmessage.AResource{A: addrs[i].As4()},
				}}
			}
			if out, err := msg.Pack(); err == nil {
				_, _ = conn.WriteTo(out, from)
			}
		}
	}()
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", conn.LocalAddr().String())
	}}, &asked
}

// receiver counts the requests that reach it on every address of this
// machine, and answers the port it listens on.
func receiver(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	var reached atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Add(1) }))
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return port, &reached
}

func get(t *testing.T, transport http.RoundTripper, url string) error {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := transport.RoundTrip(req)
	if err != nil {
		return err
	}
	return res.Body.Close()
}

// TestUnitANameThatChangesItsAddress resolves to an address of this machine
// first and to loopback after that.
func TestUnitANameThatChangesItsAddress(t *testing.T) {
	port, reached := receiver(t)
	resolver, asked := names(t, own(t), netip.MustParseAddr("127.0.0.1"))
	transport := guard(t).Transport(resolver)
	url := "http://hooks.example.com:" + port
	if err := get(t, transport, url); err != nil || reached.Load() != 1 {
		t.Fatalf("the allowed address: %v, %d requests", err, reached.Load())
	}
	if err := get(t, transport, url); !blocked(err) || reached.Load() != 1 || asked.Load() != 2 {
		t.Errorf("the blocked address: %v, %d requests after %d lookups", err, reached.Load(), asked.Load())
	}
}

func TestUnitNoProxyConnectsInTheGuardsPlace(t *testing.T) {
	port, reached := receiver(t)
	t.Setenv("HTTP_PROXY", "http://"+own(t).String()+":"+port)
	if err := get(t, guard(t).Transport(nil), "http://127.0.0.1:"+port); !blocked(err) || reached.Load() != 0 {
		t.Errorf("a blocked address behind a proxy: %v, %d requests", err, reached.Load())
	}
}

func TestUnitLiteralAddressesAreChecked(t *testing.T) {
	port, reached := receiver(t)
	for _, host := range []string{"127.0.0.1", "localhost", "[::ffff:127.0.0.1]", "0.0.0.0", "0x7f000001", "2130706433"} {
		if err := get(t, guard(t).Transport(nil), "http://"+host+":"+port); err == nil || reached.Load() != 0 {
			t.Errorf("%s was reached: %v", host, err)
		}
	}
	if (&egress.Blocked{Addr: netip.MustParseAddr("10.9.8.7")}).Error() != "the endpoint's address is blocked" {
		t.Error("the refusal names the address")
	}
}
