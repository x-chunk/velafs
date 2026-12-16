# 0003. Content streams start at the requested offset

## Status

Accepted

## Context

A file handle reads from one sequential content stream (see the
architecture overview). Until now the stream always started at byte 0:
reading the end of a file, or any backward seek, downloaded the file from
the start again. File managers and image viewers do exactly that: they read
the head to detect the type, then EXIF or an index near the end, then seek
back. With Vela on R2, every request also waits for R2's time to first
byte, typically 100–300 ms and sometimes about a second.

vela/client v0.11 has no ranged download. Vela's content route serves single
`Range` requests in every delivery mode (Vela `docs/storage.md`).

Options considered:

- Keep streams from byte 0. Simple, but sniffing and seeks re-download whole
  files.
- Fixed or doubling windows (`Range: bytes=a-b`), each read fully. Small reads
  stay small, but every window is a new request that pays R2's time to first
  byte again, so a sequential read of a large file slows down.
- One open-ended stream from the requested offset (`Range: bytes=off-`),
  reopened at the new offset on a backward read or a large forward jump.
  Over HTTP/2 an abandoned stream is a cheap stream reset.
- Change vela/client to support ranges. Right for mainline, but velafs must
  not change Vela during the Research Preview.

## Decision

- `Store.Open(ctx, path)` becomes `OpenAt(ctx, path, off)`. `Content`
  carries an opaque `Version` (the raw ETag) and the file's total size; the
  extra `Stat` that supplied a revision behind nginx is gone.
- The handle opens the stream at the first read's offset, discards forward
  gaps up to 1 MiB (about what one reopen's latency is worth), and reopens at
  the requested offset otherwise. Reopens still require an equal, known
  version, else `EIO`.
- The Vela adapter fetches content with its own `downloadRange`, shaped like
  a future `client.Client.DownloadRange`; it is the only hand-built content
  request in velafs and moves into vela/client when velafs lands in mainline.

## Consequences

- Type sniffing and seeks transfer only what is read from that point on,
  and an open costs one request instead of two behind nginx.
- Each reopen still pays the backend's time to first byte; repeated opens of
  the same file still download it again. A content cache is a separate
  decision.
- `downloadRange` duplicates vela/client's auth, redirect and error handling,
  and has no retries; a transient 503 on open becomes `EIO`.
- Without an ETag (a proxy that strips it), versions are unknown and any
  reopen fails with `EIO` rather than risking mixed content.
