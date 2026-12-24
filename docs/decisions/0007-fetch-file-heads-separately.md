# 0007. Fetch and cache the start of a file separately

## Status

Accepted

Amends when a whole file is downloaded in
[ADR 0005](0005-fill-cache-from-reader.md) and [ADR 0004](0004-content-cache.md);
their other decisions stand.

## Context

File managers detect a file's type from its extension, and read its first
bytes when the extension is ambiguous. With shared-mime-info 2.5 that includes
every `.png` (PNG or APNG), and also `.md`, `.json`, `.html`, `.ts` and `.ogg`.

Such a read closes the file after a few KiB, and velafs then downloaded all of
it for the cache. Opening a directory with 7 MB of PNG files in Thunar kept a
10 Mbit/s link busy for several seconds, and every listing and read had to
share it.

Options considered:

- Do not download the rest after a short read. Simple, but each visit to the
  directory asks the server for every file's first bytes again.
- Download at low priority or after a delay. Still transfers whole files that
  nobody opened.
- Fetch the first bytes with a limited request and cache them on their own.

## Decision

- `Store.OpenAt` takes a limit, sent to Vela as a closed `Range`. Without one
  the server keeps sending until it learns that the stream was closed.
- A file handle whose first read is at offset 0 and at most 16 KiB
  (`store.HeadSize`) asks for 16 KiB. If the reader goes on, the handle opens
  the rest. A longer first read opens the whole file at once, as before.
- The content cache keeps these heads in memory by digest, at most 4096
  (64 MiB), also for files too large to be cached whole. A file of up to
  16 KiB is cached as a whole file instead.
- A head is cached only if the backend's version proves that it belongs to
  the digest: it equals the digest, or a verified download recorded it.
- When the reader goes on after a cached head, the head completes the copy of
  the reader's stream, so the file still enters the cache without a second
  download.

## Consequences

- Viewing a directory downloads at most 16 KiB of each file whose type is
  ambiguous, and nothing on the next visits.
- A file is no longer in the cache just because its directory was viewed, so
  opening it for the first time waits for the download.
- A program that reads in small pieces from the start makes one more request
  than before on a file over 16 KiB.
- On R2 redirect and nginx accel the version is not the digest, so heads of
  files over 16 KiB that were never downloaded are fetched on each view.
- Heads do not survive a restart.
