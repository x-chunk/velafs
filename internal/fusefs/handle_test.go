package fusefs

import (
	"context"
	"syscall"
	"testing"

	"go.xchunk.org/velafs/internal/store/storetest"
)

// readAt reads n bytes at off through h and fails the test on an errno.
func readAt(t *testing.T, h *handle, off int64, n int) string {
	t.Helper()
	got, errno := tryRead(h, off, n)
	if errno != 0 {
		t.Fatalf("Read(off=%d, n=%d) errno = %v", off, n, errno)
	}
	return got
}

func tryRead(h *handle, off int64, n int) (string, syscall.Errno) {
	buf := make([]byte, n)
	res, errno := h.Read(context.Background(), buf, off)
	if errno != 0 {
		return "", errno
	}
	b, _ := res.Bytes(buf)
	return string(b), 0
}

func newTestHandle(t *testing.T, content string) (*handle, *storetest.Mem) {
	t.Helper()
	m := storetest.NewMem()
	m.File("f", content)
	h := newHandle(m, "f")
	t.Cleanup(func() { h.Release(context.Background()) })
	return h, m
}

func TestHandleSequentialAndSkip(t *testing.T) {
	h, _ := newTestHandle(t, "0123456789")
	if got := readAt(t, h, 0, 3); got != "012" {
		t.Errorf("read at 0 = %q, want 012", got)
	}
	if got := readAt(t, h, 6, 3); got != "678" {
		t.Errorf("read at 6 = %q, want 678", got)
	}
	if got := readAt(t, h, 8, 5); got != "89" {
		t.Errorf("read at 8 = %q, want 89", got)
	}
}

func TestHandleBackwardReopen(t *testing.T) {
	h, _ := newTestHandle(t, "0123456789")
	readAt(t, h, 6, 3)
	if got := readAt(t, h, 1, 3); got != "123" {
		t.Errorf("read at 1 after 6 = %q, want 123", got)
	}
}

func TestHandleBackwardAfterChange(t *testing.T) {
	h, m := newTestHandle(t, "0123456789")
	readAt(t, h, 6, 3)
	m.File("f", "abcdefghij")
	if _, errno := tryRead(h, 1, 3); errno != syscall.EIO {
		t.Fatalf("read after server-side change errno = %v, want EIO", errno)
	}
}

func TestHandleOpenError(t *testing.T) {
	h := newHandle(storetest.NewMem(), "missing")
	if _, errno := tryRead(h, 0, 1); errno != syscall.ENOENT {
		t.Fatalf("read of missing file errno = %v, want ENOENT", errno)
	}
}
