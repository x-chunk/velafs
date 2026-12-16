package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"go.xchunk.org/vela/client"

	"go.xchunk.org/velafs/internal/fusefs"
	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/cache"
	"go.xchunk.org/velafs/internal/store/contentcache"
	"go.xchunk.org/velafs/internal/store/vela"
)

// userAgent identifies velafs to the Vela server.
const userAgent = "velafs/dev"

// defaultCacheTTL keeps directory views to one request per directory while
// letting server changes show up within a few seconds.
const defaultCacheTTL = 5 * time.Second

// cacheTTLs splits the --cache-ttl budget between the listing cache and
// the kernel caches. The two stack: an entry or a missing name read from a
// listing just before it expires is cached by the kernel for its own TTL.
// Splitting keeps the worst-case delay before a server change shows up at
// about ttl instead of twice that.
func cacheTTLs(ttl time.Duration) (listing, kernel time.Duration) {
	return ttl / 2, ttl / 2
}

// defaultContentCacheSize bounds the content cache on disk.
const defaultContentCacheSize = "1GiB"

// newStore builds the store chain for a mount: the Vela adapter, wrapped in
// the listing cache unless ttl is zero, wrapped in the content cache unless
// contentSize is zero. The content cache keeps small files in memory for
// ttl. The returned func stops the content cache's background downloads;
// call it after unmounting.
func newStore(cfg vela.Config, ttl time.Duration, contentSize int64, contentDir string) (store.Store, func()) {
	var s store.Store = vela.New(cfg)
	if ttl > 0 {
		s = cache.New(s, ttl)
	}
	if contentSize <= 0 {
		return s, func() {}
	}
	// New only fails softly: an unusable directory disables the disk tier.
	cc, _ := contentcache.New(s, contentcache.Config{Dir: contentDir, MaxDisk: contentSize, MemoryTTL: ttl})
	return cc, cc.Close
}

// parseSize parses a byte count: a non-negative integer, optionally followed
// by KiB, MiB or GiB.
func parseSize(v string) (int64, error) {
	num, mult := v, int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}} {
		if n, ok := strings.CutSuffix(v, u.suffix); ok {
			num, mult = n, u.mult
			break
		}
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n < 0 || n > math.MaxInt64/mult {
		return 0, fmt.Errorf("invalid size %q: want a byte count such as 512MiB or 1GiB", v)
	}
	return n * mult, nil
}

// mountOptions are the mount command's flags.
type mountOptions struct {
	url              string
	debug            bool
	cacheTTL         time.Duration
	contentCacheSize string
	contentCacheDir  string
}

// defaultContentCacheDir returns the user cache directory plus "velafs", or
// "" if the user has no cache directory.
func defaultContentCacheDir() string {
	d, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "velafs")
}

func newMountCmd() *cobra.Command {
	var o mountOptions
	cmd := &cobra.Command{
		Use:   "mount <mountpoint>",
		Short: "Mount a Vela server read-only and serve it until interrupted",
		Long: `Mount a Vela server read-only at <mountpoint> and serve it in the
foreground. Ctrl+C or SIGTERM unmounts it.

The API key is read from VELA_KEY. It is never taken as a flag, so it does not
show up in the process list or shell history.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMount(cmd.Context(), args[0], os.Getenv("VELA_KEY"), o)
		},
	}
	cmd.Flags().StringVar(&o.url, "url", os.Getenv("VELA_URL"), "Vela server URL (env VELA_URL)")
	cmd.Flags().BoolVar(&o.debug, "debug", false, "log every FUSE request")
	cmd.Flags().DurationVar(&o.cacheTTL, "cache-ttl", defaultCacheTTL,
		"how long listings, attributes and missing names are cached; 0 disables these caches")
	cmd.Flags().StringVar(&o.contentCacheSize, "content-cache-size", defaultContentCacheSize,
		"disk limit of the file content cache, e.g. 512MiB; 0 disables the content cache")
	cmd.Flags().StringVar(&o.contentCacheDir, "content-cache-dir", defaultContentCacheDir(),
		"directory of the file content cache")
	return cmd
}

// runMount validates the configuration, checks the server, mounts it at dir
// and serves it until it is unmounted; see serve.
func runMount(ctx context.Context, dir, key string, o mountOptions) error {
	url, cacheTTL := o.url, o.cacheTTL
	if url == "" {
		return errors.New("--url or VELA_URL is required")
	}
	if key == "" {
		return errors.New("VELA_KEY is required")
	}
	if cacheTTL < 0 {
		return errors.New("--cache-ttl must not be negative")
	}
	contentSize, err := parseSize(o.contentCacheSize)
	if err != nil {
		return fmt.Errorf("--content-cache-size: %w", err)
	}
	if contentSize > 0 && o.contentCacheDir == "" {
		return errors.New("--content-cache-dir is required: no user cache directory")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	hc := newHTTPClient()
	c, err := client.New(url, key, client.WithUserAgent(userAgent), client.WithHTTPClient(hc))
	if err != nil {
		return err
	}
	// Fail before mounting: a mount whose every call returns EIO is harder
	// to diagnose than a clear startup error.
	if _, err := c.CheckServer(ctx); err != nil {
		return fmt.Errorf("check server %s: %w", url, err)
	}

	// Catch signals before mounting, so an early Ctrl+C cannot kill the
	// process with the mount left behind.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sig)

	listingTTL, kernelTTL := cacheTTLs(cacheTTL)
	s, closeStore := newStore(vela.Config{
		Client: c, BaseURL: url, Key: key, UserAgent: userAgent, HTTP: hc, MountTime: time.Now(),
	}, listingTTL, contentSize, o.contentCacheDir)
	defer closeStore()
	srv, err := fusefs.Mount(dir, s, fusefs.Options{
		UID:      uint32(os.Getuid()),
		GID:      uint32(os.Getgid()),
		Debug:    o.debug,
		CacheTTL: kernelTTL,
	})
	if err != nil {
		return fmt.Errorf("mount %s: %w", dir, err)
	}
	return serve(sig, srv, dir, os.Stderr)
}
