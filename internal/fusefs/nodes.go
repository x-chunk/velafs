package fusefs

import (
	"context"
	"path"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"go.xchunk.org/velafs/internal/store"
)

// Fixed permission bits. Vela visibility is not a Unix permission model, so
// it does not affect modes; the mount is read-only anyway.
const (
	fileMode    = 0o444
	dirMode     = 0o555
	symlinkMode = 0o777
)

// danglingPrefix is where dangling symlinks point. Vela reserves the _vela
// first segment, so no object can ever exist there and the link never
// resolves.
const danglingPrefix = "_vela/dangling/"

// fsys is the state shared by all nodes of one mount.
type fsys struct {
	s store.Store
	o Options
}

// node is the common part of every node: the store entry it was looked up
// with, refreshed by Getattr.
type node struct {
	fs.Inode
	fs *fsys

	mu sync.Mutex
	e  store.Entry
}

func (n *node) entry() store.Entry {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.e
}

// Getattr refreshes the entry from the store, so attributes follow server
// changes once the kernel attribute cache expires.
func (n *node) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	e, err := n.fs.s.Stat(ctx, n.entry().Path)
	if err != nil {
		return toErrno(err)
	}
	n.mu.Lock()
	n.e = e
	n.mu.Unlock()
	n.fs.fillAttr(e, &out.Attr)
	return 0
}

type dirNode struct{ node }

type fileNode struct{ node }

type symlinkNode struct{ node }

var (
	_ fs.NodeGetattrer  = (*dirNode)(nil)
	_ fs.NodeLookuper   = (*dirNode)(nil)
	_ fs.NodeReaddirer  = (*dirNode)(nil)
	_ fs.NodeGetattrer  = (*fileNode)(nil)
	_ fs.NodeOpener     = (*fileNode)(nil)
	_ fs.NodeGetattrer  = (*symlinkNode)(nil)
	_ fs.NodeReadlinker = (*symlinkNode)(nil)
)

// typeBits returns the S_IFMT bits for a kind.
func typeBits(k store.Kind) uint32 {
	switch k {
	case store.KindDir:
		return syscall.S_IFDIR
	case store.KindSymlink:
		return syscall.S_IFLNK
	default:
		return syscall.S_IFREG
	}
}

// fillAttr writes the attributes of e into a.
func (f *fsys) fillAttr(e store.Entry, a *fuse.Attr) {
	a.Mode = typeBits(e.Kind)
	switch e.Kind {
	case store.KindDir:
		a.Mode |= dirMode
	case store.KindSymlink:
		a.Mode |= symlinkMode
		// A symlink's size is the length of its target, as on disk.
		a.Size = uint64(len(linkTarget(e.Path, e)))
	default:
		a.Mode |= fileMode
		a.Size = uint64(e.Size) //nolint:gosec // sizes are never negative
	}
	a.Nlink = 1
	a.Owner = fuse.Owner{Uid: f.o.UID, Gid: f.o.GID}
	mtime := e.ModTime
	a.SetTimes(&mtime, &mtime, &mtime)
}

// newNode returns the node type that serves e.
func (f *fsys) newNode(e store.Entry) fs.InodeEmbedder {
	switch e.Kind {
	case store.KindDir:
		return &dirNode{node{fs: f, e: e}}
	case store.KindSymlink:
		return &symlinkNode{node{fs: f, e: e}}
	default:
		return &fileNode{node{fs: f, e: e}}
	}
}

// Lookup implements fs.NodeLookuper.
func (d *dirNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	e, err := d.fs.s.Stat(ctx, store.Join(d.entry().Path, name))
	if err != nil {
		return nil, toErrno(err)
	}
	d.fs.fillAttr(e, &out.Attr)
	return d.NewInode(ctx, d.fs.newNode(e), fs.StableAttr{Mode: typeBits(e.Kind)}), 0
}

// Readdir implements fs.NodeReaddirer.
func (d *dirNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	es, err := d.fs.s.List(ctx, d.entry().Path)
	if err != nil {
		return nil, toErrno(err)
	}
	list := make([]fuse.DirEntry, len(es))
	for i, e := range es {
		list[i] = fuse.DirEntry{Name: e.Name, Mode: typeBits(e.Kind)}
	}
	return fs.NewListDirStream(list), 0
}

// Open implements fs.NodeOpener. The kernel rejects write opens on the
// read-only mount before they reach this method.
//
// Files are opened with direct I/O. Otherwise the kernel stops reading at
// the size it has cached, so a file that grew on the server would be read
// silently truncated, and two handles opened across a change could mix
// versions through the shared page cache. The cost: no page cache, so
// re-reads download again, and mmap (including exec) of files on the mount
// fails, as go-fuse 2.12 cannot request FUSE_DIRECT_IO_ALLOW_MMAP.
func (f *fileNode) Open(context.Context, uint32) (fs.FileHandle, uint32, syscall.Errno) {
	return newHandle(f.fs.s, f.entry().Path), fuse.FOPEN_DIRECT_IO, 0
}

// Readlink implements fs.NodeReadlinker.
func (l *symlinkNode) Readlink(context.Context) ([]byte, syscall.Errno) {
	e := l.entry()
	return []byte(linkTarget(e.Path, e)), 0
}

// linkTarget returns what the symlink at linkPath reads as: the path of its
// target relative to the link's directory, so it resolves inside the mount
// wherever the mount point is. A dangling symlink points under
// danglingPrefix instead.
func linkTarget(linkPath string, e store.Entry) string {
	target := e.Target
	if e.Dangling {
		target = danglingPrefix + linkPath
	}
	rel, err := filepath.Rel("/"+path.Dir("/"+linkPath), "/"+target)
	if err != nil {
		// Both paths are absolute, so Rel cannot fail; keep a usable value.
		return target
	}
	return filepath.ToSlash(rel)
}
