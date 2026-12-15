// Package fusefs exposes a store.Store as a read-only FUSE filesystem built
// on go-fuse v2. It depends only on the store contract, never on a backend.
package fusefs

import (
	"errors"
	"syscall"

	"go.xchunk.org/velafs/internal/store"
)

// toErrno maps a store error to the errno returned to the kernel. This is
// the only place that does so, to keep the mapping consistent.
func toErrno(err error) syscall.Errno {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, store.ErrNotExist):
		return syscall.ENOENT
	case errors.Is(err, store.ErrPermission):
		return syscall.EACCES
	default:
		return syscall.EIO
	}
}
