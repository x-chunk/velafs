package fusefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"go.xchunk.org/velafs/internal/store"
)

// handle serves reads of one open file from a single sequential content
// stream. A read up to maxSkip ahead of the stream discards the gap; a read
// behind it, or further ahead, reopens the stream at the requested offset.
//
// A first read at the start that fits in store.HeadSize asks only for that
// much, because it is often all a program wants, as when it detects the type
// of a file. If it reads on, the rest of the file is opened.
//
// The kernel may issue reads on one handle concurrently, so all state is
// guarded by mu and reads are served one at a time. The stream's context is
// separate (cmu) so that an interrupt or Release can abort a read that is
// blocked on a stalled server while it holds mu.
type handle struct {
	s    store.Store
	path string

	cmu      sync.Mutex
	cancel   context.CancelFunc // cancels the current stream's context
	released bool

	mu     sync.Mutex
	stream *store.Content // nil until the first read or after a failure
	offset int64          // position of stream
	limit  int64          // where stream may end before the file does; 0: nowhere
	first  *store.Content // version seen by the first open; nil before it
}

// maxSkip is the largest forward gap a read discards from the open stream
// instead of reopening at the new offset. Every reopen pays the backend's
// time to first byte (100 ms or more on R2), which is worth about a
// megabyte of transfer.
const maxSkip = 1 << 20

var (
	_ fs.FileReader   = (*handle)(nil)
	_ fs.FileReleaser = (*handle)(nil)
)

// newHandle returns a handle for the file at path. The content is opened
// lazily on the first read, so an open that is never read costs nothing.
func newHandle(s store.Store, path string) *handle {
	return &handle{s: s, path: path}
}

// Read implements fs.FileReader. When ctx is canceled, which go-fuse does
// when the kernel interrupts the request, a blocked stream read is aborted
// and Read returns EINTR.
func (h *handle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ctx.Err() != nil {
		return nil, syscall.EINTR
	}
	stop := context.AfterFunc(ctx, h.abort)
	res, errno := h.read(dest, off)
	if !stop() {
		// The request was interrupted; whatever the stream returned, it was
		// aborted and is unusable.
		h.closeStream()
		return nil, syscall.EINTR
	}
	return res, errno
}

// read serves one read. Callers hold mu.
func (h *handle) read(dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	end := off + int64(len(dest))
	if h.stream != nil && (off < h.offset || off-h.offset > maxSkip || h.limit > 0 && end > h.limit) {
		h.closeStream()
	}
	if h.stream == nil {
		var n int64
		if off == 0 && end <= store.HeadSize {
			n = store.HeadSize
		}
		if errno := h.open(off, n); errno != 0 {
			return nil, errno
		}
	}
	if size := h.stream.Size; size >= 0 && off >= size {
		// pread at or past the end is legal, and direct I/O does not clamp
		// it to the file size.
		return fuse.ReadResultData(nil), 0
	}
	if off > h.offset {
		n, err := io.CopyN(io.Discard, h.stream, off-h.offset)
		h.offset += n
		if err == io.EOF { //nolint:errorlint // a wrapped EOF is a failure, not the end of the file
			if err := h.checkEOF(); err != nil {
				return nil, h.fail(err)
			}
			return fuse.ReadResultData(nil), 0
		}
		if err != nil {
			return nil, h.fail(err)
		}
	}
	n, err := h.fill(dest)
	if err != nil {
		return nil, h.fail(err)
	}
	return fuse.ReadResultData(dest[:n]), 0
}

// errTruncated reports a stream that ended before its announced size.
var errTruncated = errors.New("content stream ended before its announced size")

// checkEOF returns errTruncated when the stream ended before its announced
// size. Callers hold mu.
func (h *handle) checkEOF() error {
	if size := h.stream.Size; size >= 0 && h.offset != size {
		return fmt.Errorf("%w: got %d of %d bytes", errTruncated, h.offset, size)
	}
	return nil
}

// fill reads into dest until it is full or the stream ends. Only a clean
// io.EOF at the announced size is the end of the file: io.ErrUnexpectedEOF
// from an HTTP body means the connection dropped, and returning it as a
// short read would make the kernel shrink the file and tools like cp
// succeed with truncated data. Callers hold mu.
func (h *handle) fill(dest []byte) (int, error) {
	n := 0
	for n < len(dest) {
		m, err := h.stream.Read(dest[n:])
		n += m
		h.offset += int64(m)
		if err == io.EOF { //nolint:errorlint // a wrapped EOF is a failure, not the end of the file
			if n == len(dest) {
				// A limited stream may end here. If this one was cut short
				// instead, the next read finds out.
				return n, nil
			}
			return n, h.checkEOF()
		}
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// open opens the stream at off, for n bytes or for the rest of the file if n
// is 0, and checks that it serves the same
// version as the first open: splicing two versions of a file into one read
// would silently corrupt data. Callers hold mu.
func (h *handle) open(off, n int64) syscall.Errno {
	// The stream outlives the read request that opens it, so it must not be
	// bound to that request's context; it gets its own, which abort cancels.
	h.cmu.Lock()
	if h.released {
		h.cmu.Unlock()
		return syscall.EBADF
	}
	if h.cancel != nil {
		h.cancel() // release the previous stream's context
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.cmu.Unlock()

	c, err := h.s.OpenAt(ctx, h.path, off, n)
	if err != nil {
		return toErrno(err)
	}
	h.limit = 0
	if n > 0 && (c.Size < 0 || off+n < c.Size) {
		h.limit = off + n
	}
	if c.Size >= 0 && off >= c.Size {
		// An empty stream cannot splice versions, and Vela's 416 for an
		// offset past the end carries no ETag. Neither check nor record it.
		h.stream, h.offset = &c, off
		return 0
	}
	if h.first == nil {
		h.first = &c
	} else if !h.first.SameVersion(c) {
		_ = c.Close()
		log.Printf("velafs: %s changed on the server while open; failing the read", h.path)
		return syscall.EIO
	}
	h.stream, h.offset = &c, off
	return 0
}

// fail drops a broken stream so the next read reopens it, and returns the
// errno for err. Callers hold mu.
func (h *handle) fail(err error) syscall.Errno {
	log.Printf("velafs: read %s: %v", h.path, err)
	h.closeStream()
	return toErrno(err)
}

// closeStream closes the current stream, if any. Callers hold mu.
func (h *handle) closeStream() {
	if h.stream != nil {
		_ = h.stream.Close()
		h.stream = nil
	}
}

// abort cancels the current stream's context, which unblocks a read waiting
// on it. It does not take mu, so it works while a read holds it.
func (h *handle) abort() {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	if h.cancel != nil {
		h.cancel()
	}
}

// Release implements fs.FileReleaser. It aborts a read in progress first so
// that closing a file never waits on a stalled server.
func (h *handle) Release(context.Context) syscall.Errno {
	h.cmu.Lock()
	h.released = true
	h.cmu.Unlock()
	h.abort()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closeStream()
	return 0
}
