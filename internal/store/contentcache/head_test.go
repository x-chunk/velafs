package contentcache

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"go.xchunk.org/velafs/internal/store"
)

// sniff reads the first bytes of p the way type detection does.
func sniff(t *testing.T, c *Store, p string) string {
	t.Helper()
	ct, err := c.OpenAt(context.Background(), p, 0, 512)
	if err != nil {
		t.Fatal(err)
	}
	got := readN(t, ct, 5)
	ct.Close()
	c.waitFills()
	return got
}

func TestSniffCachesOnlyTheHead(t *testing.T) {
	content := "PNG" + strings.Repeat("p", 10*store.HeadSize)
	for name, prefetch := range map[string]int64{"cacheable": prefetchMax, "too large to cache": 1 << 10} {
		t.Run(name, func(t *testing.T) {
			c, b := newTestCache(t, map[string]string{"a": content})
			c.prefetchMax = prefetch
			for range 3 {
				if got := sniff(t, c, "a"); got != content[:5] {
					t.Fatalf("sniffed %q", got)
				}
			}
			wantOpens(t, b, 1)
			if n := b.limit.Load(); n != store.HeadSize {
				t.Fatalf("asked the backend for %d bytes, want %d", n, store.HeadSize)
			}
			wantNoFiles(t, c)
		})
	}
}

func TestSniffCachesSmallFileWhole(t *testing.T) {
	content := strings.Repeat("s", store.HeadSize)
	c, b := newTestCache(t, map[string]string{"a": content, "empty": ""})
	sniff(t, c, "a")
	if got, _ := read(t, c, "a", 0); got != content {
		t.Fatal("cached read returned wrong content")
	}
	wantOpens(t, b, 1)
	if _, err := os.Stat(c.disk.blobPath(digestOf(content))); err != nil {
		t.Fatalf("small file not on disk: %v", err)
	}
	for range 2 {
		ct, err := c.OpenAt(context.Background(), "empty", 0, 512)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(ct); len(got) != 0 || err != nil {
			t.Fatalf("empty file read %q, %v", got, err)
		}
		ct.Close()
	}
	wantOpens(t, b, 2)
}

// A reader that goes on after the head must not make the file download twice.
func TestReadingOnAfterHeadDownloadsOnce(t *testing.T) {
	content := tiers["disk"]
	for _, off := range []int{512, store.HeadSize} {
		c, b := newTestCache(t, map[string]string{"a": content})
		sniff(t, c, "a")
		ct := open(t, c, "a", int64(off))
		if got := readN(t, ct, len(content)-off); got != content[off:] {
			t.Fatal("rest of the file is wrong")
		}
		ct.Close()
		c.waitFills()
		if got, _ := read(t, c, "a", 0); got != content {
			t.Fatal("cached read returned wrong content")
		}
		wantOpens(t, b, 2)
	}
}

// Without the whole file its digest cannot be checked. Only a backend that
// reports the digest as the version proves which content a head belongs to.
func TestUnverifiedHeadIsNotCached(t *testing.T) {
	long := strings.Repeat("l", 2*store.HeadSize)
	t.Run("foreign version", func(t *testing.T) {
		c, b := newTestCache(t, map[string]string{"a": long})
		b.version = `"r2-etag"`
		sniff(t, c, "a")
		sniff(t, c, "a")
		wantOpens(t, b, 2)
	})
	for name, size := range map[string]int{"small": 100, "large": 2 * store.HeadSize} {
		t.Run("changed "+name, func(t *testing.T) {
			listed, actual := strings.Repeat("o", size), strings.Repeat("n", size)
			c, b := newStaleCache(t, listed, actual)
			for range 2 {
				if got := sniff(t, c, "a"); got != "nnnnn" {
					t.Fatalf("sniffed %q, want the current content", got)
				}
			}
			wantOpens(t, b, 2)
			wantNoFiles(t, c)
		})
	}
}
