package source

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"sync/atomic"
	"testing"
)

// TestMain lets the default clients reach httptest servers on loopback;
// the tests below restore the production guard.
func TestMain(m *testing.M) {
	dialGuard = func(netip.AddrPort, bool) error { return nil }
	os.Exit(m.Run())
}

func TestBlockedAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1":              true,
		"::1":                    true,
		"169.254.169.254":        true,
		"::ffff:169.254.169.254": true,
		"64:ff9b::a9fe:a9fe":     true,
		"fe80::1":                true,
		"0.0.0.0":                true,
		"0.1.2.3":                true,
		"::":                     true,
		"224.0.0.1":              true,
		"100.100.100.200":        true,
		"fd00:ec2::254":          true,
		"10.0.0.5":               false, // intranet feeds stay possible
		"192.168.1.10":           false,
		"fd12::1":                false,
		"93.184.216.34":          false,
		"2606:2800:220:1::":      false,
	} {
		if got := blockedAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("blockedAddr(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestCheckDialAddrBlockPrivate(t *testing.T) {
	for addr, private := range map[string]bool{
		"10.0.0.5":          true,
		"172.16.3.4":        true,
		"192.168.1.10":      true,
		"100.64.0.1":        true,
		"fd12::1":           true,
		"::ffff:10.1.2.3":   true,
		"64:ff9b::c0a8:10a": true, // NAT64 of 192.168.1.10
		"93.184.216.34":     false,
		"172.32.0.1":        false,
		"2606:2800:220:1::": false,
		"100.128.0.1":       false,
	} {
		ap := netip.AddrPortFrom(netip.MustParseAddr(addr), 443)
		if err := checkDialAddr(ap, false); err != nil {
			t.Errorf("%s allowed by default: err = %v", addr, err)
		}
		err := checkDialAddr(ap, true)
		if got := errors.Is(err, errBlockedAddress); got != private {
			t.Errorf("%s with BlockPrivate: blocked = %v, want %v", addr, got, private)
		}
	}
	// Loopback and metadata stay blocked in both modes.
	for _, addr := range []string{"127.0.0.1", "169.254.169.254"} {
		for _, bp := range []bool{false, true} {
			if err := checkDialAddr(netip.AddrPortFrom(netip.MustParseAddr(addr), 80), bp); !errors.Is(err, errBlockedAddress) {
				t.Errorf("%s (blockPrivate=%v): err = %v", addr, bp, err)
			}
		}
	}
}

// NewClient passes BlockPrivate to the dial guard of every connection.
func TestNewClientBlockPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"incidents":[]}`))
	}))
	defer srv.Close()

	saved := dialGuard
	defer func() { dialGuard = saved }()
	var sawPrivate atomic.Int32
	// The loopback test server stands in for an intranet host.
	dialGuard = func(ap netip.AddrPort, blockPrivate bool) error {
		if blockPrivate {
			sawPrivate.Add(1)
			return checkDialAddr(netip.AddrPortFrom(netip.MustParseAddr("10.0.0.5"), ap.Port()), true)
		}
		return nil
	}

	for _, bp := range []bool{false, true} {
		s := NewStatus(HTTPOptions{HTTPClient: NewClient(ClientOptions{BlockPrivate: bp})})
		_, _, err := s.Fetch(context.Background(), json.RawMessage(`{"url":"`+srv.URL+`"}`), nil)
		if bp {
			if fe, ok := IsFetchError(err); !ok || !errors.Is(fe, errBlockedAddress) {
				t.Fatalf("BlockPrivate: err = %v", err)
			}
		} else if err != nil {
			t.Fatalf("default: err = %v", err)
		}
	}
	if sawPrivate.Load() == 0 {
		t.Fatal("dial guard never saw blockPrivate")
	}
}

// The default client refuses loopback and also a redirect to it.
func TestDefaultClientRefusesInternalAddresses(t *testing.T) {
	var hits atomic.Int32
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"incidents":[{"id":"x","name":"geheim","impact":"major","status":"investigating"}]}`))
	}))
	defer internal.Close()
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internal.URL+"/latest/meta-data/", http.StatusFound)
	}))
	defer public.Close()
	internalPort := netip.MustParseAddrPort(internal.Listener.Addr().String()).Port()

	saved := dialGuard
	defer func() { dialGuard = saved }()
	// The production check applies to the internal server; the other one
	// stands in for a feed host on the internet.
	dialGuard = func(ap netip.AddrPort, blockPrivate bool) error {
		if ap.Port() == internalPort {
			return checkDialAddr(ap, blockPrivate)
		}
		return nil
	}

	s := NewStatus(HTTPOptions{})
	for _, u := range []string{internal.URL, public.URL} {
		_, _, err := s.Fetch(context.Background(), json.RawMessage(`{"url":"`+u+`"}`), nil)
		if fe, ok := IsFetchError(err); !ok || !errors.Is(fe, errBlockedAddress) {
			t.Fatalf("%s: err = %v", u, err)
		}
	}
	if _, _, err := NewRSS(RSSOptions{}).Fetch(context.Background(), cfgJSON(public.URL, ""), nil); !errors.Is(err, errBlockedAddress) {
		t.Fatalf("rss redirect: err = %v", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("internal server got %d requests", n)
	}
}
