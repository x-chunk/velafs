# R2 proxy

This doc covers velafs against a Vela server that keeps files in Cloudflare R2
(or a compatible S3 store) and streams them through velad. This is the
default R2 mode and what Vela's `examples/docker/run-r2.sh` runs unless the
env file sets `VELA_R2_DELIVERY`.

- **Selected by:** `VELA_STORAGE=r2` with `VELA_R2_DELIVERY=proxy` or unset.
- **Bytes:** velad fetches the full object or one byte range from R2 and
  streams it. Multi-range requests fall back to a full response; velafs only
  sends single ranges. Vela requires proxy buffering and temporary files to
  be disabled in nginx for this mode.
- **Version:** Vela's `"sha256:<hex>"` ETag, so the reopen check is exact.
- **Latency:** every content request waits for R2's time to first byte,
  typically 100–300 ms and occasionally around a second, on top of the round
  trip to velad. Vela's R2 client makes up to three attempts per request.
  This dominates the cost of opening files: a file manager that opens one
  photo several times (type detection, thumbnail, viewer) pays it each time.
  velafs's range requests keep each open from re-downloading bytes it does
  not need, and the content cache serves later opens of files up to 64 MiB
  without any request; the first open of each file still pays it.
- **Failure modes:** R2 errors surface as velad errors; `unavailable` and
  `rate_limited` map to `EIO` on reads (content requests are not retried, see
  [proxies-and-http.md](proxies-and-http.md)).
