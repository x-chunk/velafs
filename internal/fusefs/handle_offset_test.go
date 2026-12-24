package fusefs

import (
	"context"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/storetest"
)

// offsetStore records the offset of every OpenAt and can hide versions.
type offsetStore struct {
	store.Store
	mu          sync.Mutex
	offs        []int64
	hideVersion bool
	// hideVersionAtEOF mimics Vela's 416 for an offset at or past the end,
	// which carries no ETag.
	hideVersionAtEOF bool
}

func (o *offsetStore) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	o.mu.Lock()
	o.offs = append(o.offs, off)
	o.mu.Unlock()
	c, err := o.Store.OpenAt(ctx, p, off, n)
	if o.hideVersion || (o.hideVersionAtEOF && off >= c.Size) {
		c.Version = ""
	}
	return c, err
}

func (o *offsetStore) opens() []int64 {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.offs)
}

func newOffsetHandle(t *testing.T, content string) (*handle, *offsetStore) {
	t.Helper()
	m := storetest.NewMem()
	m.File("f", content)
	os := &offsetStore{Store: m}
	h := newHandle(os, "f")
	t.Cleanup(func() { h.Release(context.Background()) })
	return h, os
}

func TestHandleFirstReadAtOffset(t *testing.T) {
	h, os := newOffsetHandle(t, "0123456789")
	if got := readAt(t, h, 6, 3); got != "678" {
		t.Errorf("read at 6 = %q, want 678", got)
	}
	if got := os.opens(); !slices.Equal(got, []int64{6}) {
		t.Errorf("opens = %v, want [6]", got)
	}
}

func TestHandleBackwardReopensAtOffset(t *testing.T) {
	h, os := newOffsetHandle(t, "0123456789")
	readAt(t, h, 6, 3)
	if got := readAt(t, h, 1, 3); got != "123" {
		t.Errorf("read at 1 = %q, want 123", got)
	}
	if got := os.opens(); !slices.Equal(got, []int64{6, 1}) {
		t.Errorf("opens = %v, want [6 1]", got)
	}
}

// pattern returns n bytes whose value at i is derived from i, so any
// misplaced read is visible.
func pattern(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteByte(byte('a' + i%26))
	}
	return b.String()
}

func TestHandleSmallGapSkips(t *testing.T) {
	data := pattern(2 << 20)
	h, os := newOffsetHandle(t, data)
	readAt(t, h, 0, store.HeadSize+1) // a shorter read would open only the head
	if got := readAt(t, h, 100<<10, 4); got != data[100<<10:100<<10+4] {
		t.Errorf("read at 100 KiB = %q", got)
	}
	if got := os.opens(); !slices.Equal(got, []int64{0}) {
		t.Errorf("opens = %v, want [0]", got)
	}
}

func TestHandleLargeJumpReopens(t *testing.T) {
	data := pattern(2 << 20)
	h, os := newOffsetHandle(t, data)
	readAt(t, h, 0, 3)
	off := int64(3 << 19) // 1.5 MiB
	if got := readAt(t, h, off, 4); got != data[off:off+4] {
		t.Errorf("read at 1.5 MiB = %q, want %q", got, data[off:off+4])
	}
	if got := os.opens(); !slices.Equal(got, []int64{0, off}) {
		t.Errorf("opens = %v, want [0 %d]", got, off)
	}
}

func TestHandleUnknownVersionFailsOnReopen(t *testing.T) {
	h, os := newOffsetHandle(t, "0123456789")
	os.hideVersion = true
	readAt(t, h, 6, 3)
	if _, errno := tryRead(h, 1, 3); errno != syscall.EIO {
		t.Fatalf("reopen without a version errno = %v, want EIO", errno)
	}
}

func TestHandleReadPastEnd(t *testing.T) {
	h, _ := newOffsetHandle(t, "0123456789")
	got, errno := tryRead(h, 10, 4)
	if errno != 0 || got != "" {
		t.Fatalf("read at EOF = %q, errno %v; want empty, 0", got, errno)
	}
}

func TestHandleReadFarPastEnd(t *testing.T) {
	// Direct I/O does not clamp reads to the file size; pread past the end
	// is legal and must read nothing.
	h, _ := newOffsetHandle(t, "0123456789")
	got, errno := tryRead(h, 20, 4)
	if errno != 0 || got != "" {
		t.Fatalf("fresh read at 20 of 10 bytes = %q, errno %v; want empty, 0", got, errno)
	}
}

func TestHandleJumpToEOFWithoutVersion(t *testing.T) {
	data := pattern(2 << 20)
	h, os := newOffsetHandle(t, data)
	os.hideVersionAtEOF = true
	readAt(t, h, 0, 3)
	got, errno := tryRead(h, int64(len(data)), 4)
	if errno != 0 || got != "" {
		t.Fatalf("read at EOF after a large jump = %q, errno %v; want empty, 0", got, errno)
	}
}

func TestHandleFirstReadAtEOFDoesNotPoison(t *testing.T) {
	h, os := newOffsetHandle(t, "0123456789")
	os.hideVersionAtEOF = true
	if got, errno := tryRead(h, 10, 4); errno != 0 || got != "" {
		t.Fatalf("first read at EOF = %q, errno %v; want empty, 0", got, errno)
	}
	if got := readAt(t, h, 0, 3); got != "012" {
		t.Fatalf("read at 0 after EOF read = %q, want 012", got)
	}
}
