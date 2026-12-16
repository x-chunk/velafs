# Vision

This doc collects likely next steps for velafs beyond the read-only milestone.
None of it is committed work; each item needs its own design before it is
built.

## Own inode tree

An in-memory tree of nodes with explicit invalidation, instead of relying only
on kernel TTLs. It gives stable inode numbers and is the natural place to
track local changes once writes exist.

## Metadata and content caching

- Keep the listing cache (`internal/store/cache`) for minutes instead of
  seconds, with invalidation by revision or by server change notifications
  (see below).
- Serve content cache hits through the kernel page cache instead of direct
  I/O, for example with `FOPEN_KEEP_CACHE` when the digest is unchanged, so
  re-reads and `mmap` of cached files work.
- A sparse, chunked content cache, so large files such as videos are cached
  for the parts that are read.

## Writes

- Write caching: buffer writes in a local temporary file and upload the whole
  object on flush or release, with `If-Match` on the revision to detect
  concurrent changes.
- Create, overwrite, unlink (to Vela's trash) and rename.
- `mkdir`: Vela has no empty directories. Return `ENOTSUP` with a logged
  reason, or keep directories virtual in memory until the first file is
  written into them.
- Symlink creation through `symlink(2)`.

## Vela metadata

Expose visibility, tags, title and description as extended attributes, for
example `user.vela.visibility`.

## Change notifications (in mainline Vela)

Once velafs is part of mainline Vela, the server can tell clients what
changed, so velafs no longer has to poll with short TTLs.

Proposed shape: keep the REST API for metadata and content, and add one
event stream endpoint, for example `GET /api/v1/events?prefix=...` over SSE
or WebSocket, that reports created, changed, moved and trashed paths under a
prefix. velafs keeps caches for minutes and drops exactly what changed,
including the kernel's caches through go-fuse (`NotifyEntry`,
`NotifyContent`). A batch `stat` endpoint may come with it. Every Vela
client (CLI, web) can use the same stream.

Why the alternatives are worse:

- **A custom binary protocol over a long-lived WebSocket.** The latency
  comes from the number of round trips, not from JSON size or parsing, and a
  binary encoding does not reduce round trips. It would mean writing and
  maintaining framing, multiplexing, versioning, backpressure, reconnects
  and authentication: in effect, reimplementing HTTP/2. One connection is
  already available: Go's client negotiates HTTP/2 over TLS and multiplexes
  all requests on it.
- **gRPC.** Mature streams, deadlines and code generation, but it needs
  HTTP/2 end to end (nginx `grpc_pass`, Cloudflare's own conditions) and the
  protobuf toolchain, which complicates Vela's simple deployment. It would
  also be a second API next to REST for other clients to track.
- **Content over either channel.** Vela delivers content through nginx
  accel and R2/S3; streaming bytes inside WebSocket or gRPC frames would
  force them through `velad` and lose that offload. Content stays on HTTP,
  with Range requests.

A binary protocol or gRPC is worth revisiting only if measurements show,
after caching and notifications, that JSON encoding or response size is the
bottleneck.

## Integration

- Reuse vela CLI profiles for server URL and key, once the config loader is
  importable outside vela.
- Land in mainline Vela as `vela mount`.
- Support `mount -t fuse.velafs` and `/etc/fstab` through a mount helper.
