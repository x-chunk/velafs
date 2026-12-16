// Package cache wraps a store.Store with a short-lived cache of directory
// listings. A directory view (ls -l, a file manager window) looks up every
// entry it lists; answering those lookups from the listing just fetched
// turns one backend request per entry into one per directory.
package cache

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	cachev2 "go.xchunk.org/cache/v2"

	"go.xchunk.org/velafs/internal/store"
)

// maxDirs bounds how many directory listings are kept. A listing of a large
// directory is big, so the bound is on directories, not entries.
const maxDirs = 1024

// Store is a store.Store that caches List results per directory for a fixed
// ttl and answers Stat from a fresh listing of the parent directory. It is
// safe for concurrent use. Changes on the backend become visible once the
// cached listing expires.
type Store struct {
	s     store.Store
	lists *cachev2.Cache[string, []store.Entry]
}

var _ store.Store = (*Store)(nil)

// New returns a caching wrapper around s whose listings live for ttl. opts
// are passed to cachev2.New; tests use cachev2.WithClock.
//
// It panics if ttl is not positive: cachev2 treats that as "never expires",
// so a caller that wants no caching must use s directly instead.
func New(s store.Store, ttl time.Duration, opts ...cachev2.Option) *Store {
	if ttl <= 0 {
		panic(fmt.Sprintf("cache.New: ttl must be positive, got %v", ttl))
	}
	opts = append([]cachev2.Option{cachev2.WithMaxEntries(maxDirs)}, opts...)
	return &Store{s: s, lists: cachev2.New[string, []store.Entry](ttl, opts...)}
}

// List implements store.Store. Concurrent calls for the same directory share
// one backend request. Errors are not cached. The returned slice is a copy,
// so callers cannot change the cached listing.
func (c *Store) List(ctx context.Context, dir string) ([]store.Entry, error) {
	es, err := c.lists.GetOrSetContext(ctx, dir, func(ctx context.Context) ([]store.Entry, error) {
		return c.s.List(ctx, dir)
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(es), nil
}

// Stat implements store.Store. With a fresh listing of the parent, the
// answer comes from it, including ErrNotExist for a name it lacks. Without
// one, Stat asks the backend and does not fetch a listing: a path walk such
// as cat a/b/c should not list every directory on the way.
func (c *Store) Stat(ctx context.Context, p string) (store.Entry, error) {
	if p == "" {
		return c.s.Stat(ctx, p)
	}
	parent, name := "", p
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		parent, name = p[:i], p[i+1:]
	}
	if es, ok := c.lists.Get(parent); ok {
		for _, e := range es {
			if e.Name == name {
				return e, nil
			}
		}
		return store.Entry{}, fmt.Errorf("%w: %s", store.ErrNotExist, p)
	}
	return c.s.Stat(ctx, p)
}

// OpenAt implements store.Store. Content is never cached.
func (c *Store) OpenAt(ctx context.Context, p string, off int64) (store.Content, error) {
	return c.s.OpenAt(ctx, p, off)
}
