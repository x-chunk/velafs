# Documentation

- [architecture/overview.md](architecture/overview.md): layers, abstractions and request flow of the read-only velafs.
- [decisions/0001-store-interface-and-go-fuse.md](decisions/0001-store-interface-and-go-fuse.md): why FUSE code depends on a Store interface and uses go-fuse v2.
- [decisions/0002-listing-cache.md](decisions/0002-listing-cache.md): why directory listings are cached on go.xchunk.org/cache/v2 and how --cache-ttl is split.
- [decisions/0003-range-reads.md](decisions/0003-range-reads.md): why content streams start at the requested offset via Range and how velafs fetches them without vela/client.
- [decisions/0004-content-cache.md](decisions/0004-content-cache.md): why file content is cached whole by SHA-256 digest, in memory and on disk, with background fills.
- [decisions/0005-fill-cache-from-reader.md](decisions/0005-fill-cache-from-reader.md): why a file read from start to end is cached from the reader's own stream.
- [decisions/0006-confirm-directories-by-listing.md](decisions/0006-confirm-directories-by-listing.md): why looking up a known directory lists it instead of asking the backend.
- [decisions/0007-fetch-file-heads-separately.md](decisions/0007-fetch-file-heads-separately.md): why a short read at the start of a file fetches and caches only its first 16 KiB.
- [vision.md](vision.md): likely next steps beyond the read-only milestone (caching, inode tree, writes, change notifications, integration).
- [guides/checks.md](guides/checks.md): how to run the tests and the linter locally, and what CI checks.
- [reference/configuration.md](reference/configuration.md): flags, environment variables and host requirements of `velafs mount`.
- [reference/deployments/README.md](reference/deployments/README.md): how velafs behaves with each Vela delivery mode, and how to tell which one a server uses.
- [reference/deployments/fs-direct.md](reference/deployments/fs-direct.md): velafs against Vela's default local-disk delivery.
- [reference/deployments/fs-accel.md](reference/deployments/fs-accel.md): velafs when nginx serves file bytes through X-Accel-Redirect.
- [reference/deployments/r2-proxy.md](reference/deployments/r2-proxy.md): velafs when velad streams files from R2 (the default R2 mode).
- [reference/deployments/r2-redirect.md](reference/deployments/r2-redirect.md): velafs when velad redirects content to presigned R2 URLs.
- [reference/deployments/proxies-and-http.md](reference/deployments/proxies-and-http.md): HTTP/2 versus HTTP/1.1, timeouts, retries and headers on the path to velad.
