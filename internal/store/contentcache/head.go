package contentcache

import (
	"bytes"
	"context"
	"io"
	"log"

	"go.xchunk.org/velafs/internal/store"
)

// openHead serves the first store.HeadSize bytes of e from off, fetching and
// caching just those. A file no larger than that is thereby cached whole.
//
// Bytes that cannot be tied to e.Digest are served but not cached.
func (c *Store) openHead(ctx context.Context, p string, e store.Entry, off int64) (store.Content, error) {
	if b, ok := c.heads.Get(e.Digest); ok {
		return headContent(b, off, c.version(e.Digest), e.Size), nil
	}
	ct, err := c.s.OpenAt(ctx, p, 0, store.HeadSize)
	if err != nil {
		return ct, err
	}
	b, err := io.ReadAll(io.LimitReader(ct, store.HeadSize))
	_ = ct.Close()
	if err != nil {
		return store.Content{}, err
	}
	if ct.Size >= 0 && int64(len(b)) < min(ct.Size, store.HeadSize) {
		return store.Content{}, io.ErrUnexpectedEOF
	}
	switch {
	case ct.Size >= 0 && ct.Size != e.Size:
		// The listing is stale: these bytes belong to another digest.
	case e.Size <= store.HeadSize:
		if err := c.storeWhole(e, b, ct.Version); err != nil {
			log.Printf("velafs: content cache: storing %s: %v", p, err)
		}
	case ct.Version != "" && ct.Version == c.version(e.Digest):
		c.heads.Set(e.Digest, b)
	}
	return headContent(b, off, ct.Version, ct.Size), nil
}

// headContent serves b, the start of a file of the given size, from off.
func headContent(b []byte, off int64, version string, size int64) store.Content {
	off = min(off, int64(len(b)))
	return store.Content{ReadCloser: io.NopCloser(bytes.NewReader(b[off:])), Version: version, Size: size}
}

// storeWhole verifies b, the whole content of e, and stores it in the tiers
// that can hold it. The Store owns b afterwards.
func (c *Store) storeWhole(e store.Entry, b []byte, version string) error {
	switch {
	case c.inMemory(e):
		return c.storeBytes(e.Digest, b, version)
	case c.cacheable(e):
		return c.disk.put(e.Digest, bytes.NewReader(b), func() { c.recordVersion(e.Digest, version) })
	default:
		return nil
	}
}
