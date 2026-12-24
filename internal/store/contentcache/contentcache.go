// Package contentcache provides a store.Store decorator that serves file
// content from a local cache keyed by content digest.
//
// A digest names immutable bytes, so cached content is never stale: which
// bytes a path currently holds is decided by the digest in its entry, and so
// by the freshness of the listing below this decorator. Small files are also
// kept in memory.
package contentcache

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"sync"
	"time"

	cachev2 "go.xchunk.org/cache/v2"

	"go.xchunk.org/velafs/internal/store"
)

const (
	// prefetchMax is the largest file cached on a miss, from the reader's
	// stream or by a background download. Larger files, typically videos,
	// are only streamed.
	prefetchMax = 64 << 20
	// memoryMax is the largest file kept in memory as well as on disk.
	memoryMax = 256 << 10
	// memoryEntries bounds the memory tier to memoryEntries*memoryMax bytes
	// (64 MiB).
	memoryEntries = 256
	// fillIndexTTL is how long a completed fill is remembered when the
	// memory tier is disabled.
	fillIndexTTL = time.Minute
	// maxFills bounds the background downloads in flight. A miss beyond it
	// is not filled; a later open of the file tries again.
	maxFills = 4
	// stallTimeout is how long a background download may go without receiving
	// a byte. It exceeds the HTTP client's own timeouts for connecting and
	// for response headers, which give clearer errors.
	stallTimeout = time.Minute
	// openErrInterval is the shortest time between two log lines about blobs
	// that cannot be opened. The cause usually affects every blob.
	openErrInterval = time.Minute
	// headTTL and headEntries bound how long and how many file heads are kept
	// in memory, headEntries*store.HeadSize bytes (64 MiB) at most.
	headTTL     = 24 * time.Hour
	headEntries = 4096
	// versionTTL and versionEntries bound how long and how many backend
	// versions are remembered; see Store.versions.
	versionTTL     = 24 * time.Hour
	versionEntries = 1 << 16
)

// errBusy reports a fill skipped because maxFills are in flight.
var errBusy = errors.New("too many fills in flight")

// errStalled reports a fill aborted after stallTimeout without progress.
var errStalled = errors.New("download stalled")

// Config configures a Store.
type Config struct {
	// Dir holds the disk tier. If it cannot be used, the disk tier is
	// disabled and New logs why.
	Dir string
	// MaxDisk bounds the disk tier in bytes; 0 or less disables it.
	MaxDisk int64
	// MemoryTTL is how long small files stay in memory; 0 or less disables
	// the memory tier. It also bounds how long a completed fill is
	// remembered.
	MemoryTTL time.Duration
}

// Store is a store.Store that serves OpenAt from a memory tier and a disk
// tier keyed by Entry.Digest, and passes everything else to the wrapped
// store. On a miss it streams from the wrapped store. A file up to 64 MiB
// read from start to end is cached from that same stream; if the reader
// starts elsewhere or stops early, the whole file is downloaded in the
// background, and concurrent misses on one digest share that download. The
// start of a file, asked for on its own, is cached on its own.
//
// OpenAt calls Stat on every open, so the wrapped store should answer Stat
// cheaply, as the listing cache does. Store is safe for concurrent use.
// Close it to stop background downloads.
type Store struct {
	s    store.Store
	disk *disk                          // nil: disk tier disabled
	mem  *cachev2.Cache[string, []byte] // nil: memory tier disabled
	// fills makes downloads single-flight per digest and remembers which
	// ones completed.
	fills *cachev2.Cache[string, struct{}]
	// versions maps a digest to the version the wrapped store reported for
	// bytes a fill verified against it, when that version is not the digest
	// itself (R2 redirect, nginx accel). Hits report it, so a handle that
	// started on the backend can reopen on the cache and back.
	versions *cachev2.Cache[string, string]
	// heads holds the first store.HeadSize bytes of larger files.
	heads *cachev2.Cache[string, []byte]
	slots chan struct{} // one token per fill in flight

	// Fields so tests can lower them.
	prefetchMax  int64
	stallTimeout time.Duration

	ctx    context.Context // parent of every fill; canceled by Close
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex // guards the fields below and orders wg.Add before Close's Wait
	closed  bool
	copying map[string]struct{} // digests a copier is caching
	// openErrAt is when a failure to open a blob was last logged.
	openErrAt time.Time
}

