package main

import (
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/env"
)

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestMetricsListener(t *testing.T) {
	mln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	metricsReady := make(chan string, 1)
	in := startInstanceWith(t, func(cfg *env.Config, o *Options) {
		cfg.MetricsAddr = mln.Addr().String()
		o.MetricsListener = mln
		o.MetricsReady = func(addr string) { metricsReady <- addr }
	})
	select {
	case <-metricsReady:
	case <-time.After(10 * time.Second):
		t.Fatal("metrics listener not ready")
	}
	if code, body := get(t, in.base+"/metrics"); code != 404 || strings.Contains(body, "go_goroutines") {
		t.Fatalf("/metrics on the main listener: %d", code)
	}
	if code, _ := get(t, in.base+"/healthz"); code != 200 {
		t.Fatalf("healthz: %d", code)
	}
	code, body := get(t, "http://"+mln.Addr().String()+"/metrics")
	if code != 200 || !strings.Contains(body, "zenitcast_http_requests_total") || !strings.Contains(body, "go_goroutines") {
		t.Fatalf("metrics listener: %d %.200s", code, body)
	}
}
