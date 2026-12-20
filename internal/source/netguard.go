package source

import (
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/netguard"
)

// errBlockedAddress is returned when a source request would connect to an
// address that is never a legitimate feed host.
var errBlockedAddress = netguard.ErrBlocked

// blockedAddr reports whether a source request must not connect to a (see
// netguard.Blocked). Private ranges stay allowed for intranet feeds unless
// ClientOptions.BlockPrivate is set.
func blockedAddr(a netip.Addr) bool { return netguard.Blocked(a) }

// checkDialAddr refuses connections to blocked addresses and, with
// blockPrivate, to private ranges as well.
func checkDialAddr(ap netip.AddrPort, blockPrivate bool) error {
	return netguard.Check(ap, blockPrivate)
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
	tr := netguard.CloneTransport(http.DefaultTransport.(*http.Transport))
	netguard.Guard(tr, &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second},
		func(ap netip.AddrPort) error { return dialGuard(ap, blockPrivate) })
	return &http.Client{Timeout: timeout, Transport: tr}
}
