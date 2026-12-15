package fusefs

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"go.xchunk.org/velafs/internal/store"
)

// faultStore serves one file whose stream is produced by newStream, and
// counts opens.
type faultStore struct {
	size      int64
	newStream func(ctx context.Context) io.Reader
	opens     atomic.Int32
}

func (f *faultStore) Stat(context.Context, string) (store.Entry, error) {
	return store.Entry{Path: "f", Name: "f", Kind: store.KindFile, Size: f.size}, nil
}

func (f *faultStore) List(context.Context, string) ([]store.Entry, error) {
	return []store.Entry{{Path: "f", Name: "f", Kind: store.KindFile, Size: f.size}}, nil
}

func (f *faultStore) Open(ctx context.Context, _ string) (store.Content, error) {
	f.opens.Add(1)
	return store.Content{ReadCloser: io.NopCloser(f.newStream(ctx)), SHA256: "v", Size: f.size}, nil
}

// cutReader returns its data, then io.ErrUnexpectedEOF, like an HTTP body
// whose connection dropped before Content-Length bytes arrived.
type cutReader struct{ r io.Reader }

func (c cutReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if err == io.EOF {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

func TestHandleTruncatedStreamIsEIO(t *testing.T) {
	s := &faultStore{size: 10, newStream: func(context.Context) io.Reader {
		return cutReader{strings.NewReader("01234")}
	}}
	h := newHandle(s, "f")
	defer h.Release(context.Background())
	if _, errno := tryRead(h, 0, 10); errno != syscall.EIO {
		t.Fatalf("read of a cut stream errno = %v, want EIO", errno)
	}
}

func TestHandleShortStreamIsEIO(t *testing.T) {
	// A clean EOF before the announced size is a truncation too.
	s := &faultStore{size: 10, newStream: func(context.Context) io.Reader {
		return strings.NewReader("01234")
	}}
	h := newHandle(s, "f")
	defer h.Release(context.Background())
	if _, errno := tryRead(h, 0, 10); errno != syscall.EIO {
		t.Fatalf("read of a short stream errno = %v, want EIO", errno)
	}
}
