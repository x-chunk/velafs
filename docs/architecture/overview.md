# Architecture overview

This doc describes the layers of the minimal read-only velafs, the abstractions
between them and how a filesystem call flows to the Vela server.

## Scope

The first milestone is a read-only mount of one Vela server:

- list directories, stat files, read file contents, read symlinks;
- no writes: the filesystem is mounted with `ro`, so the kernel itself answers
  `EROFS` for mkdir, write, unlink, rename and similar calls;
- short-lived caching only: directory listings and the kernel's attribute,
  entry and negative caches live for a few seconds, without invalidation.

Anything beyond that is out of scope for now and tracked in
[../vision.md](../vision.md).

## Layers

```
cmd/velafs            CLI: flags, env, mount lifecycle, signals
      |
internal/fusefs       go-fuse nodes, file handles, errno mapping
      |  depends only on the Store interface
internal/store        Store, Entry, sentinel errors
      ^  implemented by
internal/store/contentcache  file content cache, wraps any Store
internal/store/cache         listing cache, wraps any Store
internal/store/vela          adapter over go.xchunk.org/vela/client
```

At run time the chain is `fusefs -> contentcache -> cache -> vela`.

Dependencies point down. `internal/fusefs` never imports Vela packages, and
`internal/store` never imports go-fuse or Vela packages. The reasoning is in
[ADR 0001](../decisions/0001-store-interface-and-go-fuse.md).

### internal/store

The boundary between the filesystem and the backend.

- `Store` is the read-only backend contract:
  - `Stat(ctx, path) (Entry, error)` returns one entry;
  - `List(ctx, dir) ([]Entry, error)` returns the immediate children of a
    directory, including subdirectories;
  - `OpenAt(ctx, path, off, n) (Content, error)` opens a file's content at byte
    `off`; `n` limits how many bytes are needed, 0 meaning the rest of the
    file. `Content` is the stream plus the version it serves, an opaque
    token such as an HTTP `ETag` (`""` when unknown), and the file's total
    size.
  - `Entry.Digest` identifies a file's content (`"sha256:<hex>"` from Vela,
    `""` when unknown). The Vela adapter reports Vela's own content ETag in
    the same unquoted form, so a version and a digest of the same content
    compare equal.
- `Entry` describes a file, directory or symlink: path, name, kind (`File`,
  `Dir`, `Symlink`), size, modification time, revision and, for a symlink, its
  target (see Symlinks below).
- Sentinel errors: `ErrNotExist`, `ErrPermission`, `ErrUnavailable`. Any other
  error is treated as an I/O error. No Vela error type crosses this boundary.
- Paths are slash-separated and relative to the store root, without a leading
  slash; the root directory is `""`.
- Implementations must be safe for concurrent use: the kernel issues calls in
  parallel.

### internal/store/cache

A `Store` decorator, backed by `go.xchunk.org/cache/v2`, that caches `List`
results per directory for half of `--cache-ttl` (at most 1024 directories).

- `Stat` of a path whose parent has a fresh listing is answered from it: the
  entry, or `ErrNotExist` when the name is missing. Since a directory view
  looks up every entry it lists, this turns one request per entry into one
  per directory, and removes the second request directories needed.
- Without a fresh parent listing, `Stat` of a path seen as a directory before
  lists that directory: one request, which also answers what follows in it.
  Directories of more than 200 entries and all other paths go to the backend.
  See [ADR 0006](../decisions/0006-confirm-directories-by-listing.md).
- Concurrent `List` calls for one directory share a single request. Errors are
  not cached. `OpenAt` passes through.
- There is no invalidation: a change on the server is visible once both the
  listing and the kernel caches expire, within about `--cache-ttl`.

### internal/store/contentcache

A `Store` decorator that serves `OpenAt` from local copies of file content,
keyed by `Entry.Digest`. See [ADR 0004](../decisions/0004-content-cache.md) and,
for how it is filled, [ADR 0005](../decisions/0005-fill-cache-from-reader.md).

- `OpenAt` stats the path, which the listing cache answers, to learn its
  digest. Content is immutable per digest, so a hit is never stale: whether a
  path still holds those bytes is the listing's call, as for metadata.
