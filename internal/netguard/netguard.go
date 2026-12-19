// Package netguard refuses outgoing connections to addresses that are never
// a legitimate remote host: loopback, link-local (including the
// 169.254.169.254 cloud metadata endpoint), unspecified, multicast and other
// known metadata addresses. Private ranges are allowed unless a caller asks
// to block them too, so intranet hosts keep working.
//
// The check runs on the connected socket address (net.Dialer.Control), so it
// also covers redirects and DNS answers that change between requests.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"syscall"
)

// ErrBlocked is returned (wrapped) when a connection to a refused address is
// attempted.
var ErrBlocked = errors.New("address not allowed")

// metadataAddrs are cloud metadata endpoints outside the link-local range.
var metadataAddrs = map[netip.Addr]bool{
	netip.MustParseAddr("100.100.100.200"): true, // Alibaba Cloud
	netip.MustParseAddr("168.63.129.16"):   true, // Azure WireServer / platform metadata
	netip.MustParseAddr("fd00:ec2::254"):   true, // AWS IPv6
}

var (
	thisNetwork      = netip.MustParsePrefix("0.0.0.0/8")
	nat64            = netip.MustParsePrefix("64:ff9b::/96")
	nat64Local       = netip.MustParsePrefix("64:ff9b:1::/48")  // RFC 8215 local-use
	sixToFour        = netip.MustParsePrefix("2002::/16")       // RFC 3056 (deprecated)
	teredo           = netip.MustParsePrefix("2001::/32")       // RFC 4380
	ipv4Translated   = netip.MustParsePrefix("::ffff:0:0:0/96") // RFC 2765
	ipv4Compatible   = netip.MustParsePrefix("::/96")           // RFC 4291 (deprecated)
	sharedSpace      = netip.MustParsePrefix("100.64.0.0/10")   // RFC 6598 carrier-grade NAT
	limitedBroadcast = netip.AddrFrom4([4]byte{255, 255, 255, 255})
)

// Blocked reports whether a connection to a must always be refused:
// loopback, link-local (including the 169.254.169.254 metadata endpoint),
// unspecified, multicast, limited broadcast, 0.0.0.0/8 and known cloud
// metadata addresses (including IPv4 embedded in transition prefixes such as
// NAT64, 6to4 and Teredo). Private ranges are not blocked (see Private).
func Blocked(a netip.Addr) bool {
	a = Canonical(a)
	if server, client, ok := teredoAddrs(a); ok {
		return Blocked(server) || Blocked(client)
	}
	return !a.IsValid() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() ||
		a == limitedBroadcast || thisNetwork.Contains(a) || metadataAddrs[a]
}

// Private reports whether a is in a private range: RFC 1918, RFC 4193
// unique local (fc00::/7), RFC 6598 shared address space (100.64.0.0/10) or
// RFC 8215 local-use NAT64 (64:ff9b:1::/48), including embedded IPv4
// addresses in transition prefixes.
func Private(a netip.Addr) bool {
	a = Canonical(a)
	if server, client, ok := teredoAddrs(a); ok {
		return Private(server) || Private(client)
	}
	return a.IsPrivate() || sharedSpace.Contains(a) || nat64Local.Contains(a)
}

// Canonical strips any IPv6 zone identifier and unmaps IPv4-mapped,
// IPv4-translated (RFC 2765), deprecated IPv4-compatible (RFC 4291),
// NAT64 (RFC 6052), and 6to4 (RFC 3056) addresses to plain IPv4.
func Canonical(a netip.Addr) netip.Addr {
	a = a.WithZone("").Unmap()
	if nat64.Contains(a) || ipv4Translated.Contains(a) ||
		(ipv4Compatible.Contains(a) && !a.IsUnspecified() && !a.IsLoopback()) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	} else if sixToFour.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]})
	}
	return a
}

func teredoAddrs(a netip.Addr) (server, client netip.Addr, ok bool) {
	if !teredo.Contains(a) {
		return netip.Addr{}, netip.Addr{}, false
	}
	b := a.As16()
	server = netip.AddrFrom4([4]byte{b[4], b[5], b[6], b[7]})
	client = netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]})
	return server, client, true
}

// Check refuses blocked addresses and, with blockPrivate, private ranges as
// well. The error wraps ErrBlocked.
func Check(ap netip.AddrPort, blockPrivate bool) error {
	if Blocked(ap.Addr()) || (blockPrivate && Private(ap.Addr())) {
		return fmt.Errorf("%w: %s", ErrBlocked, ap.Addr())
	}
	return nil
}

// Guard configures tr so that every connection it opens is checked with
// check (called with the resolved socket address) before it is established.
// dialer supplies timeouts and keep-alive; its Control field is replaced on
// a copy. Connections to an HTTP proxy from the environment are not checked
// (the proxy resolves the target); tr.Proxy is set to
// http.ProxyFromEnvironment for that reason.
func Guard(tr *http.Transport, dialer *net.Dialer, check func(netip.AddrPort) error) {
	var proxies sync.Map // canonical proxy address -> true
	guarded := *dialer
	guarded.Control = func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrBlocked, address)
		}
		return check(ap)
	}
	plain := *dialer
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		u, err := http.ProxyFromEnvironment(req)
		if u != nil {
			proxies.Store(ProxyAddr(u), true)
		}
		return u, err
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if _, ok := proxies.Load(addr); ok {
			return plain.DialContext(ctx, network, addr)
		}
		return guarded.DialContext(ctx, network, addr)
	}
}

// ProxyAddr is the host:port a transport dials for proxy u.
func ProxyAddr(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}
