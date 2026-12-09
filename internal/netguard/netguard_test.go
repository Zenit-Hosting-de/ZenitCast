package netguard

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"
	"time"
)

func TestBlocked(t *testing.T) {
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
		"10.0.0.5":               false,
		"192.168.1.10":           false,
		"fd12::1":                false,
		"93.184.216.34":          false,
		"2606:2800:220:1::":      false,
	} {
		if got := Blocked(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Blocked(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestCheckPrivate(t *testing.T) {
	for addr, private := range map[string]bool{
		"10.0.0.5":          true,
		"100.64.0.1":        true,
		"64:ff9b::c0a8:10a": true,
		"93.184.216.34":     false,
	} {
		ap := netip.AddrPortFrom(netip.MustParseAddr(addr), 443)
		if err := Check(ap, false); err != nil {
			t.Errorf("%s: %v", addr, err)
		}
		if got := errors.Is(Check(ap, true), ErrBlocked); got != private {
			t.Errorf("%s blockPrivate: blocked %v, want %v", addr, got, private)
		}
	}
}

func TestGuardRefusesLoopback(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer srv.Close()
	tr := &http.Transport{}
	Guard(tr, &net.Dialer{Timeout: 5 * time.Second}, func(ap netip.AddrPort) error { return Check(ap, false) })
	_, err := (&http.Client{Transport: tr}).Get(srv.URL)
	if !errors.Is(err, ErrBlocked) || hits != 0 {
		t.Fatalf("err %v hits %d", err, hits)
	}

	// A permissive check lets the same server through.
	tr2 := &http.Transport{}
	Guard(tr2, &net.Dialer{Timeout: 5 * time.Second}, func(netip.AddrPort) error { return nil })
	resp, err := (&http.Client{Transport: tr2}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if hits != 1 {
		t.Fatalf("hits %d", hits)
	}
}

func TestProxyAddr(t *testing.T) {
	for raw, want := range map[string]string{
		"http://proxy":         "proxy:80",
		"https://proxy":        "proxy:443",
		"socks5://proxy":       "proxy:1080",
		"http://proxy:3128":    "proxy:3128",
		"http://[2001:db8::1]": "[2001:db8::1]:80",
	} {
		u, _ := url.Parse(raw)
		if got := ProxyAddr(u); got != want {
			t.Errorf("ProxyAddr(%s) = %s, want %s", raw, got, want)
		}
	}
}