- Memory tier: files up to 256 KiB, at most 256 of them (64 MiB), for half of
  `--cache-ttl`. Disk tier: `<dir>/blobs/<2 hex>/<64 hex>`, mode 0600 in 0700
  directories, total size bounded by `--content-cache-size`, least recently
  opened blobs evicted first (by mtime, which a hit refreshes).
  The disk tier keeps a running total of blob sizes, scanned at startup,
  and rescans the directory only when a put takes it over the limit or finds
  the file system full. In the latter case it evicts 64 MiB of old blobs and
  retries the write once.
- On a miss the read streams from the backend. For a file up to 64 MiB opened
  at offset 0, a `copier` around that stream copies what the reader consumes
  and publishes it once the listed size has been read, so a full read makes
  one request. One stream per digest copies; others only stream.
- A request for bytes within the first 16 KiB only (a type check) fetches and
  caches just those, in memory, at most 4096 heads for a day. If the reader
  goes on, the cached head completes the copy of its stream. See
  [ADR 0007](../decisions/0007-fetch-file-heads-separately.md).
- If a copied stream is closed early, or the miss is at another offset, the
  file is downloaded in full in the background.
  Concurrent downloads of one digest are shared (`cache/v2` single-flight),
  which also remembers completed ones. At most four run at once; a miss
  beyond that is not filled, and a later open tries again. A download stops
  one byte past the listed size, and is aborted after a minute without
  receiving a byte, so a stalled server cannot hold a slot.
- Copied and downloaded bytes are stored only if their SHA-256 equals the
  digest, so a file that changed meanwhile is discarded and fetched again
  next time. A stream at offset 0 whose size differs from the listing is not
  cached at all.
- A hit reports the version the backend gave when the bytes were filled:
  the digest itself where Vela serves the bytes, R2's or nginx's ETag
  otherwise (remembered in memory for a day). A handle may therefore reopen
  across cache and backend. A blob filled by an earlier run has no recorded
  version and reports the digest; on R2 redirect, a handle opened on such a
  blob fails with `EIO` if the blob is evicted and the read must reopen on
  the backend.
- Cache failures never fail a read: an unusable directory disables the disk
  tier with a log line, a failed fill is logged and retried on a later miss.
  Several mounts may share a directory: blobs are published by rename, and
  temporary files older than an hour are removed at startup.
- Files are still read with direct I/O, so the kernel page cache does not
  keep them between opens; each open of a cached file reads it from the
  memory or disk tier.

### internal/store/vela

The `Store` implementation over `go.xchunk.org/vela/client`, Vela v0.11.0.

- `List` uses a non-recursive `ListAll` with the directory as prefix. `Dirs`
  become `Dir` entries, `Objects` become `File` or `Symlink` entries.
- `Stat` uses `Stat` for objects. Vela has no directory objects, so a path that
  is not an object is checked as a directory prefix with a listing limited to
  one entry. The same fallback applies when the stat is `forbidden`: a key
  limited to `docs/` may list `docs` but not stat it. Directories get a synthetic modification time (the mount time)
  and no revision.
- Expired objects are shown: the authenticated API still serves them.
- `OpenAt` does not use `vela/client`, which has no ranged download in
  v0.11. One function, `downloadRange`, sends `GET` to the content route with
  `Range: bytes=off-` (with an end if limited), the API key and the user agent; it reports the raw
  `ETag` as the version and the total size from `Content-Range`. It handles a
  server that ignores `Range` (200: discard `off` bytes) and an offset past
  the end (416: empty stream). Its HTTP client strips `Authorization` and
  `Referer` on redirects, as `vela/client` does, because Vela may redirect
  content to R2. It is shaped like a future `client.Client` method and should
  move there in mainline Vela.
- Error mapping by Vela error code: `not_found` to `ErrNotExist`;
  `unauthorized` and `forbidden` to `ErrPermission`; `unavailable`,
  `rate_limited` and transport errors to `ErrUnavailable`. An error from a
  redirect target (R2) is always `ErrUnavailable`.

### internal/fusefs

The go-fuse v2 (`fs` package) node tree.

- Directory node (the root is one): `Lookup` via `Store.Stat`, `Readdir` via
  `Store.List`.
- Every node answers `Getattr` with a fresh `Store.Stat`, so attributes
  follow server changes once the kernel's attribute cache expires.
- File node: `Open` returns a streaming handle.
- Symlink node: `Readlink` returns the target as a path relative to the
  symlink's directory, so it resolves inside the mount point.
