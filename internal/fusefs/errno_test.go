package fusefs

import (
	"errors"
	"fmt"
	"syscall"
	"testing"

	"go.xchunk.org/velafs/internal/store"
)

func TestToErrno(t *testing.T) {
	tests := []struct {
		err  error
		want syscall.Errno
	}{
		{nil, 0},
		{fmt.Errorf("%w: x", store.ErrNotExist), syscall.ENOENT},
		{store.ErrPermission, syscall.EACCES},
		{store.ErrUnavailable, syscall.EIO},
		{errors.New("boom"), syscall.EIO},
	}
	for _, tt := range tests {
		if got := toErrno(tt.err); got != tt.want {
			t.Errorf("toErrno(%v) = %v, want %v", tt.err, got, tt.want)
		}
	}
}
