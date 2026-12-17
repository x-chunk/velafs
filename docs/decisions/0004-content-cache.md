# 0004. Cache file content by SHA-256 digest

## Status

Accepted

## Context

With range reads (ADR 0003), each open of a file still waits for the
backend's time to first byte: 100–300 ms on R2, sometimes about a second.
File managers open the same file several times in a row (type detection,
thumbnail, viewer), and files are read with direct I/O, so nothing survives
between opens. Vela lists every file with its SHA-256, and the listing cache
already holds those listings.

Options considered:

- Cache content by path with a TTL. Simple, but a path's content can change,
  so it can serve stale bytes, and the TTL would have to be short.
- Revalidate a path cache on every open with an ETag. Never stale, but still
  one request per open, which is exactly the latency to remove.
- A sparse cache of fixed-size chunks. Caches only what was read and handles
  large files, but needs a chunk map, partial files and more failure modes.
- Cache whole files keyed by SHA-256, filled in the background on the first
  open.

## Decision

- A `store.Store` decorator, `internal/store/contentcache`, takes the digest
  from the entry (`Entry.Digest`, `"sha256:<hex>"`) and serves `OpenAt` from
  memory (files up to 256 KiB, 64 MiB in total, for half of `--cache-ttl`)
  or from disk (`--content-cache-dir`, default the user cache directory plus
  `velafs`, limited by `--content-cache-size`, default 1 GiB, least recently
  used evicted first).
- On a miss it streams from the backend and downloads files up to 64 MiB in
  full in the background, once per digest however many opens miss, at most
  four downloads at a time (a miss beyond that is not filled). A download
  stops one byte past the listed size, and its bytes are stored only if they
  hash to the digest.
- The cache is on by default; `--content-cache-size 0` turns it off.
- Vela's `"sha256:<hex>"` ETag is unquoted to the digest form, so a stream
  from the cache and one from Vela report the same version. Where the backend
  reports another version (R2 redirect, nginx accel), a fill records it once
  the bytes are verified and hits report it instead.

## Consequences

- A second open of a file up to 64 MiB makes no request while its listing is
  fresh. Freshness stays the listing's: a changed file is seen once the
  listing expires, as for metadata, and cached bytes are never stale.
- Opening a file only to sniff its type downloads all of it if it is at most
  64 MiB: more traffic for fewer round trips. Reading a file in full on its
  first open downloads it twice, once for the read and once for the fill.
- Copies of private files live on disk, mode 0600 in 0700 directories.
- Files without a digest (none today in Vela) are never cached. Files over
  64 MiB are never cached.
- Files are still read with direct I/O, so each open reads the local copy
  again and `mmap` still fails; using the page cache for hits is left to
  `docs/vision.md`.
