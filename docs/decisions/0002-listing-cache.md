# 0002. Listing cache on go.xchunk.org/cache/v2

## Status

Accepted

## Context

A directory view (ls -l, Thunar) looks up every entry it lists. Without a
cache each lookup is one `Stat` request, two for directories, so the view
cost grew linearly with the number of entries and took seconds on real
servers. ADR 0001 anticipated a cache as a `Store` decorator.

Options considered:

- Kernel caches only, with longer TTLs. Does not remove the per-entry
  requests of the first view.
- Answer lookups from a cached parent listing, on a hand-written map with
  expiry. Works, but reimplements expiry, bounding and load deduplication.
- The same on `go.xchunk.org/cache/v2`, which provides TTL expiry, a size
  bound and single-flight loads (`GetOrSetContext`).
- An own inode tree with invalidation (see [vision](../vision.md)). Needed
  for writes and long-lived caches, too much for this milestone.

## Decision

Add `internal/store/cache`, a `Store` decorator backed by
`go.xchunk.org/cache/v2`, pinned to `v2.0.0-alpha.2`:

- `List` results are cached per directory, at most 1024 directories.
  Concurrent loads of one directory share a request; errors are not cached.
- `Stat` is answered from a fresh parent listing, including `ErrNotExist`
  for missing names. Without one it goes to the backend and does not fetch a
  listing, so path walks stay cheap.
- No invalidation: freshness is bounded by time only.
- One flag, `--cache-ttl` (default 5 s), is the freshness budget. It is split
  in half between the listing cache and the kernel's attribute, entry and
  negative caches, because the two stack. `0` disables all caching; the
  decorator is never built with a non-positive TTL, which cache/v2 treats as
  "never expires".

## Consequences

- A directory view costs one `List` plus cache hits instead of one request
  per entry.
- Server changes show up within about `--cache-ttl`, not immediately.
- cache/v2 is a pre-release: its API may change between alphas, and
  upgrading may need code changes. It becomes a dependency of Vela if velafs
  moves into mainline.
- Expired listings are reclaimed lazily by later writes to the cache, so
  memory after a large walk shrinks only gradually.
- Server change notifications (see [vision](../vision.md)) would allow long
  TTLs with exact invalidation and may supersede the time-only policy.
