# velafs on different Vela deployments

This folder describes how velafs behaves with each way a Vela server can be
deployed: who serves file bytes, what velafs sees as the content version, and
what that means for latency and failures.

Facts about Vela come from Vela v0.11's `docs/storage.md` and
`docs/configuration.md`; facts about velafs come from its code, mainly
`internal/store/vela` (`downloadRange`) and `internal/fusefs` (the read
handle).

## Delivery modes

| Mode | Selected by | Bytes served by | Version velafs sees | Typical time to first byte |
| --- | --- | --- | --- | --- |
| [FS direct](fs-direct.md) | `VELA_STORAGE=fs`, `VELA_ACCEL_PREFIX` empty (defaults) | velad from local disk | Vela's `"sha256:..."` ETag | low |
| [FS accel](fs-accel.md) | `VELA_STORAGE=fs`, `VELA_ACCEL_PREFIX` set | nginx from local disk | Vela's ETag if nginx re-emits it, else nginx's own | low |
| [R2 proxy](r2-proxy.md) | `VELA_STORAGE=r2`, `VELA_R2_DELIVERY=proxy` (default for R2) | velad, streaming from R2 | Vela's `"sha256:..."` ETag | R2 latency, often 100–300 ms |
| [R2 redirect](r2-redirect.md) | `VELA_STORAGE=r2`, `VELA_R2_DELIVERY=redirect` | R2, after a redirect | R2's ETag (not SHA-256) | velad round trip plus R2 latency |

Metadata (`List`, `Stat`) always goes through velad and the Vela API, in every
mode; only content delivery differs. The HTTP path in front of velad (HTTP/2
or HTTP/1.1, proxies, timeouts) matters in every mode: see
[proxies-and-http.md](proxies-and-http.md).

## What is the same everywhere

- velafs asks for content with `Range: bytes=off-` (none at offset 0). All
  modes serve single ranges; a server that ignores the range is handled by
  discarding bytes. A read at or past the end is empty; the `416` Vela sends
  for it carries no `ETag`, so velafs skips the version check for an empty
  stream (it cannot mix versions) and does not take it as the handle's first
  version.
- velafs unquotes Vela's own `"sha256:<hex>"` ETag to `sha256:<hex>`, the
  form of the digest in listings; other ETags are compared as sent.
- A reopened stream must report the same version as the first one, else the
  read fails with `EIO`. A missing ETag makes every reopen fail with `EIO`.
- Each open and each reopen that misses the content cache is one content
  request and pays the time to first byte of the mode. A file up to 64 MiB
  is downloaded in full after its first open, so later opens are served
  locally while the file's digest is unchanged. A file without a SHA-256 in
  its listing is never cached.

## Finding out which mode a server uses

From the server's environment: `VELA_STORAGE`, `VELA_ACCEL_PREFIX` and
`VELA_R2_DELIVERY` (for example in the env file passed to `docker run`).

From a client, without access to the server:

```sh
curl -s -o /dev/null -D - -r 0-0 -H "Authorization: Bearer $VELA_KEY" \
  "$VELA_URL/api/v1/content/<some/file>"
```

This sends a `GET` for one byte and prints the response headers. Do not use
`curl -I`: Vela answers `HEAD` with `200` and its ETag before it decides to
redirect, so an R2 redirect server would look like a proxy one.

- `302` with a `Location` on the S3/R2 origin: R2 redirect.
- `206` (or `200`) with `ETag: "sha256:..."`: FS direct, R2 proxy, or FS accel with the
  supplied nginx locations. Response time tells R2 (slower) from disk.
