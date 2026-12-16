package fusefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/storetest"
)

// statCounter counts Stat calls per path of the wrapped store.
type statCounter struct {
	store.Store
	mu sync.Mutex
	n  map[string]int
}

func (c *statCounter) Stat(ctx context.Context, p string) (store.Entry, error) {
	c.mu.Lock()
	c.n[p]++
	c.mu.Unlock()
	return c.Store.Stat(ctx, p)
}

func (c *statCounter) count(p string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n[p]
}

func TestNegativeLookupCached(t *testing.T) {
	// Shells and file managers probe names that do not exist (.hidden,
	// .git); the kernel should remember the answer for the cache TTL.
	m := storetest.NewMem()
	m.File("a.txt", "a")
	sc := &statCounter{Store: m, n: map[string]int{}}
	mnt := mountMemWith(t, sc, Options{CacheTTL: 5 * time.Second})

	for range 2 {
		if _, err := os.Stat(filepath.Join(mnt, "nope")); !errors.Is(err, syscall.ENOENT) {
			t.Fatalf("Stat(nope) error = %v, want ENOENT", err)
		}
	}
	if n := sc.count("nope"); n != 1 {
		t.Fatalf("backend Stat(nope) called %d times, want 1", n)
	}
}
