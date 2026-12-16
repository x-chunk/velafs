package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"go.xchunk.org/vela/client"

	"go.xchunk.org/velafs/internal/store/cache"
	"go.xchunk.org/velafs/internal/store/contentcache"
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
	s, closeStore := newStore(cfg, 0, 0, "")
	defer closeStore()
	if _, ok := s.(*vela.Store); !ok {
		t.Error("newStore with ttl 0 and no content cache is not the bare Vela store")
	}
	s, closeStore = newStore(cfg, 5*time.Second, 0, "")
	defer closeStore()
	if _, ok := s.(*cache.Store); !ok {
		t.Error("newStore with ttl 5s and no content cache is not the listing cache")
	}
	s, closeStore = newStore(cfg, 5*time.Second, 1<<20, t.TempDir())
	defer closeStore()
	if _, ok := s.(*contentcache.Store); !ok {
		t.Error("newStore with a content cache size is not the content cache")
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"1GiB": 1 << 30, "512MiB": 512 << 20, "64KiB": 64 << 10, "0": 0, "10": 10} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"1GB", "-1", "", "GiB", "1.5GiB", "99999999999GiB"} {
		if _, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) succeeded", in)
		}
	}
}

func TestContentCacheFlags(t *testing.T) {
	f := newMountCmd().Flags()
	if size, _ := f.GetString("content-cache-size"); size != "1GiB" {
		t.Errorf("default --content-cache-size = %q, want 1GiB", size)
	}
	if dir, _ := f.GetString("content-cache-dir"); !strings.HasSuffix(dir, "velafs") {
		t.Errorf("default --content-cache-dir = %q, want the user cache dir + velafs", dir)
	}
	t.Setenv("VELA_URL", "http://127.0.0.1:1")
	t.Setenv("VELA_KEY", "k")
	err := execMount(t, "--content-cache-size", "1GB", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "--content-cache-size") {
		t.Fatalf("error = %v, want an invalid --content-cache-size rejected", err)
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