// New returns a Store over s configured by cfg. A cache directory that
// cannot be used disables the disk tier instead of failing, since the mount
// works without it.
func New(s store.Store, cfg Config) *Store {
	c := &Store{
		s:            s,
		prefetchMax:  prefetchMax,
		stallTimeout: stallTimeout,
		versions:     cachev2.New[string, string](versionTTL, cachev2.WithMaxEntries(versionEntries)),
		slots:        make(chan struct{}, maxFills),
		heads:        cachev2.New[string, []byte](headTTL, cachev2.WithMaxEntries(headEntries)),
		copying:      map[string]struct{}{},
	}
	if cfg.MaxDisk > 0 {
		d, err := openDisk(cfg.Dir, cfg.MaxDisk)
		if err != nil {
			log.Printf("velafs: content cache directory unusable, caching in memory only: %v", err)
		} else {
			c.disk = d
		}
	}
	indexTTL := fillIndexTTL
	if cfg.MemoryTTL > 0 {
		c.mem = cachev2.New[string, []byte](cfg.MemoryTTL, cachev2.WithMaxEntries(memoryEntries))
		indexTTL = cfg.MemoryTTL
	}
	c.fills = cachev2.New[string, struct{}](indexTTL)
	c.ctx, c.cancel = context.WithCancel(context.Background())
	return c
}

// Close cancels background downloads and waits for them to stop. Streams
// may still be closed afterwards, and a late OpenAt starts no download.
func (c *Store) Close() {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.cancel()
	c.wg.Wait()
}

// waitFills waits for the background downloads started so far.
func (c *Store) waitFills() { c.wg.Wait() }

// Stat implements store.Store by passing through.
func (c *Store) Stat(ctx context.Context, p string) (store.Entry, error) {
	return c.s.Stat(ctx, p)
}

// List implements store.Store by passing through.
func (c *Store) List(ctx context.Context, dir string) ([]store.Entry, error) {
	return c.s.List(ctx, dir)
}

// OpenAt implements store.Store. Content served from the cache has the
// version the wrapped store reported when the bytes were filled, which is
// the entry's Digest on deployments that serve Vela's own ETag, so a handle
// may switch between cache and backend across reopens.
//
// A caller that needs only bytes within the first store.HeadSize gets them
// without the file being downloaded for the cache.
func (c *Store) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	e, err := c.s.Stat(ctx, p)
	if err != nil || e.Kind != store.KindFile || e.Digest == "" {
		return c.s.OpenAt(ctx, p, off, n)
	}
	if ct, ok := c.cached(e.Digest, off); ok {
		return ct, nil
	}
	// An empty file has no head, and no valid Range to ask for it.
	if n > 0 && e.Size > 0 {
		if off+n <= store.HeadSize {
			return c.openHead(ctx, p, e, off)
		}
		return c.s.OpenAt(ctx, p, off, n)
	}
	ct, err := c.s.OpenAt(ctx, p, off, 0)
	if err != nil {
		return ct, err
	}
	if off == 0 {
		return c.copyFrom(ct, p, e, nil), nil
	}
	// A reader that started with the head goes on from the backend. The head
	// completes the copy of its stream.
	if b, ok := c.heads.Get(e.Digest); ok && off <= int64(len(b)) {
		return c.copyFrom(ct, p, e, b[:off]), nil
	}
	c.startFill(p, e)
	return ct, nil
}

// cached serves digest at off from memory or disk.
func (c *Store) cached(digest string, off int64) (store.Content, bool) {
	if c.mem != nil {
		if b, ok := c.mem.Get(digest); ok {
			return c.memContent(b, digest, off), true
		}
	}
	if c.disk == nil {
		return store.Content{}, false
	}
	f, err := c.disk.open(digest)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.logOpenErr(err)
		}
		// Evicted or removed after a completed fill: forget it so this miss
		// refills. Only a completed one: Invalidate also detaches a fill in
		// flight, and the next miss would start a second download.
		if _, done := c.fills.Get(digest); done {
			c.fills.Invalidate(digest)
		}
		return store.Content{}, false
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return store.Content{}, false
	}
	if c.mem != nil && fi.Size() <= memoryMax {
		b, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			return store.Content{}, false
		}
		c.mem.Set(digest, b)
		return c.memContent(b, digest, off), true
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		_ = f.Close()
		return store.Content{}, false
	}
	return store.Content{ReadCloser: f, Version: c.version(digest), Size: fi.Size()}, true
}

// logOpenErr logs a failure to open a blob, at most once per
// openErrInterval.
func (c *Store) logOpenErr(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now := time.Now(); now.Sub(c.openErrAt) >= openErrInterval {
		c.openErrAt = now
		log.Printf("velafs: content cache: %v (further errors like this are not logged for %v)", err, openErrInterval)
	}
}

