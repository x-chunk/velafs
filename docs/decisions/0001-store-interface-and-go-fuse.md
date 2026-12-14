# 0001. Store interface between FUSE and Vela, built on go-fuse v2

## Status

Accepted

## Context

velafs is a Research Preview meant to land in mainline Vela later. The first
milestone is a read-only mount, but caching and writes are likely next. Three
shapes were considered:

1. FUSE nodes call `go.xchunk.org/vela/client` directly. Least code, but nothing
   is testable without a live server, and caching or writes would be woven into
   FUSE code.
2. FUSE nodes depend on a small `Store` interface; an adapter implements it over
   the Vela client.
3. Option 2 plus an in-memory inode tree with invalidation. Pays off only with
   writes or heavy caching.

For the FUSE library, `github.com/hanwen/go-fuse/v2` and `bazil.org/fuse` were
considered.

## Decision

Use option 2. `internal/store` defines `Store` (`Stat`, `List`, `Open`),
`Entry` and sentinel errors; `internal/store/vela` adapts the Vela client;
`internal/fusefs` depends only on `Store`.

Use `github.com/hanwen/go-fuse/v2` with its `fs` node API: it is actively
maintained, supports FUSE3 and offers kernel attribute and entry caching.

## Consequences

- FUSE code is tested against a fake `Store` without a server.
- A cache can wrap any `Store` as a decorator without touching FUSE code.
- Moving into Vela only replaces the adapter's imports.
- Vela error codes and DTOs must be mapped in the adapter, which is extra code.
- Writes will need to extend `Store`; option 3 may become necessary then.
- Linux needs FUSE3 (`fusermount3`) installed.
