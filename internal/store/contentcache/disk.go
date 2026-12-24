package contentcache

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// staleTemp is how old a temporary file must be before openDisk removes it.
// Younger ones may belong to a fill in progress in another mount sharing the
// directory.
const staleTemp = time.Hour

// fullDiskFree is how much a write that finds the file system full evicts
// before it is retried: enough for the largest file cached, so that one
// blob does not rescan the cache repeatedly.
const fullDiskFree = prefetchMax

// errDigestMismatch reports downloaded bytes that do not hash to the
// expected digest, typically because the file changed during the download.
var errDigestMismatch = errors.New("content does not match its digest")

// disk stores file contents under <dir>/blobs/<2 hex>/<64 hex>, keyed by
// SHA-256, and keeps their total size at most max by evicting the least
// recently used blobs (by mtime, which open refreshes).
//
// Blobs are immutable and written by rename, so several processes may share
// one directory; each only serializes its own evictions.
type disk struct {
	dir string
	max int64
	// write writes to a temporary file; a field so tests can fill the disk.
	write func(f *os.File, p []byte) (int, error)

	mu sync.Mutex // guards the fields below and serializes eviction

	total int64 // bytes in blobs/, as of the last scan plus later puts
	scans int   // number of scans of blobs/, for tests
}

// openDisk prepares dir for use as a disk tier limited to max bytes. It
// creates the blobs and tmp directories with mode 0700 and removes temporary
// files left by fills that never finished.
func openDisk(dir string, max int64) (*disk, error) {
	for _, sub := range []string{"blobs", "tmp"} {
		p := filepath.Join(dir, sub)
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, err
		}
		// MkdirAll leaves an existing directory's mode alone; the cache holds
		// private data, so tighten it.
		if err := os.Chmod(p, 0o700); err != nil { //nolint:gosec // a directory needs the execute bit
			return nil, err
		}
	}
	d := &disk{dir: dir, max: max, write: (*os.File).Write}
	ents, err := os.ReadDir(filepath.Join(dir, "tmp"))
	if err != nil {
		return nil, err
	}
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > staleTemp {
			_ = os.Remove(filepath.Join(dir, "tmp", e.Name()))
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.scan(nil); err != nil {
		return nil, err
	}
	return d, nil
}

// hexOf returns the hex part of a "sha256:<64 lowercase hex>" digest and
// whether digest has that form. Only such digests are used as file names.
func hexOf(digest string) (string, bool) {
	h, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(h) != 64 {
		return "", false
	}
	for i := range len(h) {
		if c := h[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	return h, true
}

// blobPath returns where the blob for digest lives. digest must be valid.
func (d *disk) blobPath(digest string) string {
	h, _ := hexOf(digest)
	return filepath.Join(d.dir, "blobs", h[:2], h)
}

// open returns the blob for digest, or an error wrapping fs.ErrNotExist if
// it is not cached or digest is not a SHA-256 digest. A hit refreshes the
// blob's mtime, which is what eviction orders by. The caller closes the file.
func (d *disk) open(digest string) (*os.File, error) {
	if _, ok := hexOf(digest); !ok {
		return nil, fs.ErrNotExist
	}
	p := d.blobPath(digest)
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now) // best effort: a failure only skews eviction
	return f, nil
}

// put stores the content read from r under digest; see blobWriter.commit for
// how it is verified and published.
func (d *disk) put(digest string, r io.Reader, verified func()) error {
	if _, ok := hexOf(digest); !ok {
		return fmt.Errorf("unsupported digest %q", digest)
	}
	w, err := d.create()
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, r); err != nil {
		w.abort()
		return err
	}
	return w.commit(digest, verified)
}

// blobWriter writes one blob to a temporary file, hashing it on the way.
// The blob becomes visible only through commit. The owner must end it with
// exactly one call to commit or abort. It is not safe for concurrent use.
type blobWriter struct {
	d   *disk
	tmp *os.File
	h   hash.Hash
	n   int64
}

// create starts a new blob in the tmp directory.
func (d *disk) create() (*blobWriter, error) {
	tmp, err := os.CreateTemp(filepath.Join(d.dir, "tmp"), "fill-*")
	if err != nil {
		return nil, err
	}
	return &blobWriter{d: d, tmp: tmp, h: sha256.New()}, nil
}

// Write implements io.Writer. If the file system is full, it evicts old
// blobs and retries once. After an error the blob is incomplete and must be
// aborted.
func (w *blobWriter) Write(p []byte) (int, error) {
	n, err := w.d.write(w.tmp, p)
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		if w.d.free(fullDiskFree) == nil {
			var m int
			m, err = w.d.write(w.tmp, p[n:])
			n += m
		}
	}
	w.h.Write(p[:n])
	w.n += int64(n)
	return n, err
}

// abort discards the blob.
func (w *blobWriter) abort() {
	_ = w.tmp.Close()
	_ = os.Remove(w.tmp.Name())
}

// commit publishes the blob under digest if its hash equals digest, and
// returns errDigestMismatch otherwise. verified, if not nil, is called once
// the hash matched and before the blob becomes visible. A blob larger than
// the disk limit is not kept. commit then evicts blobs if the total exceeds
// the limit. The temporary file is gone afterwards, whatever the result.
func (w *blobWriter) commit(digest string, verified func()) error {
	defer os.Remove(w.tmp.Name()) // a no-op once renamed
	if err := w.tmp.Close(); err != nil {
		return err
	}
	if want, ok := hexOf(digest); !ok || hex.EncodeToString(w.h.Sum(nil)) != want {
		return errDigestMismatch
	}
	if verified != nil {
		verified()
	}
	d := w.d
	if w.n > d.max {
		return nil
	}
	p := d.blobPath(digest)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := os.Stat(p)
	existed := err == nil
	if err := os.Rename(w.tmp.Name(), p); err != nil {
		return err
	}
	if !existed {
		d.total += w.n
	}
	if d.total <= d.max {
		return nil
	}
	return d.evict(d.max)
}

// blob is a cached file as seen by a scan.
type blob struct {
	path  string
	size  int64
	mtime time.Time
}

// scan recomputes d.total from the files in blobs/, picking up blobs added
// or removed by other processes, and appends each blob to *blobs if blobs is
// not nil. d.mu must be held.
func (d *disk) scan(blobs *[]blob) error {
	d.scans++
	var total int64
	err := filepath.WalkDir(filepath.Join(d.dir, "blobs"), func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if e.IsDir() {
			return nil
		}
		fi, err := e.Info()
		if err != nil {
			return nil // removed since the directory was read
		}
		if blobs != nil {
			*blobs = append(*blobs, blob{p, fi.Size(), fi.ModTime()})
		}
		total += fi.Size()
		return nil
	})
	if err != nil {
		return err
	}
	d.total = total
	return nil
}

// free evicts the least recently used blobs, n bytes or slightly more.
func (d *disk) free(n int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.evict(max(d.total-n, 0))
}

// evict removes the least recently used blobs until their total size is at
// most limit. It rescans first, since the running total may be off by what
// other processes did. Blobs removed concurrently are skipped. d.mu must be
// held.
func (d *disk) evict(limit int64) error {
	var blobs []blob
	if err := d.scan(&blobs); err != nil {
		return err
	}
	sort.Slice(blobs, func(i, j int) bool { return blobs[i].mtime.Before(blobs[j].mtime) })
	for _, b := range blobs {
		if d.total <= limit {
			break
		}
		if err := os.Remove(b.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		d.total -= b.size
	}
	return nil
}
