package netguard

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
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
		"64:ff9b:1::1":         true, // RFC 8215 local-use NAT64
		"240.0.0.1":            true, // RFC 1112 reserved
		"100::1":               true, // RFC 6666 discard-only
		"fec0::1":              true, // RFC 3879 deprecated site-local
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

func TestGuardProxyDoesNotBypassDirectRequest(t *testing.T) {
	var proxyHits, directHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "example.invalid" {
			proxyHits.Add(1)
			w.WriteHeader(http.StatusOK)
			return
		}
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	proxyURL, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	prevProxy := proxyFromEnv
	proxyFromEnv = func(req *http.Request) (*url.URL, error) {
		if req.URL.Host == "example.invalid" {
			return proxyURL, nil
		}
		return nil, nil
	}
	t.Cleanup(func() { proxyFromEnv = prevProxy })

	tr := &http.Transport{}
	Guard(tr, &net.Dialer{Timeout: 5 * time.Second}, func(ap netip.AddrPort) error { return Check(ap, false) })
	client := &http.Client{Transport: tr}

	// First request goes through the HTTP proxy on 127.0.0.1:<port>.
	resp, err := client.Get("http://example.invalid/via-proxy")
	if err != nil {
		t.Fatalf("proxied request failed: %v", err)
	}
	resp.Body.Close()
	if proxyHits.Load() != 1 {
		t.Fatalf("proxyHits = %d, want 1", proxyHits.Load())
	}

	// A subsequent direct request to the same host:port must still be blocked.
	_, err = client.Get(srv.URL + "/direct")
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("direct request to proxy host:port err = %v, want ErrBlocked", err)
	}
	if directHits.Load() != 0 {
		t.Fatalf("directHits = %d, want 0", directHits.Load())
	}

	// Direct DialContext to the proxy host:port must also be blocked.
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.DialContext(t.Context(), "tcp", ProxyAddr(u)); !errors.Is(err, ErrBlocked) {
		t.Fatalf("DialContext to proxy host:port err = %v, want ErrBlocked", err)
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

func TestGuardClearsDialTLSAndLegacyDialers(t *testing.T) {
	var bypassHits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		bypassHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	var dialTLSCalled atomic.Bool
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		//lint:ignore SA1019 test clearing legacy Dial
		Dial: func(network, addr string) (net.Conn, error) {
			dialTLSCalled.Store(true)
			return (&net.Dialer{}).Dial(network, addr)
		},
		//lint:ignore SA1019 test clearing legacy DialTLS
		DialTLS: func(network, addr string) (net.Conn, error) {
			dialTLSCalled.Store(true)
			return tls.Dial(network, addr, &tls.Config{InsecureSkipVerify: true})
		},
		DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialTLSCalled.Store(true)
			return (&tls.Dialer{Config: &tls.Config{InsecureSkipVerify: true}}).DialContext(ctx, network, addr)
		},
	}
	Guard(tr, &net.Dialer{Timeout: 5 * time.Second}, func(ap netip.AddrPort) error { return Check(ap, false) })

	//lint:ignore SA1019 verify Guard clears deprecated Dial and DialTLS fields
	if tr.Dial != nil || tr.DialTLS != nil || tr.DialTLSContext != nil {
		t.Fatal("expected Guard to clear Dial, DialTLS, and DialTLSContext on tr")
	}
	_, err := (&http.Client{Transport: tr}).Get(srv.URL)
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("TLS request err = %v, want ErrBlocked", err)
	}
	if dialTLSCalled.Load() {
		t.Fatal("caller-supplied Dial/DialTLS/DialTLSContext bypassed Guard")
	}
	if bypassHits.Load() != 0 {
		t.Fatalf("bypassHits = %d, want 0", bypassHits.Load())
	}
}

func TestGuardRedirectFromProxyToLoopbackBlocked(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/secret", http.StatusFound)
	}))
	defer proxy.Close()

	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	prevProxy := proxyFromEnv
	proxyFromEnv = func(req *http.Request) (*url.URL, error) {
		if req.URL.Host == "redirect.example.invalid" {
			return proxyURL, nil
		}
		return nil, nil
	}
	t.Cleanup(func() { proxyFromEnv = prevProxy })

	tr := &http.Transport{}
	Guard(tr, &net.Dialer{Timeout: 5 * time.Second}, func(ap netip.AddrPort) error { return Check(ap, false) })
	_, err = (&http.Client{Transport: tr}).Get("http://redirect.example.invalid/start")
	if !errors.Is(err, ErrBlocked) {
		t.Fatalf("redirect from proxy to loopback err = %v, want ErrBlocked", err)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("targetHits = %d, want 0", targetHits.Load())
	}
}

func TestGuardCloseIdleConnectionsAndCloneTLSNextProto(t *testing.T) {
	disabled := &http.Transport{
		TLSNextProto: make(map[string]func(string, *tls.Conn) http.RoundTripper),
	}
	clonedDisabled := cloneTransport(disabled)
	if clonedDisabled.TLSNextProto == nil || len(clonedDisabled.TLSNextProto) != 0 {
		t.Fatalf("expected empty non-nil TLSNextProto to stay empty non-nil, got %#v", clonedDisabled.TLSNextProto)
	}

	populated := &http.Transport{
		TLSNextProto: map[string]func(string, *tls.Conn) http.RoundTripper{
			"h2": func(string, *tls.Conn) http.RoundTripper { return nil },
		},
	}
	clonedPopulated := cloneTransport(populated)
	if clonedPopulated.TLSNextProto != nil {
		t.Fatalf("expected populated TLSNextProto to become nil in clone, got %#v", clonedPopulated.TLSNextProto)
	}

	tr := &http.Transport{}
	Guard(tr, &net.Dialer{Timeout: 5 * time.Second}, func(ap netip.AddrPort) error { return Check(ap, false) })
	tr.CloseIdleConnections()
}

func TestGuardNoHTTP2RegistrationLog(t *testing.T) {
	var buf bytes.Buffer
	prevWriter := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prevWriter) })

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	checkAllow := func(netip.AddrPort) error { return nil }

	for name, tr := range map[string]*http.Transport{
		"fresh ForceAttemptHTTP2": {
			ForceAttemptHTTP2: true,
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
		},
		"cloned DefaultTransport": func() *http.Transport {
			c := CloneTransport(http.DefaultTransport.(*http.Transport))
			c.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
			return c
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			buf.Reset()
			Guard(tr, &net.Dialer{Timeout: 5 * time.Second}, checkAllow)
			resp, err := (&http.Client{Transport: tr}).Get(srv.URL)
			if err != nil {
				t.Fatalf("GET failed: %v", err)
			}
			_ = resp.Body.Close()
			if strings.Contains(buf.String(), "Error enabling Transport HTTP/2 support") {
				t.Fatalf("unexpected HTTP/2 registration log: %s", buf.String())
			}
		})
	}
}
