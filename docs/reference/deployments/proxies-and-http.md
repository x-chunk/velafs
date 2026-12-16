# Proxies and HTTP

This doc covers the HTTP path between velafs and velad that applies to every
delivery mode: protocol version, connection reuse, timeouts, retries and
rate limiting.

## HTTP/2 or HTTP/1.1

velafs uses Go's HTTP client, which negotiates HTTP/2 over TLS when the
server offers it, for example an nginx `server` block with
`listen 443 ssl http2`.

- **HTTP/2:** all requests share one connection. When velafs abandons a
  stream (a reader closes a file early, or a backward read reopens at another
  offset), only that stream is reset; the connection stays.
- **HTTP/1.1** (an `http://` `VELA_URL`, or a proxy without HTTP/2): closing
  a response before its end closes the connection, so the next request pays
  a new TCP and, with TLS, a new handshake. Go keeps at most two idle
  connections per host by default, so concurrent readers also reconnect
  often. Prefer HTTPS with HTTP/2 in front of velad.

nginx in front of velad should keep upstream connections alive (`keepalive`
in the `upstream` block, as Vela's examples do); that affects velad's side,
not velafs's.

## Timeouts

velafs's HTTP client limits connecting to 10 s, the TLS handshake to 10 s,
and waiting for response headers to 30 s. There is no limit on a body in
progress: a download may legitimately take long. A read stuck on a stalled
body is aborted by interrupting the reader or closing the file.

## Retries and rate limiting

- Metadata requests (`List`, `Stat`) go through vela/client, which retries
  idempotent requests on transient failures and honors `Retry-After` on
  `429 rate_limited`. A burst of lookups can therefore stall for a second or
  more before succeeding or failing with `EIO`.
- Content requests go through velafs's own `downloadRange` and are not
  retried: a transient failure on open fails the read with `EIO`.
- File managers issue many requests at once. If the server rate-limits them,
  the listing cache (`--cache-ttl`) is what keeps the request count down.

## Compression

velafs asks for content with `Accept-Encoding: identity`. A proxy that gzips
responses (nginx `gzip on` with matching `gzip_types`) would otherwise turn
Vela's ETag into a weak `W/"..."` and drop the length on whole-file requests,
while range requests stay uncompressed, so the two versions of one file
would never match and reopens would fail with `EIO`. A proxy that compresses
even when asked for `identity` breaks byte offsets and must not do so for
the content route.

## Headers that must survive the proxy

- `ETag` on content responses: velafs's reopen check depends on it. Without
  it every reopen fails with `EIO`.
- `Content-Range` on `206` and `416` responses: velafs takes the file size
  from it.
- `Range` on requests: a proxy that drops it makes velad send the full file,
  which velafs handles by discarding the start, at the cost of the transfer.
