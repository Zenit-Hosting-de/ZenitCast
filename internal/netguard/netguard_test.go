package netguard

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestBlocked(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1":                     true,
		"::ffff:127.0.0.1":              true,
		"::ffff:127.0.0.1%eth0":         true,
		"::1":                           true,
		"::1%lo0":                       true,
		"169.254.169.254":               true,
		"::ffff:169.254.169.254":        true,
		"::ffff:169.254.169.254%e0":     true,
		"64:ff9b::a9fe:a9fe":            true,
		"64:ff9b::127.0.0.1":            true,
		"64:ff9b::169.254.169.254":      true,
		"64:ff9b::169.254.169.254%eth0": true,
		"64:ff9b::100.100.100.200":      true,
		"::ffff:0:127.0.0.1":            true,
		"::ffff:0:169.254.169.254":      true,
		"::ffff:0:100.100.100.200":      true,
		"::127.0.0.1":                   true,
		"::169.254.169.254":             true,
		"::100.100.100.200":             true,
		"fe80::1":                       true,
		"fe80::1%eth0":                  true,
		"0.0.0.0":                       true,
		"::ffff:0.0.0.0":                true,
		"0.1.2.3":                       true,
		"::":                            true,
		"224.0.0.1":                     true,
		"::ffff:224.0.0.1":              true,
		"255.255.255.255":               true,
		"::ffff:255.255.255.255":        true,
		"100.100.100.200":               true,
		"::ffff:100.100.100.200":        true,
		"168.63.129.16":                 true,
		"::ffff:168.63.129.16":          true,
		"2002:7f00:1::":                 true,
		"2002:a9fe:a9fe::":              true,
		"2002:a9fe:a9fe::%eth0":         true,
		"2002:6464:64c8::":              true,
		"2002:a83f:8110::":              true,

		"2001:0000:4136:e378:8000:63bf:5601:5601":      true, // Teredo client 169.254.169.254
		"2001:0000:4136:e378:8000:63bf:5601:5601%eth0": true,
		"2001:0000:7f00:0001:8000:63bf:a247:27dd":      true, // Teredo server 127.0.0.1
		"fd00:ec2::254":        true,
		"fd00:ec2::254%eth0":   true,
		"10.0.0.5":             false,
		"192.168.1.10":         false,
		"fd12::1":              false,
		"93.184.216.34":        false,
		"::ffff:93.184.216.34": false,
		"2002:5db8:d822::":     false, // 6to4 93.184.216.34
		"2001:0000:4136:e378:8000:63bf:a247:27dd": false, // Teredo public server & client 93.184.216.34
		"2606:2800:220:1::":                       false,
	} {
		if got := Blocked(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Blocked(%s) = %v, want %v", addr, got, want)
		}
	}
	if !Blocked(netip.Addr{}) {
		t.Error("Blocked(zero Addr) = false, want true")
	}
}

func TestCanonicalPreservesSpecialIPv6(t *testing.T) {
	if got := Canonical(netip.MustParseAddr("::")); got != netip.IPv6Unspecified() {
		t.Errorf("Canonical(::) = %s, want ::", got)
	}
	if got := Canonical(netip.MustParseAddr("::1")); got != netip.MustParseAddr("::1") {
		t.Errorf("Canonical(::1) = %s, want ::1", got)
	}
	if got := Canonical(netip.MustParseAddr("::ffff:127.0.0.1%eth0")); got != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("Canonical(::ffff:127.0.0.1%%eth0) = %s, want 127.0.0.1", got)
	}
	if got := Canonical(netip.MustParseAddr("::ffff:0:169.254.169.254")); got != netip.MustParseAddr("169.254.169.254") {
		t.Errorf("Canonical(::ffff:0:169.254.169.254) = %s, want 169.254.169.254", got)
	}
	if got := Canonical(netip.MustParseAddr("::169.254.169.254")); got != netip.MustParseAddr("169.254.169.254") {
		t.Errorf("Canonical(::169.254.169.254) = %s, want 169.254.169.254", got)
	}
	if got := Canonical(netip.MustParseAddr("2002:a9fe:a9fe::%eth0")); got != netip.MustParseAddr("169.254.169.254") {
		t.Errorf("Canonical(2002:a9fe:a9fe::%%eth0) = %s, want 169.254.169.254", got)
	}
}

func TestCheckPrivate(t *testing.T) {
	for addr, private := range map[string]bool{
		"10.0.0.5":               true,
		"::ffff:10.0.0.5":        true,
		"::ffff:0:10.0.0.5":      true,
		"::10.0.0.5":             true,
		"100.64.0.1":             true,
		"::ffff:100.64.0.1":      true,
		"64:ff9b::c0a8:10a":      true,
		"64:ff9b::10.0.0.1%eth0": true,
		"64:ff9b:1::1":           true, // RFC 8215 local-use NAT64
		"2002:0a00:1::":          true, // 6to4 10.0.0.1
		"2001:0000:4136:e378:8000:63bf:f5ff:fffe": true, // Teredo client 10.0.0.1
		"2001:0000:4136:e378:8000:63bf:a247:27dd": false,
		"fd12::1%eth0":         true,
		"93.184.216.34":        false,
		"::ffff:93.184.216.34": false,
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
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	tr := &http.Transport{}
	Guard(tr, &net.Dialer{Timeout: 5 * time.Second}, func(ap netip.AddrPort) error { return Check(ap, false) })
	_, err := (&http.Client{Transport: tr}).Get(srv.URL)
	if !errors.Is(err, ErrBlocked) || hits.Load() != 0 {
		t.Fatalf("err %v hits %d", err, hits.Load())
	}

	// A permissive check lets the same server through.
	tr2 := &http.Transport{}
	Guard(tr2, &net.Dialer{Timeout: 5 * time.Second}, func(netip.AddrPort) error { return nil })
	resp, err := (&http.Client{Transport: tr2}).Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if hits.Load() != 1 {
		t.Fatalf("hits %d", hits.Load())
	}

	// Guard must refuse IPv4-mapped loopback directly via DialContext.
	_, err = tr.DialContext(t.Context(), "tcp", "[::ffff:127.0.0.1]:80")
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("IPv4-mapped loopback dial err = %v, want ErrBlocked", err)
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
