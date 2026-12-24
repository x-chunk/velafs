package contentcache

import (
	"io"
	"log"

	"go.xchunk.org/velafs/internal/store"
)

// copier is a backend stream that copies what its
// reader consumes, so that a file read in full enters the cache without a
// second download. The copy is published once the listed size has been read
// and the digest matches; the reader need not reach EOF, because a file
// handle never reads past the announced size.
//
// The stream starts at byte 0, or later if the bytes before it are known.
// If it is closed before the copy is complete, the file is downloaded in the
// background instead. A copy that fails is dropped and never affects the
// reader. Like any stream, a copier is not safe for concurrent use.
type copier struct {
	io.ReadCloser
	c       *Store
	path    string
	e       store.Entry
	version string // the backend's version of the stream

	active bool // the copy is neither published nor dropped yet
	n      int64
	// Exactly one of these holds the copy: blob, or buf if blob is nil.
	blob *blobWriter
	buf  []byte
}

// copyFrom wraps ct in a copier. ct is the content of e opened after head,
// the file's first bytes, which is empty for a stream from the start. It
// returns ct itself when there is nothing to copy: e is not cacheable, ct
// has another size than listed, or another stream is copying e.Digest.
func (c *Store) copyFrom(ct store.Content, p string, e store.Entry, head []byte) store.Content {
	// A different size means the listing is stale, so the digest cannot match.
	if !c.cacheable(e) || (ct.Size >= 0 && ct.Size != e.Size) || !c.claim(e.Digest) {
		return ct
	}
	t := &copier{ReadCloser: ct.ReadCloser, c: c, path: p, e: e, version: ct.Version, active: true}
	if c.inMemory(e) {
		t.buf = make([]byte, 0, e.Size)
	} else {
		w, err := c.disk.create()
		if err != nil {
			c.release(e.Digest)
			log.Printf("velafs: content cache: copying %s: %v", p, err)
			return ct
		}
		t.blob = w
	}
	if e.Size == 0 {
		t.publish() // a handle never reads an empty stream
	}
	if len(head) > 0 {
		t.copy(head)
	}
	ct.ReadCloser = t
	return ct
}

// Read implements io.Reader. It returns exactly what the backend stream
// returned.
func (t *copier) Read(p []byte) (int, error) {
	n, err := t.ReadCloser.Read(p)
	if t.active && n > 0 {
		t.copy(p[:n])
	}
	return n, err
}

// Close implements io.Closer. If the copy is still incomplete, it is
// discarded and a background download starts.
func (t *copier) Close() error {
	err := t.ReadCloser.Close()
	if t.active {
		t.drop()
		t.c.startFill(t.path, t.e)
	}
	return err
}

// copy adds b to the copy and publishes it once it is complete.
func (t *copier) copy(b []byte) {
	t.n += int64(len(b))
	if t.n > t.e.Size {
		t.fail(errDigestMismatch) // the file grew since it was listed
		return
	}
	if t.blob == nil {
		t.buf = append(t.buf, b...)
	} else if _, err := t.blob.Write(b); err != nil {
		t.fail(err)
		return
	}
	if t.n == t.e.Size {
		t.publish()
	}
}

// publish verifies the complete copy and stores it in the cache.
func (t *copier) publish() {
	t.active = false
	defer t.c.release(t.e.Digest)
	var err error
	if t.blob == nil {
		err = t.c.storeBytes(t.e.Digest, t.buf, t.version)
		t.buf = nil // now owned by the memory tier
	} else {
		err = t.blob.commit(t.e.Digest, func() { t.c.recordVersion(t.e.Digest, t.version) })
	}
	if err != nil {
		log.Printf("velafs: content cache: copying %s: %v", t.path, err)
	}
}

// fail drops the copy because of err.
func (t *copier) fail(err error) {
	log.Printf("velafs: content cache: copying %s: %v", t.path, err)
	t.drop()
}

// drop discards the copy.
func (t *copier) drop() {
	t.active = false
	if t.blob != nil {
		t.blob.abort()
	}
	t.buf = nil
	t.c.release(t.e.Digest)
}

// claim reserves digest for one copier and reports whether it was free.
func (c *Store) claim(digest string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, taken := c.copying[digest]; taken {
		return false
	}
	c.copying[digest] = struct{}{}
	return true
}

// release ends a claim on digest.
func (c *Store) release(digest string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.copying, digest)
}
