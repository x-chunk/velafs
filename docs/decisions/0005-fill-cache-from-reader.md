# 0005. Fill the content cache from the reader's stream

## Status

Accepted

Amends when a fill starts in [ADR 0004](0004-content-cache.md); its other
decisions stand.

## Context

ADR 0004 starts a full background download on every miss. A file read in full
on its first open is therefore downloaded twice, once for the reader and once
for the cache, which doubles traffic and load on Vela or R2 for the most
common kind of read (`cat`, `cp`, viewers).

Options considered:

- Copy the reader's stream into the cache as it is read, and download in the
  background only when the reader stops early.
- Make the background download the only one and serve readers from the
  growing file. Concurrent readers share it too, but every read then depends
  on the local disk and on the limit on concurrent fills, and errors of the
  download must be passed on to each reader.
- Copy the reader's stream and never download the rest. Least traffic, but
  opening a file to detect its type would no longer make the next open fast.

## Decision

- A miss at offset 0 on a file up to 64 MiB copies the bytes the reader
  consumes into a temporary file, or into memory for small files, and hashes
  them. Once the listed size has been read and the digest matches, the content
  is published to the cache.
- Completion is detected by byte count, not by EOF: a file handle does not
  read its stream past the announced size.
- If the stream is closed before that, the usual background download starts
  from the beginning of the file.
- A miss at any other offset starts the background download at once, as
  before.
- A stream whose size differs from the listed one is neither copied nor
  followed by a download: the listing is stale, so its digest cannot match.
- One reader per digest copies. Others only stream from the backend.
- A copy does not count towards the limit of four fills, since it makes no
  request of its own.
- A failed write or a digest mismatch drops the copy and never fails the read.

## Consequences

- Reading a file in full on its first open downloads it once.
- A reader that stops early costs what it read on top of the full download.
- The cache is filled when the reader finishes or closes, not soon after the
  open, so a slow reader delays it.
- Hashing and local writes happen inside the reader's `read` calls.
