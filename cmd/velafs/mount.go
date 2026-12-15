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
	"go.xchunk.org/velafs/internal/store/vela"
)

// userAgent identifies velafs to the Vela server.
const userAgent = "velafs/dev"

func newMountCmd() *cobra.Command {
	var (
		url   string
		debug bool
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
			return runMount(cmd.Context(), args[0], url, os.Getenv("VELA_KEY"), debug)
		},
	}
	cmd.Flags().StringVar(&url, "url", os.Getenv("VELA_URL"), "Vela server URL (env VELA_URL)")
	cmd.Flags().BoolVar(&debug, "debug", false, "log every FUSE request")
	return cmd
}

// runMount validates the configuration, checks the server, mounts it at dir
// and blocks until a signal arrives or the filesystem is unmounted
// externally.
func runMount(ctx context.Context, dir, url, key string, debug bool) error {
	if url == "" {
		return errors.New("--url or VELA_URL is required")
	}
	if key == "" {
		return errors.New("VELA_KEY is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c, err := client.New(url, key, client.WithUserAgent(userAgent))
	if err != nil {
		return err
	}
	// Fail before mounting: a mount whose every call returns EIO is harder
	// to diagnose than a clear startup error.
	if _, err := c.CheckServer(ctx); err != nil {
		return fmt.Errorf("check server %s: %w", url, err)
	}

	srv, err := fusefs.Mount(dir, vela.New(c, time.Now()), fusefs.Options{
		UID:   uint32(os.Getuid()),
		GID:   uint32(os.Getgid()),
		Debug: debug,
	})
	if err != nil {
		return fmt.Errorf("mount %s: %w", dir, err)
	}

	sig, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() {
		srv.Wait()
		close(done)
	}()

	select {
	case <-done:
		// Unmounted from outside, for example with fusermount3 -u.
		return nil
	case <-sig.Done():
	}
	if err := srv.Unmount(); err != nil {
		return fmt.Errorf("unmount %s: %w (if it is busy, close what uses it or run fusermount3 -u -z %s)", dir, err, dir)
	}
	<-done
	return nil
}