- Attributes: owner is the user who mounted the filesystem; mode is `0444` for
  files, `0555` for directories and `0777` for symlinks. Vela visibility does
  not affect modes.
- The kernel caches attributes, entries and missing names. `--cache-ttl`
  (default 5 s) is split in half between these kernel caches and the listing
  cache, because the two stack: an answer read from a listing just before it
  expires is cached by the kernel again. A change on the server therefore
  shows up within about `--cache-ttl`. `0` disables all caching.
- All store errors map to errno in one place: `ErrNotExist` to `ENOENT`,
  `ErrPermission` to `EACCES`, `ErrUnavailable` and anything else to `EIO`.

#### Streaming reads

A file handle holds at most one open content stream and its current offset,
guarded by a mutex because the kernel may issue reads concurrently.

- The stream is opened lazily at the first read's offset (`OpenAt`), so
  reading only the end of a file never downloads its start.
- A first read at offset 0 of at most 16 KiB opens only the first 16 KiB; a
  later read past them reopens for the rest of the file. A longer first read,
  as from `cat`, opens the whole file with one request.
- A read at the current offset reads from the stream.
- A read up to 1 MiB ahead discards the gap; a read further ahead, or any read
  behind, closes the stream and reopens it at the requested offset. See
  [ADR 0003](../decisions/0003-range-reads.md) for why this threshold.
- On reopen, the new stream's version must match the first one. Unknown
  versions never match, so a reopen without a version fails safe. On
  mismatch the read fails with `EIO`. A file can change under a handle at any
  time, through an upload or a v0.11 text edit, and splicing two versions
  into one read would silently corrupt data.
- A stream that ends before its announced size, or with a dropped connection,
  fails the read with `EIO`. Reporting it as a short read would make the
  kernel shrink the file and let `cp` succeed with truncated data.

A read blocked on a stalled server is aborted when the kernel interrupts it
(for example Ctrl+C on `cat`), returning `EINTR`, or when the file is closed.
Each stream has its own context for this, because the stream outlives the
read request that opened it.

Files are opened with direct I/O (`FOPEN_DIRECT_IO`). The kernel otherwise
stops reading at the size it has cached, so a file that grew on the server
within the cache TTL would be read silently truncated, and handles opened
across a change could mix versions through the shared page cache. The cost
is no page cache (a re-read downloads again) and no `mmap`, which includes
executing files from the mount: go-fuse 2.12 cannot request
`FUSE_DIRECT_IO_ALLOW_MMAP`.

The mount sets go-fuse's `SyncRead`, so the kernel sends one READ per handle
at a time, in offset order. Otherwise READs of one handle could arrive
concurrently and out of order, and each late one would reopen the stream.

This keeps memory flat and suits sequential readers such as `cat`, `cp` and
media players. Each reopen costs one request and the backend's time to first
byte, so heavy random access is still slow.

#### Symlinks

Vela symlinks refer to a target object by ID; the API reports the target's
current path and state.

- When the target is live, `Readlink` returns the relative path to it.
- Otherwise (trashed, gone, or outside the API key's prefix) the symlink is
  shown as dangling: `Readlink` returns a relative path under the reserved
  first segment `_vela/`, which no Vela object can use, so it never resolves.

### cmd/velafs

- `velafs mount --url <server> <mountpoint>`, built with cobra like the vela
  CLI, so it can later become `vela mount`.
- The API key comes from an environment variable, never from a flag, so it does
  not show up in the process list or shell history.
- Runs in the foreground and unmounts on SIGINT or SIGTERM; after unmounting
  it cancels the content cache's background downloads.

## Request flow

`ls -l /mnt/vela/docs`:

1. The kernel looks up `docs` in the root: `Lookup` calls `Store.Stat("docs")`.
2. `readdir` calls `Store.List("docs")` and returns names and types.
3. Per entry, `Lookup` calls `Store.Stat`, which the cache answers from the
   listing of step 2 without a request; the kernel caches the attributes for
   the TTL. A `getattr` after the TTL calls `Store.Stat` again, which again
   hits the listing while it is fresh.

`cat /mnt/vela/docs/a.txt`: `open` creates a handle; each `read` streams from
`Store.OpenAt("docs/a.txt", 0)`, opened on the first read. The content cache
serves it from memory or disk if it holds the entry's digest; otherwise it
streams from Vela and keeps a copy of what `cat` read for next time.
