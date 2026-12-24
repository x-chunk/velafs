package contentcache

import (
	"bytes"
	"context"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/storetest"
)

// backend counts OpenAt calls and can hold every stream's reads until gate
// is closed, so a fill stays in flight while the test opens more streams.
type backend struct {
	store.Store
	opens      atomic.Int64
	limit      atomic.Int64  // n of the last OpenAt
	gate       chan struct{} // nil: reads never block
	hideDigest bool
	version    string // if set, replaces every stream's version, as R2 redirect does
}

func (b *backend) Stat(ctx context.Context, p string) (store.Entry, error) {
	e, err := b.Store.Stat(ctx, p)
	if b.hideDigest {
		e.Digest = ""
	}
	return e, err
}

func (b *backend) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	b.opens.Add(1)
	b.limit.Store(n)
	c, err := b.Store.OpenAt(ctx, p, off, n)
	if err == nil && b.version != "" {
		c.Version = b.version
	}
	if err != nil || b.gate == nil {
		return c, err
	}
	c.ReadCloser = &gatedReader{ReadCloser: c.ReadCloser, gate: b.gate, ctx: ctx}
	return c, nil
}

type gatedReader struct {
	io.ReadCloser
	gate chan struct{}
	ctx  context.Context
}

func (g *gatedReader) Read(p []byte) (int, error) {
	select {
	case <-g.gate:
	case <-g.ctx.Done():
		return 0, g.ctx.Err()
	}
	return g.ReadCloser.Read(p)
}

func newTestCache(t *testing.T, files map[string]string) (*Store, *backend) {
	t.Helper()
	m := storetest.NewMem()
	for p, c := range files {
		m.File(p, c)
	}
	b := &backend{Store: m}
	c := New(b, Config{Dir: t.TempDir(), MaxDisk: 1 << 30, MemoryTTL: time.Minute})
	t.Cleanup(c.Close)
	return c, b
}

// read opens p at off through c and returns its content and version.
func read(t *testing.T, c *Store, p string, off int64) (string, string) {
	t.Helper()
	ct, err := c.OpenAt(context.Background(), p, off, 0)
	if err != nil {
		t.Fatalf("OpenAt(%q, %d): %v", p, off, err)
	}
	defer ct.Close()
	b, err := io.ReadAll(ct)
	if err != nil {
		t.Fatalf("read %q: %v", p, err)
	}
	return string(b), ct.Version
}

func digestFor(t *testing.T, c *Store, p string) string {
	t.Helper()
	e, err := c.Stat(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return e.Digest
}

func TestSecondOpenServedFromCache(t *testing.T) {
	c, b := newTestCache(t, map[string]string{"a": "hello"})
	read(t, c, "a", 0)
	c.waitFills()
	got, v := read(t, c, "a", 1)
	if got != "ello" || v != digestFor(t, c, "a") {
		t.Fatalf("cached read = %q, version %q", got, v)
	}
	if n := b.opens.Load(); n != 1 {
		t.Fatalf("backend opens = %d, want 1", n)
	}
}

func TestConcurrentMissesFillOnce(t *testing.T) {
	c, b := newTestCache(t, map[string]string{"a": "hello"})
	b.gate = make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ct, err := c.OpenAt(context.Background(), "a", 0, 0)
			if err != nil {
				t.Error(err)
				return
			}
			ct.Close()
		}()
	}
	wg.Wait()
	close(b.gate)
	c.waitFills()
	if n := b.opens.Load(); n != 9 {
		t.Fatalf("backend opens = %d, want 9 (8 misses + 1 fill)", n)
	}
	if got, _ := read(t, c, "a", 0); got != "hello" || b.opens.Load() != 9 {
		t.Fatalf("read after fill = %q with %d opens", got, b.opens.Load())
	}
}

func TestLargeFileNotPrefetched(t *testing.T) {
	c, b := newTestCache(t, map[string]string{"big": strings.Repeat("x", 11)})
	c.prefetchMax = 10
	read(t, c, "big", 0)
	c.waitFills()
	read(t, c, "big", 0)
	if n := b.opens.Load(); n != 2 {
		t.Fatalf("backend opens = %d, want 2 (no fill, two misses)", n)
	}
}

func TestSmallFileServedFromMemory(t *testing.T) {
	big := strings.Repeat("y", memoryMax+1)
	c, b := newTestCache(t, map[string]string{"small": "hi", "big": big})
	for _, p := range []string{"small", "big"} {
		read(t, c, p, 0)
	}
	c.waitFills()
	for _, p := range []string{"small", "big"} {
		os.Remove(c.disk.blobPath(digestFor(t, c, p)))
	}
	before := b.opens.Load()
	if got, _ := read(t, c, "small", 0); got != "hi" || b.opens.Load() != before {
		t.Fatalf("small read = %q, opens %d -> %d; want memory hit", got, before, b.opens.Load())
	}
	if got, _ := read(t, c, "big", 0); got != big || b.opens.Load() == before {
		t.Fatal("big file after blob removal did not go to the backend")
	}
}

