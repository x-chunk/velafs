# FS direct

This doc covers velafs against a Vela server that stores files on local disk
and streams them itself, which is Vela's default.

- **Selected by:** `VELA_STORAGE=fs` (default) and an empty
  `VELA_ACCEL_PREFIX` (default).
- **Bytes:** velad streams them itself and parses single `Range` requests.
  For an offset past the end it answers `416` without an `ETag`; velafs
  treats such a stream as empty and at the end, without a version check.
- **Version:** the ETag is Vela's content validator, `"sha256:<hex>"`. It
  changes exactly when the content changes, so the reopen check is exact.
- **Latency:** a content request costs one round trip to velad plus a local
  disk read. Reopens and repeated opens are cheap compared with R2.
- **Failure modes:** only those of the HTTP path to velad (see
  [proxies-and-http.md](proxies-and-http.md)).

This is the mode velafs handles best: exact versions and low time to first
byte.
