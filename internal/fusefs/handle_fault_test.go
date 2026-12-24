package fusefs

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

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

func (f *faultStore) OpenAt(ctx context.Context, _ string, off, n int64) (store.Content, error) {
	f.opens.Add(1)
	r := f.newStream(ctx)
	if off > 0 {
		io.CopyN(io.Discard, r, off)
	}
	return store.Content{ReadCloser: io.NopCloser(r), Version: "v", Size: f.size}, nil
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

// stallReader blocks until ctx is done, like the body of a server that
// stopped sending.
type stallReader struct{ ctx context.Context }

func (s stallReader) Read([]byte) (int, error) {
	<-s.ctx.Done()
	return 0, s.ctx.Err()
}

func stallStore() *faultStore {
	return &faultStore{size: 10, newStream: func(ctx context.Context) io.Reader { return stallReader{ctx} }}
}

// readAsync starts a read and returns a channel with its errno.
func readAsync(ctx context.Context, h *handle) <-chan syscall.Errno {
	ch := make(chan syscall.Errno, 1)
	go func() {
		_, errno := h.Read(ctx, make([]byte, 4), 0)
		ch <- errno
	}()
	return ch
}

func TestHandleInterruptAbortsStalledRead(t *testing.T) {
	h := newHandle(stallStore(), "f")
	defer h.Release(context.Background())
	ctx, cancel := context.WithCancel(context.Background())
	ch := readAsync(ctx, h)
	time.Sleep(20 * time.Millisecond)
	cancel() // the kernel interrupts the request, e.g. Ctrl+C on cat
	select {
	case errno := <-ch:
		if errno != syscall.EINTR {
			t.Fatalf("interrupted read errno = %v, want EINTR", errno)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("interrupted read still blocked")
	}
}

func TestHandleReleaseAbortsStalledRead(t *testing.T) {
	h := newHandle(stallStore(), "f")
	ch := readAsync(context.Background(), h)
	time.Sleep(20 * time.Millisecond)
	released := make(chan struct{})
	go func() {
		h.Release(context.Background())
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("Release blocked behind a stalled read")
	}
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("read still blocked after Release")
	}
}
