package fusefs

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"go.xchunk.org/velafs/internal/store"
	"go.xchunk.org/velafs/internal/store/storetest"
)

// countingStore counts content opens of the wrapped store.
type countingStore struct {
	store.Store
	opens atomic.Int32
}

func (c *countingStore) OpenAt(ctx context.Context, p string, off, n int64) (store.Content, error) {
	c.opens.Add(1)
	return c.Store.OpenAt(ctx, p, off, n)
}

func TestSequentialReadOpensStreamOnce(t *testing.T) {
	// Kernel readahead splits a large read into several READ requests. If
	// they reach the handle out of order, each one behind the stream
	// reopens it from the start, which is quadratic on large files.
	data := bytes.Repeat([]byte("0123456789abcdef"), 2<<20) // 32 MiB
	m := storetest.NewMem()
	m.File("big", string(data))
	cs := &countingStore{Store: m}
	mnt := mountMem(t, cs)

	for range 10 {
		got, err := os.ReadFile(filepath.Join(mnt, "big"))
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("ReadFile: %d bytes, %v; want %d identical bytes", len(got), err, len(data))
		}
	}
	if n := cs.opens.Load(); n > 10 {
		t.Fatalf("10 sequential reads opened the stream %d times, want at most 10", n)
	}
}
