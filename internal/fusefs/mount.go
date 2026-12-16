package fusefs

import (
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"

	"go.xchunk.org/velafs/internal/store"
)

// Options configures a mount.
type Options struct {
	// UID and GID own every file, usually the mounting user's.
	UID, GID uint32
	// Debug logs every FUSE request and reply.
	Debug bool
	// CacheTTL is how long the kernel caches attributes, directory entries
	// and missing names. There is no invalidation, so a change on the
	// server becomes visible after this delay plus however long the store
	// itself caches. Zero disables kernel caching.
	CacheTTL time.Duration
}

// Mount mounts s read-only at dir and starts serving it. The caller must
// call Unmount on the returned server, and may call Wait to block until the
// filesystem is unmounted, including by fusermount3 -u.
//
// It returns an error when the mount itself fails, for example because dir
// does not exist or FUSE is not available.
func Mount(dir string, s store.Store, o Options) (*fuse.Server, error) {
	f := &fsys{s: s, o: o}
	root := &dirNode{node{fs: f, e: store.Entry{Kind: store.KindDir}}}
	ttl := o.CacheTTL
	return fs.Mount(dir, root, &fs.Options{
		MountOptions: fuse.MountOptions{
			// The kernel itself answers EROFS for every write.
			Options: []string{"ro"},
			FsName:  "velafs",
			Name:    "velafs",
			Debug:   o.Debug,
			// Without this the kernel issues readahead READs concurrently
			// and go-fuse serves them out of order. The streaming handle
			// would treat each late one as a backward seek and reopen the
			// stream from the start, which is quadratic on large files.
			SyncRead: true,
		},
		EntryTimeout:    &ttl,
		AttrTimeout:     &ttl,
		NegativeTimeout: &ttl,
		UID:             o.UID,
		GID:             o.GID,
	})
}