func TestNoDigestPassesThrough(t *testing.T) {
	c, b := newTestCache(t, map[string]string{"a": "hello"})
	b.hideDigest = true
	read(t, c, "a", 0)
	c.waitFills()
	read(t, c, "a", 0)
	if n := b.opens.Load(); n != 2 {
		t.Fatalf("backend opens = %d, want 2", n)
	}
	if ents, _ := os.ReadDir(filepath.Join(c.disk.dir, "blobs")); len(ents) != 0 {
		t.Fatal("a file without a digest was cached")
	}
}

func TestReopenAcrossFillKeepsVersion(t *testing.T) {
	c, _ := newTestCache(t, map[string]string{"a": "0123456789"})
	_, v1 := read(t, c, "a", 0) // backend
	c.waitFills()
	got, v2 := read(t, c, "a", 2) // cache
	if got != "23456789" || v1 != v2 || v1 == "" {
		t.Fatalf("versions %q vs %q, read %q", v1, v2, got)
	}
}

func TestEvictedBlobFallsBack(t *testing.T) {
	big := strings.Repeat("z", memoryMax+1)
	c, b := newTestCache(t, map[string]string{"a": big})
	read(t, c, "a", 0)
	c.waitFills()
	blob := c.disk.blobPath(digestFor(t, c, "a"))
	os.Remove(blob)
	if got, _ := read(t, c, "a", 0); got != big {
		t.Fatal("read after eviction is wrong")
	}
	c.waitFills()
	if _, err := os.Stat(blob); err != nil {
		t.Fatalf("blob not refilled: %v (opens %d)", err, b.opens.Load())
	}
}

func TestUnwritableDirFallsBack(t *testing.T) {
	f := filepath.Join(t.TempDir(), "file")
	os.WriteFile(f, nil, 0o600)
	m := storetest.NewMem()
	m.File("a", strings.Repeat("w", memoryMax+1))
	c := New(m, Config{Dir: f, MaxDisk: 1 << 20, MemoryTTL: time.Minute})
	defer c.Close()
	if got, _ := read(t, c, "a", 3); len(got) != memoryMax+1-3 {
		t.Fatalf("read %d bytes", len(got))
	}
	c.waitFills()
}

