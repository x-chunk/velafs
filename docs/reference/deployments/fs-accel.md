# FS accel

This doc covers velafs against a Vela server on local disk whose file bytes
are served by nginx through `X-Accel-Redirect`.

- **Selected by:** `VELA_STORAGE=fs` and a non-empty `VELA_ACCEL_PREFIX`,
  with matching internal nginx locations.
- **Bytes:** velad authorizes the request and answers with an accel header;
  nginx sends the blob from disk and serves `Range` itself.
- **Version:** Vela passes its ETag through internal `X-Vela-*` headers, and
  the nginx locations shipped with Vela re-emit it, so velafs sees
  `"sha256:<hex>"`. A custom nginx configuration that does not re-emit it
  makes nginx send its own ETag, derived from the blob file's modification
  time and size. Vela writes every replacement as a new blob, so that ETag
  still changes with the content and the reopen check still holds.
- **Failure modes:** if the proxy drops the `ETag` header entirely, velafs
  sees no version and every backward read or large jump (a reopen) fails
  with `EIO`. Keep the ETag.
- **Latency:** like FS direct; nginx serving from disk is the cheapest path.
