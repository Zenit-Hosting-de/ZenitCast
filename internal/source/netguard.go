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
)

// blockedAddr reports whether a source request must not connect to a: loopback,
// link-local (including the 169.254.169.254 metadata endpoint), unspecified,
// multicast and known cloud metadata addresses. Private ranges stay allowed for
// intranet feeds.
func blockedAddr(a netip.Addr) bool {
	a = a.Unmap()
	if nat64.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	return !a.IsValid() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() ||
		thisNetwork.Contains(a) || metadataAddrs[a]
}

// checkDialAddr refuses connections to blocked addresses.
func checkDialAddr(ap netip.AddrPort) error {
	if blockedAddr(ap.Addr()) {
		return fmt.Errorf("%w: %s", errBlockedAddress, ap.Addr())
	}
	return nil
}

// dialGuard checks the resolved address of every connection a source client
// opens (tests replace it to reach httptest servers on loopback).
var dialGuard = checkDialAddr

// newSourceClient returns the default HTTP client of the source plugins. The
// address check runs on the connected socket, so it also covers redirects
// and DNS answers that change between polls. Connections to an HTTP proxy
// from the environment are not checked; the proxy resolves the target.
func newSourceClient(timeout time.Duration) *http.Client {
	var proxies sync.Map // canonical proxy address -> true
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: %s", errBlockedAddress, address)
			}
			return dialGuard(ap)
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
