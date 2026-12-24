// Package cache wraps a store.Store with a short-lived cache of directory
// listings. A directory view (ls -l, a file manager window) looks up every
// entry it lists; answering those lookups from the listing just fetched
// turns one backend request per entry into one per directory.
package cache

import (
	"context"
	"errors"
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

// maxKnown bounds the number of paths remembered as directories.
const maxKnown = 1 << 14

// knownTTL is how long a path is remembered as a directory. It may be long:
// a remembered path is a hint that is confirmed on every use.
const knownTTL = 24 * time.Hour

// maxConfirm is the largest directory, in entries, that Stat lists to confirm
// that it still exists: one page of a Vela listing. More pages would cost
// more requests than asking the backend.
const maxConfirm = 200

// Store is a store.Store that caches List results per directory for a fixed
// ttl and answers Stat from a fresh listing of the parent directory. It is
// safe for concurrent use. Changes on the backend become visible once the
// cached listing expires.
type Store struct {
	s     store.Store
	lists *cachev2.Cache[string, []store.Entry]
	// known holds paths seen as directories, which outlive their listings.
	known *cachev2.Cache[string, knownDir]
}

// knownDir is what is remembered of a directory.
type knownDir struct {
	e     store.Entry
	large bool // had more than maxConfirm entries when last listed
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
	return &Store{
		s:     s,
		lists: cachev2.New[string, []store.Entry](ttl, append([]cachev2.Option{cachev2.WithMaxEntries(maxDirs)}, opts...)...),
		known: cachev2.New[string, knownDir](knownTTL, append([]cachev2.Option{cachev2.WithMaxEntries(maxKnown)}, opts...)...),
	}
}

// List implements store.Store. Concurrent calls for the same directory share
// one backend request. Errors are not cached. The returned slice is a copy,
// so callers cannot change the cached listing.
func (c *Store) List(ctx context.Context, dir string) ([]store.Entry, error) {
	es, err := c.lists.GetOrSetContext(ctx, dir, func(ctx context.Context) ([]store.Entry, error) {
		es, err := c.s.List(ctx, dir)
		if err == nil {
			c.learn(dir, es)
		}
		return es, err
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(es), nil
}

// learn remembers the subdirectories in es, the listing of dir, and whether
// dir itself is large.
func (c *Store) learn(dir string, es []store.Entry) {
	if k, ok := c.known.Get(dir); ok && k.large != (len(es) > maxConfirm) {
		k.large = !k.large
		c.known.Set(dir, k)
	}
	for _, e := range es {
		if e.Kind != store.KindDir {
			continue
		}
		if _, ok := c.known.Get(e.Path); !ok {
			c.known.Set(e.Path, knownDir{e: e})
		}
	}
}

// Stat implements store.Store. With a fresh listing of the parent, the
// answer comes from it, including ErrNotExist for a name it lacks. Without
// one, a path seen as a directory before is confirmed by listing it: that
// is one request instead of the backend's two, and it answers what usually
// follows, the lookups inside the directory and its listing. Any other path
// goes to the backend, without listing its parent.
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
	if k, ok := c.known.Get(p); ok && !k.large {
		es, err := c.List(ctx, p)
		if err == nil && len(es) > 0 {
			return k.e, nil
		}
		if err != nil && !errors.Is(err, store.ErrNotExist) {
			return store.Entry{}, err
		}
		// Empty: the directory is gone, or a file took its place.
		c.known.Invalidate(p)
	}
	e, err := c.s.Stat(ctx, p)
	if err == nil && e.Kind == store.KindDir {
		if _, ok := c.known.Get(p); !ok {
			c.known.Set(p, knownDir{e: e})
		}
	}
	return e, err
}

// OpenAt implements store.Store. Content is never cached.
func (c *Store) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	return c.s.OpenAt(ctx, p, off, n)
}
