// Package store defines the read-only backend contract that the FUSE layer
// is built on. It deliberately imports neither go-fuse nor Vela, so the
// filesystem can be tested against a fake and backends can be swapped or
// wrapped (for example by a cache) without touching FUSE code.
package store

import (
	"context"
	"errors"
	"io"
	"time"
)

// Kind tells files, directories and symlinks apart.
type Kind uint8

// Entry kinds.
const (
	// KindFile is a regular file with content.
	KindFile Kind = iota + 1
	// KindDir is a directory. Backends may synthesize directories from path
	// prefixes, so a directory need not exist as an object of its own.
	KindDir
	// KindSymlink is a symbolic link to another entry of the same store.
	KindSymlink
)

// Entry describes one file, directory or symlink.
type Entry struct {
	// Path is slash-separated and relative to the store root, without a
	// leading slash. The root is "".
	Path string
	// Name is the last segment of Path; "" for the root.
	Name string
	Kind Kind
	// Size is the content length in bytes; zero for directories and
	// symlinks.
	Size int64
	// ModTime is the last modification time. Backends without directory
	// metadata report a synthetic time for directories.
	ModTime time.Time
	// Revision increases whenever the entry's content or metadata changes;
	// zero when the backend does not track it.
	Revision int64
	// Target is the store path a live symlink refers to; "" otherwise.
	Target string
	// Dangling is true for a symlink whose target is not reachable: trashed,
	// gone, or not visible to the caller. Target is "" then.
	Dangling bool
}

// Content is an open file content stream together with the version it
// serves. The caller owns it and must close it.
type Content struct {
	io.ReadCloser
	// SHA256 is the hex digest of the content, or "" when the backend cannot
	// report it for this stream.
	SHA256 string
	// Size is the content length in bytes, or -1 when unknown.
	Size int64
	// Revision is the entry revision the stream belongs to, or zero when the
	// backend reports a digest instead or cannot tell.
	Revision int64
}

// SameVersion reports whether c and o serve the same content version. It
// compares digests when both are known, then revisions, then sizes. A size
// comparison misses a change that keeps the size, and unknown sizes never
// match, so callers fail safe when nothing better is available.
func (c Content) SameVersion(o Content) bool {
	switch {
	case c.SHA256 != "" && o.SHA256 != "":
		return c.SHA256 == o.SHA256
	case c.Revision != 0 && o.Revision != 0:
		return c.Revision == o.Revision && c.Size == o.Size
	case c.Size < 0 || o.Size < 0:
		return false
	default:
		return c.Size == o.Size
	}
}

// Store is a read-only view of a backend. Implementations must be safe for
// concurrent use: the kernel issues filesystem calls in parallel.
//
// Errors that callers branch on wrap ErrNotExist, ErrPermission or
// ErrUnavailable; any other error is an unclassified I/O failure.
type Store interface {
	// Stat returns the entry at path. The root "" is always a directory.
	Stat(ctx context.Context, path string) (Entry, error)
	// List returns the immediate children of the directory at dir, including
	// subdirectories, sorted by name.
	List(ctx context.Context, dir string) ([]Entry, error)
	// Open opens the content of the file at path from its first byte.
	Open(ctx context.Context, path string) (Content, error)
}

// Sentinel errors returned (wrapped) by Store implementations.
var (
	// ErrNotExist means the path does not exist or cannot exist.
	ErrNotExist = errors.New("store: not found")
	// ErrPermission means the credentials do not allow the operation.
	ErrPermission = errors.New("store: permission denied")
	// ErrUnavailable means the backend could not be reached or asked the
	// caller to back off; retrying later may succeed.
	ErrUnavailable = errors.New("store: unavailable")
)

// Join returns the store path of the child name in directory dir.
func Join(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}
