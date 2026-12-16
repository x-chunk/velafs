package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"go.xchunk.org/vela/client"

	"go.xchunk.org/velafs/internal/fusefs"
	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/cache"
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

// newStore builds the store chain for a mount: the Vela adapter, wrapped in
// the listing cache unless ttl is zero.
func newStore(cfg vela.Config, ttl time.Duration) store.Store {
	var s store.Store = vela.New(cfg)
	if ttl > 0 {
		s = cache.New(s, ttl)
	}
	return s
}

func newMountCmd() *cobra.Command {
	var (
		url      string
		debug    bool
		cacheTTL time.Duration
	)
	cmd := &cobra.Command{
		Use:   "mount <mountpoint>",
		Short: "Mount a Vela server read-only and serve it until interrupted",
		Long: `Mount a Vela server read-only at <mountpoint> and serve it in the
foreground. Ctrl+C or SIGTERM unmounts it.

The API key is read from VELA_KEY. It is never taken as a flag, so it does not
show up in the process list or shell history.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMount(cmd.Context(), args[0], url, os.Getenv("VELA_KEY"), debug, cacheTTL)
		},
	}
	cmd.Flags().StringVar(&url, "url", os.Getenv("VELA_URL"), "Vela server URL (env VELA_URL)")
	cmd.Flags().BoolVar(&debug, "debug", false, "log every FUSE request")
	cmd.Flags().DurationVar(&cacheTTL, "cache-ttl", defaultCacheTTL,
		"how long listings, attributes and missing names are cached; 0 disables caching")
	return cmd
}

// runMount validates the configuration, checks the server, mounts it at dir
// and serves it until it is unmounted; see serve.
func runMount(ctx context.Context, dir, url, key string, debug bool, cacheTTL time.Duration) error {
	if url == "" {
		return errors.New("--url or VELA_URL is required")
	}
	if key == "" {
		return errors.New("VELA_KEY is required")
	}
	if cacheTTL < 0 {
		return errors.New("--cache-ttl must not be negative")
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
	srv, err := fusefs.Mount(dir, newStore(vela.Config{
		Client: c, BaseURL: url, Key: key, UserAgent: userAgent, HTTP: hc, MountTime: time.Now(),
	}, listingTTL), fusefs.Options{
		UID:      uint32(os.Getuid()),
		GID:      uint32(os.Getgid()),
		Debug:    debug,
		CacheTTL: kernelTTL,
	})
	if err != nil {
		return fmt.Errorf("mount %s: %w", dir, err)
	}
	return serve(sig, srv, dir, os.Stderr)
}
