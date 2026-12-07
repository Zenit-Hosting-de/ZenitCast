package source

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
	"time"
)

// errBlockedAddress is returned when a source request would connect to an
// address that is never a legitimate feed host.
var errBlockedAddress = errors.New("source: address not allowed")

// metadataAddrs are cloud metadata endpoints outside the link-local range.
var metadataAddrs = map[netip.Addr]bool{
	netip.MustParseAddr("100.100.100.200"): true, // Alibaba Cloud
	netip.MustParseAddr("fd00:ec2::254"):   true, // AWS IPv6
}

var (
	thisNetwork = netip.MustParsePrefix("0.0.0.0/8")
	nat64       = netip.MustParsePrefix("64:ff9b::/96")
	sharedSpace = netip.MustParsePrefix("100.64.0.0/10") // RFC 6598 carrier-grade NAT
)

// blockedAddr reports whether a source request must not connect to a: loopback,
// link-local (including the 169.254.169.254 metadata endpoint), unspecified,
// multicast and known cloud metadata addresses. Private ranges stay allowed for
// intranet feeds unless ClientOptions.BlockPrivate is set (see privateAddr).
func blockedAddr(a netip.Addr) bool {
	a = canonicalAddr(a)
	return !a.IsValid() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() ||
		thisNetwork.Contains(a) || metadataAddrs[a]
}

// privateAddr reports whether a is in a private range: RFC 1918, RFC 4193
// unique local (fc00::/7) or RFC 6598 shared address space (100.64.0.0/10).
func privateAddr(a netip.Addr) bool {
	a = canonicalAddr(a)
	return a.IsPrivate() || sharedSpace.Contains(a)
}

// canonicalAddr unmaps IPv4-mapped and NAT64 addresses to plain IPv4.
func canonicalAddr(a netip.Addr) netip.Addr {
	a = a.Unmap()
	if nat64.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	return a
}

// checkDialAddr refuses connections to blocked addresses and, with
// blockPrivate, to private ranges as well.
func checkDialAddr(ap netip.AddrPort, blockPrivate bool) error {
	if blockedAddr(ap.Addr()) || (blockPrivate && privateAddr(ap.Addr())) {
		return fmt.Errorf("%w: %s", errBlockedAddress, ap.Addr())
	}
	return nil
}

// dialGuard checks the resolved address of every connection a source client
// opens (tests replace it to reach httptest servers on loopback).
var dialGuard = checkDialAddr

// ClientOptions configure NewClient.
type ClientOptions struct {
	// Timeout of a whole request (default DefaultHTTPTimeout).
	Timeout time.Duration
	// BlockPrivate additionally refuses private ranges (RFC 1918, unique
	// local IPv6, 100.64.0.0/10). Off by default so intranet feeds work.
	BlockPrivate bool
}

// NewClient returns an HTTP client for source plugins that refuses
// loopback, link-local and metadata addresses (and private ranges with
// BlockPrivate). Pass it as HTTPOptions.HTTPClient.
func NewClient(o ClientOptions) *http.Client {
	if o.Timeout <= 0 {
		o.Timeout = DefaultHTTPTimeout
	}
	return newGuardedClient(o.Timeout, o.BlockPrivate)
}

// newSourceClient returns the default HTTP client of the source plugins
// (private ranges allowed).
func newSourceClient(timeout time.Duration) *http.Client { return newGuardedClient(timeout, false) }

// newGuardedClient returns a client whose address check runs on the
// connected socket, so it also covers redirects and DNS answers that change
// between polls. Connections to an HTTP proxy from the environment are not
// checked; the proxy resolves the target.
func newGuardedClient(timeout time.Duration, blockPrivate bool) *http.Client {
	var proxies sync.Map // canonical proxy address -> true
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: %s", errBlockedAddress, address)
			}
			return dialGuard(ap, blockPrivate)
		},
	}
	plain := &net.Dialer{Timeout: dialer.Timeout, KeepAlive: dialer.KeepAlive}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		u, err := http.ProxyFromEnvironment(req)
		if u != nil {
			proxies.Store(proxyAddr(u), true)
		}
		return u, err
	}
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if _, ok := proxies.Load(addr); ok {
			return plain.DialContext(ctx, network, addr)
		}
		return dialer.DialContext(ctx, network, addr)
	}
	return &http.Client{Timeout: timeout, Transport: tr}
}

// proxyAddr is the host:port the transport dials for proxy u.
func proxyAddr(u *url.URL) string {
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
