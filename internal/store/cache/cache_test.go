package cache

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cachev2 "go.xchunk.org/cache/v2"

	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/storetest"
)

const ttl = 5 * time.Second

// fakeClock is a cachev2.Clock that moves only when told to.
type fakeClock struct{ n atomic.Int64 }

func (c *fakeClock) Nanotime() int64         { return c.n.Load() }
func (c *fakeClock) advance(d time.Duration) { c.n.Add(int64(d)) }

// countingStore counts backend calls and can fail or block List.
type countingStore struct {
	*storetest.Mem
	stats, lists atomic.Int32
	failList     atomic.Bool
	gate         chan struct{} // when non-nil, List waits for it to close
}

var errDown = errors.New("backend down")

func (c *countingStore) Stat(ctx context.Context, p string) (store.Entry, error) {
	c.stats.Add(1)
	return c.Mem.Stat(ctx, p)
}

func (c *countingStore) List(ctx context.Context, dir string) ([]store.Entry, error) {
	c.lists.Add(1)
	if c.gate != nil {
		<-c.gate
	}
	if c.failList.Load() {
		return nil, errDown
	}
	return c.Mem.List(ctx, dir)
}

func newTestCache(t *testing.T) (*Store, *countingStore, *fakeClock) {
	t.Helper()
	m := storetest.NewMem()
	m.File("docs/a.txt", "hi")
	m.File("docs/sub/b.txt", "b")
	cs := &countingStore{Mem: m}
	clk := &fakeClock{}
	return New(cs, ttl, cachev2.WithClock(clk)), cs, clk
}

var ctx = context.Background()

func TestStatFromCachedListing(t *testing.T) {
	c, cs, _ := newTestCache(t)
	if _, err := c.List(ctx, "docs"); err != nil {
		t.Fatal(err)
	}
	if e, err := c.Stat(ctx, "docs/a.txt"); err != nil || e.Kind != store.KindFile || e.Size != 2 {
		t.Errorf("Stat(docs/a.txt) = %+v, %v", e, err)
	}
	if e, err := c.Stat(ctx, "docs/sub"); err != nil || e.Kind != store.KindDir {
		t.Errorf("Stat(docs/sub) = %+v, %v", e, err)
	}
	if n := cs.stats.Load(); n != 0 {
		t.Errorf("backend Stat called %d times, want 0", n)
	}
}

func TestStatMissingFromCachedListing(t *testing.T) {
	c, cs, _ := newTestCache(t)
	if _, err := c.List(ctx, "docs"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Stat(ctx, "docs/nope"); !errors.Is(err, store.ErrNotExist) {
		t.Errorf("Stat(docs/nope) error = %v, want ErrNotExist", err)
	}
	if n := cs.stats.Load(); n != 0 {
		t.Errorf("backend Stat called %d times, want 0", n)
	}
}

func TestStatWithoutListingGoesToBackend(t *testing.T) {
	c, cs, _ := newTestCache(t)
	if _, err := c.Stat(ctx, "docs/a.txt"); err != nil {
		t.Fatal(err)
	}
	if s, l := cs.stats.Load(), cs.lists.Load(); s != 1 || l != 0 {
		t.Errorf("backend Stat %d, List %d; want 1, 0", s, l)
	}
}

func TestListExpires(t *testing.T) {
	c, cs, clk := newTestCache(t)
	c.List(ctx, "docs")
	cs.File("docs/new.txt", "n")
	if got, _ := c.List(ctx, "docs"); len(got) != 2 {
		t.Fatalf("List before expiry = %d entries, want the cached 2", len(got))
	}
	clk.advance(ttl + 10*time.Millisecond)
	if got, _ := c.List(ctx, "docs"); len(got) != 3 {
		t.Fatalf("List after expiry = %d entries, want 3", len(got))
	}
	if n := cs.lists.Load(); n != 2 {
		t.Errorf("backend List called %d times, want 2", n)
	}
}

func TestListErrorNotCached(t *testing.T) {
	c, cs, _ := newTestCache(t)
	cs.failList.Store(true)
	if _, err := c.List(ctx, "docs"); !errors.Is(err, errDown) {
		t.Fatalf("List error = %v, want errDown", err)
	}
	cs.failList.Store(false)
	if _, err := c.List(ctx, "docs"); err != nil {
		t.Fatalf("List after recovery: %v", err)
	}
	if n := cs.lists.Load(); n != 2 {
		t.Errorf("backend List called %d times, want 2", n)
	}
}

func TestListConcurrentSingleLoad(t *testing.T) {
	c, cs, _ := newTestCache(t)
	cs.gate = make(chan struct{})
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.List(ctx, "docs"); err != nil {
				t.Error(err)
			}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(cs.gate)
	wg.Wait()
	if n := cs.lists.Load(); n != 1 {
		t.Errorf("backend List called %d times, want 1", n)
	}
}

func TestListReturnsCopy(t *testing.T) {
	c, _, _ := newTestCache(t)
	got, _ := c.List(ctx, "docs")
	got[0].Name = "mutated"
	again, _ := c.List(ctx, "docs")
	if again[0].Name == "mutated" {
		t.Fatal("mutating a returned listing changed the cache")
	}
}

func TestNewPanicsOnNonPositiveTTL(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New with ttl 0 did not panic")
		}
	}()
	New(storetest.NewMem(), 0)
}