// memContent serves b from off.
func (c *Store) memContent(b []byte, digest string, off int64) store.Content {
	off = min(max(off, 0), int64(len(b)))
	return store.Content{ReadCloser: io.NopCloser(bytes.NewReader(b[off:])), Version: c.version(digest), Size: int64(len(b))}
}

// version returns the version to report for cached bytes of digest: the
// wrapped store's version if a fill recorded one, else the digest. A blob
// filled before this process started has no record; on deployments whose
// versions are not digests, a handle that started on it fails to reopen on
// the backend, which only happens if the blob is evicted meanwhile.
func (c *Store) version(digest string) string {
	if v, ok := c.versions.Get(digest); ok {
		return v
	}
	return digest
}

// inMemory reports whether e is small enough for the memory tier.
func (c *Store) inMemory(e store.Entry) bool {
	return c.mem != nil && e.Size <= memoryMax
}

// cacheable reports whether e is small enough to cache and some tier can
// hold it.
func (c *Store) cacheable(e store.Entry) bool {
	return e.Size <= c.prefetchMax && (c.disk != nil || c.inMemory(e))
}

// startFill downloads e in the background unless it is not cacheable or the
// Store is closed. Concurrent calls for one digest share one download.
func (c *Store) startFill(p string, e store.Entry) {
	if !c.cacheable(e) {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.wg.Add(1)
	c.mu.Unlock()
	go func() {
		defer c.wg.Done()
		// The load function logs its own errors.
		_, _ = c.fills.GetOrSetContext(c.ctx, e.Digest, func(ctx context.Context) (struct{}, error) {
			select {
			case c.slots <- struct{}{}:
				defer func() { <-c.slots }()
			default:
				return struct{}{}, errBusy // not cached: a later miss retries
			}
			err := c.fill(ctx, p, e)
			if err != nil && ctx.Err() == nil {
				log.Printf("velafs: content cache: filling %s: %v", p, err)
			}
			return struct{}{}, err
		})
	}()
}

// fill downloads p in full and stores it under e.Digest. Bytes that do not
// match the digest, because p changed meanwhile, are discarded; reading
// stops one byte past e.Size, so a file that grew costs no more than that.
// A download that receives nothing for stallTimeout fails with errStalled.
func (c *Store) fill(ctx context.Context, p string, e store.Entry) (err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stall := time.AfterFunc(c.stallTimeout, func() { cancel(errStalled) })
	defer stall.Stop()
	defer func() {
		if err != nil && errors.Is(context.Cause(ctx), errStalled) {
			err = errStalled // rather than the canceled read it caused
		}
	}()
	ct, err := c.s.OpenAt(ctx, p, 0, 0)
	if err != nil {
		return err
	}
	defer ct.Close()
	if ct.Size >= 0 && ct.Size != e.Size {
		return fmt.Errorf("%w: size %d, listed %d", errDigestMismatch, ct.Size, e.Size)
	}
	body := io.LimitReader(&progressReader{r: ct, timer: stall, d: c.stallTimeout}, e.Size+1)
	if !c.inMemory(e) {
		return c.disk.put(e.Digest, body, func() { c.recordVersion(e.Digest, ct.Version) })
	}
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	return c.storeBytes(e.Digest, b, ct.Version)
}

// progressReader restarts timer for another d whenever r returns bytes.
type progressReader struct {
	r     io.Reader
	timer *time.Timer
	d     time.Duration
}

// Read implements io.Reader.
func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.timer.Reset(p.d)
	}
	return n, err
}

// storeBytes verifies b against digest and stores it in memory and, if
// there is a disk tier, on disk. version is what the wrapped store reported
// for b. The Store owns b afterwards. The memory tier must be enabled.
func (c *Store) storeBytes(digest string, b []byte, version string) error {
	if !matches(b, digest) {
		return errDigestMismatch
	}
	c.recordVersion(digest, version)
	c.mem.Set(digest, b)
	if c.disk != nil {
		return c.disk.put(digest, bytes.NewReader(b), nil)
	}
	return nil
}

// recordVersion remembers version as the wrapped store's version of digest.
// Call it only once the bytes are verified: a version paired with the wrong
// digest would let a handle splice two versions of a file.
func (c *Store) recordVersion(digest, version string) {
	if version != "" && version != digest {
		c.versions.Set(digest, version)
	}
}

// matches reports whether b hashes to digest.
func matches(b []byte, digest string) bool {
	h, ok := hexOf(digest)
	sum := sha256.Sum256(b)
	return ok && hex.EncodeToString(sum[:]) == h
}
