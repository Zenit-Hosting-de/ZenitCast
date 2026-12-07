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
	dialGuard = func(netip.AddrPort) error { return nil }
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
	dialGuard = func(ap netip.AddrPort) error {
		if ap.Port() == internalPort {
			return checkDialAddr(ap)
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
