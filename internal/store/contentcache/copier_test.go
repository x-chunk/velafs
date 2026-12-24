package contentcache

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/storetest"
)

// tiers names one content per cache tier.
var tiers = map[string]string{"memory": "0123456789", "disk": strings.Repeat("d", memoryMax+1)}

// open opens p at off through c.
func open(t *testing.T, c *Store, p string, off int64) store.Content {
	t.Helper()
	ct, err := c.OpenAt(context.Background(), p, off)
	if err != nil {
		t.Fatalf("OpenAt(%q, %d): %v", p, off, err)
	}
	return ct
}

// readN reads exactly n bytes, so it never sees EOF, like a file handle
// that knows the size.
func readN(t *testing.T, r io.Reader, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantOpens(t *testing.T, b *backend, want int64) {
	t.Helper()
	if n := b.opens.Load(); n != want {
		t.Fatalf("backend opens = %d, want %d", n, want)
	}
}

// wantNoFiles checks that neither blobs nor temporary files are left.
func wantNoFiles(t *testing.T, c *Store) {
	t.Helper()
	for _, pattern := range []string{"blobs/*/*", "tmp/*"} {
		if m, _ := filepath.Glob(filepath.Join(c.disk.dir, pattern)); len(m) != 0 {
			t.Fatalf("files left in the cache: %v", m)
		}
	}
}

func TestFullReadDownloadsOnce(t *testing.T) {
	for name, content := range tiers {
		t.Run(name, func(t *testing.T) {
			c, b := newTestCache(t, map[string]string{"a": content})
			ct := open(t, c, "a", 0)
			if got := readN(t, ct, len(content)); got != content {
				t.Fatal("first read returned wrong content")
			}
			ct.Close()
			c.waitFills()
			if got, _ := read(t, c, "a", 0); got != content {
				t.Fatal("cached read returned wrong content")
			}
			wantOpens(t, b, 1)
			if m, _ := filepath.Glob(filepath.Join(c.disk.dir, "tmp/*")); len(m) != 0 {
				t.Fatalf("temporary files left: %v", m)
			}
		})
	}
}

// A handle never reads the stream of an empty file.
func TestEmptyFileCachedOnOpen(t *testing.T) {
	c, b := newTestCache(t, map[string]string{"a": ""})
	open(t, c, "a", 0).Close()
	c.waitFills()
	if got, _ := read(t, c, "a", 0); got != "" {
		t.Fatalf("read %q from an empty file", got)
	}
	wantOpens(t, b, 1)
}

func TestEarlyCloseFillsInBackground(t *testing.T) {
	for name, content := range tiers {
		t.Run(name, func(t *testing.T) {
			c, b := newTestCache(t, map[string]string{"a": content})
			ct := open(t, c, "a", 0)
			readN(t, ct, 1)
			wantOpens(t, b, 1)
			ct.Close()
			ct.Close()
			c.waitFills()
			wantOpens(t, b, 2)
			if got, _ := read(t, c, "a", 0); got != content {
				t.Fatal("cached read returned wrong content")
			}
			wantOpens(t, b, 2)
		})
	}
}

func TestSecondReaderDoesNotCopy(t *testing.T) {
	content := tiers["disk"]
	c, b := newTestCache(t, map[string]string{"a": content})
	first, second := open(t, c, "a", 0), open(t, c, "a", 0)
	readN(t, second, len(content))
	second.Close()
	c.waitFills()
	wantOpens(t, b, 2)
	if _, err := os.Stat(c.disk.blobPath(digestOf(content))); err == nil {
		t.Fatal("the second reader filled the cache")
	}
	readN(t, first, len(content))
	first.Close()
	c.waitFills()
	read(t, c, "a", 0)
	wantOpens(t, b, 2)
}

// staleStore lists a fixed entry whatever the content is by now.
type staleStore struct {
	store.Store
	listed store.Entry
}

func (s staleStore) Stat(context.Context, string) (store.Entry, error) { return s.listed, nil }

// newStaleCache returns a cache over a file listed with content listed that
// holds content actual.
func newStaleCache(t *testing.T, listed, actual string) (*Store, *backend) {
	t.Helper()
	m := storetest.NewMem()
	m.File("a", listed)
	e, err := m.Stat(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	m.File("a", actual)
	b := &backend{Store: staleStore{m, e}}
	c, err := New(b, Config{Dir: t.TempDir(), MaxDisk: 1 << 30, MemoryTTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, b
}

func TestChangedContentNotCached(t *testing.T) {
	for name, listed := range tiers {
		t.Run(name, func(t *testing.T) {
			actual := strings.Repeat("n", len(listed))
			c, b := newStaleCache(t, listed, actual)
			for want := int64(1); want <= 2; want++ { // the second read must miss too
				if got, _ := read(t, c, "a", 0); got != actual {
					t.Fatal("read did not return the current content")
				}
				c.waitFills()
				wantOpens(t, b, want)
			}
			wantNoFiles(t, c)
		})
	}
}

func TestStaleSizeNotFilled(t *testing.T) {
	c, b := newStaleCache(t, "short", "much longer")
	if got, _ := read(t, c, "a", 0); got != "much longer" {
		t.Fatalf("read %q", got)
	}
	c.waitFills()
	wantOpens(t, b, 1)
	wantNoFiles(t, c)
}

func TestCopyFailureKeepsReading(t *testing.T) {
	content := tiers["disk"]
	c, b := newTestCache(t, map[string]string{"a": content})
	ct := open(t, c, "a", 0)
	readN(t, ct, 1)
	ct.ReadCloser.(*copier).blob.tmp.Close() // later writes fail
	if got := readN(t, ct, len(content)-1); got != content[1:] {
		t.Fatal("read after a failed copy returned wrong content")
	}
	ct.Close()
	c.waitFills()
	wantOpens(t, b, 1)
	wantNoFiles(t, c)
}

func TestStreamClosedAfterStoreClose(t *testing.T) {
	c, b := newTestCache(t, map[string]string{"a": tiers["disk"]})
	ct := open(t, c, "a", 0)
	readN(t, ct, 1)
	c.Close()
	ct.Close()
	c.waitFills()
	wantOpens(t, b, 1)
	wantNoFiles(t, c)
}
