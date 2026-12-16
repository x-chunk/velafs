package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.xchunk.org/vela/client"

	"go.xchunk.org/velafs/internal/store/cache"
	"go.xchunk.org/velafs/internal/store/vela"
)

// execMount executes "velafs mount" with args and returns its error.
func execMount(t *testing.T, args ...string) error {
	t.Helper()
	cmd := newRootCmd()
	cmd.SetArgs(append([]string{"mount"}, args...))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return cmd.Execute()
}

func TestMountRequiresURL(t *testing.T) {
	t.Setenv("VELA_URL", "")
	t.Setenv("VELA_KEY", "k")
	err := execMount(t, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "--url or VELA_URL is required") {
		t.Fatalf("error = %v, want missing URL", err)
	}
}

func TestMountRequiresKey(t *testing.T) {
	t.Setenv("VELA_URL", "http://127.0.0.1:1")
	t.Setenv("VELA_KEY", "")
	err := execMount(t, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "VELA_KEY is required") {
		t.Fatalf("error = %v, want missing key", err)
	}
}

func TestMountRequiresMountpoint(t *testing.T) {
	if err := execMount(t); err == nil {
		t.Fatal("mount without a mountpoint succeeded")
	}
}

func TestCacheTTLFlag(t *testing.T) {
	ttl, err := newMountCmd().Flags().GetDuration("cache-ttl")
	if err != nil || ttl != 5*time.Second {
		t.Fatalf("default --cache-ttl = %v, %v; want 5s", ttl, err)
	}

	t.Setenv("VELA_URL", "http://127.0.0.1:1")
	t.Setenv("VELA_KEY", "k")
	err = execMount(t, "--cache-ttl", "-1s", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "--cache-ttl must not be negative") {
		t.Fatalf("error = %v, want negative --cache-ttl rejected", err)
	}
}

func TestNewStoreBypassesCacheAtZero(t *testing.T) {
	c, err := client.New("http://127.0.0.1:1", "k")
	if err != nil {
		t.Fatal(err)
	}
	cfg := vela.Config{Client: c, BaseURL: "http://127.0.0.1:1", Key: "k", HTTP: &http.Client{}, MountTime: time.Now()}
	if _, ok := newStore(cfg, 0).(*vela.Store); !ok {
		t.Error("newStore with ttl 0 is not the bare Vela store")
	}
	if _, ok := newStore(cfg, 5*time.Second).(*cache.Store); !ok {
		t.Error("newStore with ttl 5s is not the cache")
	}
}

func TestCacheTTLBudget(t *testing.T) {
	// The listing cache and the kernel caches stack: an answer read from a
	// listing near its expiry is cached by the kernel again. Their TTLs must
	// add up to at most --cache-ttl, or changes take up to twice as long.
	for _, ttl := range []time.Duration{0, time.Nanosecond, time.Second, 5 * time.Second} {
		listing, kernel := cacheTTLs(ttl)
		if listing+kernel > ttl || listing < 0 || kernel < 0 {
			t.Errorf("cacheTTLs(%v) = %v, %v; want non-negative, sum at most %v", ttl, listing, kernel, ttl)
		}
		if ttl >= time.Second && (listing == 0 || kernel == 0) {
			t.Errorf("cacheTTLs(%v) = %v, %v; want both layers enabled", ttl, listing, kernel)
		}
	}
}
