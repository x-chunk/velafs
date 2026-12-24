package fusefs

import (
	"context"
	"io"
	"slices"
	"testing"

	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/storetest"
)

// limitStore records the n of every OpenAt.
type limitStore struct {
	store.Store
	limits []int64 // handle reads are serialized
}

func (l *limitStore) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	l.limits = append(l.limits, n)
	return l.Store.OpenAt(ctx, p, off, n)
}

func newLimitHandle(t *testing.T, content string) (*handle, *limitStore) {
	t.Helper()
	m := storetest.NewMem()
	m.File("f", content)
	l := &limitStore{Store: m}
	h := newHandle(l, "f")
	t.Cleanup(func() { h.Release(context.Background()) })
	return h, l
}

func TestShortFirstReadAsksForHead(t *testing.T) {
	data := pattern(100 << 10)
	h, l := newLimitHandle(t, data)
	// Within the head, across its end, and on to the end of the file.
	off := 0
	for _, n := range []int{4096, 4096, 16 << 10, 64 << 10, 64 << 10} {
		want := data[off:min(off+n, len(data))]
		if got := readAt(t, h, int64(off), n); got != want {
			t.Fatalf("read of %d at %d returned %d wrong or missing bytes", n, off, len(got))
		}
		off += n
	}
	if want := []int64{store.HeadSize, 0}; !slices.Equal(l.limits, want) {
		t.Fatalf("limits = %v, want %v", l.limits, want)
	}
}

// Detecting a type and rewinding to read the file is what viewers do.
func TestRewindAfterHead(t *testing.T) {
	data := pattern(100 << 10)
	h, _ := newLimitHandle(t, data)
	readAt(t, h, 0, 4096)
	if got := readAt(t, h, 0, 64<<10); got != data[:64<<10] {
		t.Fatal("read after rewinding is wrong")
	}
}

// cat, cp and other bulk readers must not pay for an extra request.
func TestLongFirstReadOpensWholeFile(t *testing.T) {
	data := pattern(100 << 10)
	h, l := newLimitHandle(t, data)
	readAt(t, h, 0, 64<<10)
	readAt(t, h, 64<<10, 64<<10)
	if want := []int64{0}; !slices.Equal(l.limits, want) {
		t.Fatalf("limits = %v, want %v", l.limits, want)
	}
}

// A file that fits in the head needs no second request, even when the last
// read reports the end of the stream together with its data.
func TestSmallFileNeedsOneOpen(t *testing.T) {
	h, l := newLimitHandle(t, pattern(10<<10))
	for off := int64(0); off < 12<<10; off += 4096 {
		readAt(t, h, off, 4096)
	}
	if len(l.limits) != 1 {
		t.Fatalf("limits = %v, want one open", l.limits)
	}
}

// eagerEOF returns io.EOF together with the last bytes, as readers may.
type eagerEOF struct{ store.Store }

func (e eagerEOF) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	c, err := e.Store.OpenAt(ctx, p, off, n)
	if err != nil {
		return c, err
	}
	b, err := io.ReadAll(c)
	c.ReadCloser = io.NopCloser(&eagerReader{b})
	return c, err
}

type eagerReader struct{ b []byte }

func (r *eagerReader) Read(p []byte) (int, error) {
	n := copy(p, r.b)
	r.b = r.b[n:]
	if len(r.b) == 0 {
		return n, io.EOF
	}
	return n, nil
}

func TestHeadEndingInEagerEOFIsNotTruncation(t *testing.T) {
	data := pattern(100 << 10)
	m := storetest.NewMem()
	m.File("f", data)
	h := newHandle(eagerEOF{m}, "f")
	defer h.Release(context.Background())
	for off := 0; off < 2*store.HeadSize; off += store.HeadSize {
		if got := readAt(t, h, int64(off), store.HeadSize); got != data[off:off+store.HeadSize] {
			t.Fatalf("read at %d is wrong", off)
		}
	}
}