func TestCloseCancelsFills(t *testing.T) {
	c, b := newTestCache(t, map[string]string{"a": "hello"})
	b.gate = make(chan struct{}) // never closed: the fill blocks until canceled
	ct, err := c.OpenAt(context.Background(), "a", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	ct.Close()
	done := make(chan struct{})
	go func() { c.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return while a fill was blocked")
	}
}

// On deployments where the backend's version is not the digest (R2
// redirect, nginx accel), a hit must report the version the backend gave
// for the same bytes, or a handle reopening across a fill fails with EIO.
func TestHitKeepsBackendVersion(t *testing.T) {
	big := strings.Repeat("v", memoryMax+1)
	for name, content := range map[string]string{"memory": "0123456789", "disk": big} {
		t.Run(name, func(t *testing.T) {
			c, b := newTestCache(t, map[string]string{"a": content})
			b.version = `"r2-etag"`
			_, v1 := read(t, c, "a", 0) // backend
			c.waitFills()
			before := b.opens.Load()
			_, v2 := read(t, c, "a", 2)
			if b.opens.Load() != before {
				t.Fatal("second open was not a cache hit")
			}
			if v1 != v2 {
				t.Fatalf("hit version %q, backend version %q", v2, v1)
			}
		})
	}
}

// Fills are capped so that opening many files does not start as many full
// downloads at once.
func TestFillsAreBounded(t *testing.T) {
	files := map[string]string{}
	for i := range 3 * maxFills {
		files[string(rune('a'+i))] = strings.Repeat(string(rune('a'+i)), 10)
	}
	c, b := newTestCache(t, files)
	b.gate = make(chan struct{})
	for p := range files {
		ct, err := c.OpenAt(context.Background(), p, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		ct.Close()
	}
	misses := int64(len(files))
	deadline := time.Now().Add(5 * time.Second)
	for b.opens.Load() < misses+maxFills && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if n := b.opens.Load() - misses; n != maxFills {
		t.Fatalf("%d fills in flight, want %d", n, maxFills)
	}
	close(b.gate)
	c.waitFills()
}

// sizeLiar lists a 10-byte file but serves a stream that never ends, as a
// stale listing for a file that grew would.
type sizeLiar struct {
	store.Store
	size int64 // reported Content.Size
	read atomic.Int64
}

func (s *sizeLiar) Stat(ctx context.Context, p string) (store.Entry, error) {
	return store.Entry{Name: p, Kind: store.KindFile, Size: 10, Digest: digestOf("0123456789")}, nil
}

func (s *sizeLiar) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	return store.Content{ReadCloser: io.NopCloser(countingZeros{&s.read}), Version: "v", Size: s.size}, nil
}

type countingZeros struct{ n *atomic.Int64 }

func (z countingZeros) Read(p []byte) (int, error) {
	clear(p)
	z.n.Add(int64(len(p)))
	return len(p), nil
}

func TestFillStopsAtListedSize(t *testing.T) {
	for _, size := range []int64{-1, 1 << 40} {
		s := &sizeLiar{size: size}
		c := New(s, Config{Dir: t.TempDir(), MaxDisk: 1 << 30})
		ct, err := c.OpenAt(context.Background(), "f", 1, 0) // not 0, which copies instead
		if err != nil {
			t.Fatal(err)
		}
		ct.Close()
		done := make(chan struct{})
		go func() { c.waitFills(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			c.Close()
			t.Fatalf("size %d: fill kept reading (%d bytes)", size, s.read.Load())
		}
		if n := s.read.Load(); n > 11 {
			t.Fatalf("size %d: fill read %d bytes of a 10-byte file", size, n)
		}
		c.Close()
	}
}

// A stream may be closed while the store shuts down or after it did, which
// must not start a download nobody waits for.
func TestNoFillAfterClose(t *testing.T) {
	c, b := newTestCache(t, map[string]string{"a": "hello"})
	e, err := c.Stat(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	before := b.opens.Load()
	c.startFill("a", e)
	c.waitFills()
	if n := b.opens.Load(); n != before {
		t.Fatalf("backend opens %d -> %d after Close", before, n)
	}
}

// Run with -race, which reports a WaitGroup.Add that is not ordered with
// the Wait in Close.
func TestFillRacingClose(t *testing.T) {
	for range 200 {
		c, _ := newTestCache(t, map[string]string{"a": "hello"})
		e, err := c.Stat(context.Background(), "a")
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() { <-start; c.startFill("a", e) })
		}
		wg.Go(func() { <-start; c.Close() })
		close(start)
		wg.Wait()
	}
}

// A server that stops sending must not hold a fill slot forever.
func TestStalledFillIsAborted(t *testing.T) {
	c, b := newTestCache(t, map[string]string{"a": "hello"})
	c.stallTimeout = 20 * time.Millisecond
	b.gate = make(chan struct{}) // never closed: the fill gets no bytes
	open(t, c, "a", 1).Close()
	done := make(chan struct{})
	go func() { c.waitFills(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a stalled fill was not aborted")
	}
	if len(c.slots) != 0 {
		t.Fatal("the aborted fill kept its slot")
	}
}

// slowStream sends one byte per read, pausing before each.
type slowStream struct {
	store.Store
	pause time.Duration
}

func (s slowStream) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	c, err := s.Store.OpenAt(ctx, p, off, n)
	r := c.ReadCloser
	c.ReadCloser = io.NopCloser(readerFunc(func(p []byte) (int, error) {
		select {
		case <-time.After(s.pause):
		case <-ctx.Done():
			return 0, ctx.Err()
		}
		return r.Read(p[:min(1, len(p))])
	}))
	return c, err
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// Only a lack of progress aborts a fill, not its total duration.
func TestSlowFillCompletes(t *testing.T) {
	m := storetest.NewMem()
	m.File("a", "0123456789")
	c := New(slowStream{m, 50 * time.Millisecond}, Config{Dir: t.TempDir(), MaxDisk: 1 << 20, MemoryTTL: time.Minute})
	defer c.Close()
	c.stallTimeout = 300 * time.Millisecond // less than the ten reads take
	open(t, c, "a", 1).Close()
	c.waitFills()
	if _, ok := c.mem.Get(digestOf("0123456789")); !ok {
		t.Fatal("a slow but steady fill was aborted")
	}
}

// A cache directory that became unreadable fails every open of every file.
func TestBlobOpenErrorsAreLoggedOnce(t *testing.T) {
	c, _ := newTestCache(t, map[string]string{"a": "hello"})
	// A symlink loop makes opening a blob fail with something other than
	// ErrNotExist, also when the tests run as root.
	blob := c.disk.blobPath(digestOf("hello"))
	os.MkdirAll(filepath.Dir(blob), 0o700)
	if err := os.Symlink(blob, blob); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	for range 5 {
		if _, ok := c.cached(digestOf("hello"), 0); ok {
			t.Fatal("hit on an unreadable blob")
		}
	}
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Fatalf("logged %d lines, want 1:\n%s", n, buf.String())
	}
}
