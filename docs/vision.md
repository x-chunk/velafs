# Vision

This doc collects likely next steps for velafs beyond the read-only milestone.
None of it is committed work; each item needs its own design before it is
built.

## Own inode tree

An in-memory tree of nodes with explicit invalidation, instead of relying only
on kernel TTLs. It gives stable inode numbers, lets lookups be answered from a
parent's listing instead of a `Stat` per name, and is the natural place to
track local changes once writes exist.

## Metadata and content caching

- Cache `Stat` and `List` results longer than the kernel TTL, with
  invalidation by revision. Likely built on `go.xchunk.org/cache/v2` as a
  decorator around `Store`.
- Cache file contents on local disk keyed by SHA-256, which Vela already
  reports, so unchanged files are never downloaded twice.
- Ranged reads: Vela serves `Range` requests, so random access does not have
  to reopen streams from the start.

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

## Integration

- Reuse vela CLI profiles for server URL and key, once the config loader is
  importable outside vela.
- Land in mainline Vela as `vela mount`.
- Support `mount -t fuse.velafs` and `/etc/fstab` through a mount helper.
