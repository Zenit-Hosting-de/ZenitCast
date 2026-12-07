// Package jobstest provides test helpers for the job queue, the router and
// the worker: a Redis client with a unique key prefix per test and the
// fakecli test binary.
package jobstest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// EnvRedisURL names the environment variable with the test Redis URL.
const EnvRedisURL = "ZENITCAST_TEST_REDIS_URL"

// Redis returns a client for the test Redis and a unique key prefix. The
// test is skipped when EnvRedisURL is unset. All keys below the prefix are
// deleted and the client is closed on cleanup.
func Redis(t testing.TB) (redis.UniversalClient, string) {
	t.Helper()
	u := os.Getenv(EnvRedisURL)
	if u == "" {
		t.Skip(EnvRedisURL + " not set; skipping Redis integration test")
	}
	opt, err := redis.ParseURL(u)
	if err != nil {
		t.Fatalf("parse %s: %v", EnvRedisURL, err)
	}
	rdb := redis.NewClient(opt)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Fatalf("redis ping: %v", err)
	}
	prefix := "zctest:" + strings.ReplaceAll(uuid.NewString()[:13], "-", "") + ":"
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		iter := rdb.Scan(ctx, 0, prefix+"*", 500).Iterator()
		var keys []string
		for iter.Next(ctx) {
			keys = append(keys, iter.Val())
		}
		if len(keys) > 0 {
			rdb.Del(ctx, keys...)
		}
		rdb.Close()
	})
	return rdb, prefix
}

var (
	fakeOnce sync.Once
	fakePath string
	fakeErr  error
)

// FakeCLI builds tools/fakecli once per test binary and returns its path.
func FakeCLI(t testing.TB) string {
	t.Helper()
	fakeOnce.Do(func() {
		dir, err := os.MkdirTemp("", "zc-fakecli-")
		if err != nil {
			fakeErr = err
			return
		}
		fakePath = filepath.Join(dir, "fakecli")
		cmd := exec.Command("go", "build", "-o", fakePath, "github.com/Zenit-Hosting-de/ZenitCast/tools/fakecli")
		if out, err := cmd.CombinedOutput(); err != nil {
			fakeErr = fmt.Errorf("build fakecli: %v: %s", err, out)
		}
	})
	if fakeErr != nil {
		t.Fatal(fakeErr)
	}
	return fakePath
}

// InstallFakeCLI links fakecli as <dataDir>/tools/bin/<name> so the CLI
// adapter finds it on its PATH.
func InstallFakeCLI(t testing.TB, dataDir, name string) {
	t.Helper()
	bin := filepath.Join(dataDir, "tools", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(FakeCLI(t), filepath.Join(bin, name)); err != nil {
		t.Fatal(err)
	}
}
