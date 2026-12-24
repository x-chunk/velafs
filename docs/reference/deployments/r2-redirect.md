# R2 redirect

This doc covers velafs against a Vela server that keeps files in R2 and
answers content requests with a redirect to a short-lived presigned R2 URL.

- **Selected by:** `VELA_STORAGE=r2` and `VELA_R2_DELIVERY=redirect`; grants
  last `VELA_R2_PRESIGN_TTL` (default 5 minutes).
- **Bytes:** velad answers `302`; velafs follows it to R2, which serves the
  bytes and the `Range` itself. velafs strips `Authorization` and `Referer` on
  the redirect, so the API key never reaches R2.
- **Version:** R2's ETag, an S3 ETag (an MD5-based value, not SHA-256). It is
  stable for an object and changes when Vela replaces the content, so the
  reopen check works, but the token differs from the proxy modes.
- **Gotcha: falling back to proxy.** Vela falls back to proxy delivery near a
  grant's expiry (for example for objects that expire soon) and for requests
  with conditional headers (velafs sends none). If one open of a file was
  redirected and a later reopen of the same handle was proxied, the two
  versions are an R2 ETag and a `"sha256:..."` ETag, which never match: the
  read fails with `EIO` although the content did not change. Rare, but
  specific to this mode.
- **Content cache:** a hit reports the R2 ETag a fill saw for the same
  bytes, so reopens across cache and backend pass the check. A blob filled
  by an earlier run of velafs has no recorded ETag and reports its digest: a
  handle opened on it fails with `EIO` if the blob is evicted while the
  handle still needs to reopen.
- **R2 errors:** an error answer from R2 itself, such as `403` for an expired
  grant, fails the read with `EIO`, not `EACCES` or `ENOENT`: it says nothing
  about the API key or the file in Vela.
- **Latency:** each content request costs the round trip to velad for the
  redirect plus R2's time to first byte, on a separate connection to the R2
  origin. Clients must be able to reach the S3 origin directly.