// expire moves the clock past the listing TTL.
func expire(clk *fakeClock) { clk.advance(ttl + 10*time.Millisecond) }

func wantCalls(t *testing.T, cs *countingStore, stats, lists int32) {
	t.Helper()
	if s, l := cs.stats.Load(), cs.lists.Load(); s != stats || l != lists {
		t.Fatalf("backend Stat %d, List %d; want %d, %d", s, l, stats, lists)
	}
}

// Opening docs/sub again after a pause looks up docs and docs/sub and then
// lists docs/sub. The listings answer the lookups.
func TestKnownDirsAreConfirmedByListing(t *testing.T) {
	c, cs, clk := newTestCache(t)
	c.List(ctx, "")
	c.List(ctx, "docs")
	expire(clk)
	cs.lists.Store(0)
	for _, p := range []string{"docs", "docs/sub"} {
		if e, err := c.Stat(ctx, p); err != nil || e.Kind != store.KindDir || e.Path != p {
			t.Fatalf("Stat(%s) = %+v, %v", p, e, err)
		}
	}
	if es, err := c.List(ctx, "docs/sub"); err != nil || len(es) != 1 {
		t.Fatalf("List(docs/sub) = %v, %v", es, err)
	}
	wantCalls(t, cs, 0, 2)
}

func TestDirLearnedFromStat(t *testing.T) {
	c, cs, _ := newTestCache(t)
	c.Stat(ctx, "docs")
	wantCalls(t, cs, 1, 0)
	if e, err := c.Stat(ctx, "docs"); err != nil || e.Kind != store.KindDir {
		t.Fatalf("Stat(docs) = %+v, %v", e, err)
	}
	wantCalls(t, cs, 1, 1)
}

func TestKnownDirReplacedOrRemoved(t *testing.T) {
	c, cs, clk := newTestCache(t)
	c.List(ctx, "")
	expire(clk)
	cs.Mem = storetest.NewMem()
	cs.File("docs", "now a file")
	if e, err := c.Stat(ctx, "docs"); err != nil || e.Kind != store.KindFile {
		t.Fatalf("Stat of a directory replaced by a file = %+v, %v", e, err)
	}
	cs.Mem = storetest.NewMem()
	expire(clk)
	if _, err := c.Stat(ctx, "docs"); !errors.Is(err, store.ErrNotExist) {
		t.Fatalf("Stat of a removed directory: %v, want ErrNotExist", err)
	}
}

// Listing a directory of several pages costs more than a backend Stat.
func TestLargeKnownDirIsNotListedByStat(t *testing.T) {
	c, cs, clk := newTestCache(t)
	for i := range maxConfirm + 1 {
		cs.File(fmt.Sprintf("big/%d", i), "x")
	}
	c.List(ctx, "")
	c.List(ctx, "big")
	expire(clk)
	wantCalls(t, cs, 0, 2)
	if e, err := c.Stat(ctx, "big"); err != nil || e.Kind != store.KindDir {
		t.Fatalf("Stat(big) = %+v, %v", e, err)
	}
	wantCalls(t, cs, 1, 2)
}

func TestKnownDirReportsBackendFailure(t *testing.T) {
	c, cs, clk := newTestCache(t)
	c.List(ctx, "")
	expire(clk)
	cs.failList.Store(true)
	if _, err := c.Stat(ctx, "docs"); !errors.Is(err, errDown) {
		t.Fatalf("Stat error = %v, want errDown", err)
	}
}
