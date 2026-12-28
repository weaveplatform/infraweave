package egress

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"syscall"
	"time"
)

// ErrRange is a range New can't read.
var ErrRange = errors.New("invalid address range")

// Blocked is an address no connection may be made to.
type Blocked struct{ Addr netip.Addr }

// Error leaves the address out: the text reaches an account's admins, who
// could otherwise read what names resolve to inside the installation.
func (*Blocked) Error() string { return "the endpoint's address is blocked" }

// metadata are the services a cloud answers its own machines on that are in
// no link-local range: AWS's IPv6 instance metadata, and the address Azure
// configures its machines from.
var metadata = []netip.Addr{netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("168.63.129.16")}

// embedding are the IPv6 ranges whose last four bytes are an IPv4 address
// that a host or gateway may connect to instead: IPv4-compatible addresses
// and NAT64's well-known prefix. An IPv4-mapped address is unmapped.
var embedding = []netip.Prefix{netip.MustParsePrefix("::/96"), netip.MustParsePrefix("64:ff9b::/96")}

// Guard refuses addresses.
type Guard struct{ ranges []netip.Prefix }

// New answers a guard that also refuses ranges, in CIDR form.
func New(ranges []string) (*Guard, error) {
	g := &Guard{}
	for _, text := range ranges {
		p, err := netip.ParsePrefix(text)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRange, err)
		}
		if p.Addr().Is4In6() {
			if p.Bits() < 96 {
				return nil, fmt.Errorf("%w: %s covers more than IPv4-mapped addresses", ErrRange, text)
			}
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		g.ranges = append(g.ranges, p.Masked())
	}
	return g, nil
}

// Check refuses addr as a *Blocked when no connection may be made to it.
func (g *Guard) Check(addr netip.Addr) error {
	addr = addr.WithZone("").Unmap()
	candidates := []netip.Addr{addr}
	for _, p := range embedding {
		if p.Contains(addr) {
			b := addr.As16()
			candidates = append(candidates, netip.AddrFrom4([4]byte(b[12:])))
		}
	}
	for _, a := range candidates {
		if !a.IsValid() || a.IsLoopback() || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || slices.Contains(metadata, a) || g.ranged(a) {
			return &Blocked{Addr: addr}
		}
	}
	return nil
}

func (g *Guard) ranged(a netip.Addr) bool {
	for _, p := range g.ranges {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// control runs on each socket before it connects, with the address it is
// about to connect to.
func (g *Guard) control(_, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("read the endpoint's address: %w", err)
	}
	return g.Check(to.Addr())
}

// Transport answers a transport that connects only where g allows. resolver
// is the process's own when nil. A connection serves one request, so the
// next request is checked on its own.
func (g *Guard) Transport(resolver *net.Resolver) *http.Transport {
	dialer := &net.Dialer{Control: g.control, Resolver: resolver}
	return &http.Transport{
		Proxy: nil, DialContext: dialer.DialContext, DisableKeepAlives: true, DisableCompression: true,
		TLSHandshakeTimeout: 10 * time.Second,
	}
}
