# Documentation

- [architecture/overview.md](architecture/overview.md): layers, abstractions and request flow of the read-only velafs.
- [decisions/0001-store-interface-and-go-fuse.md](decisions/0001-store-interface-and-go-fuse.md): why FUSE code depends on a Store interface and uses go-fuse v2.
- [decisions/0002-listing-cache.md](decisions/0002-listing-cache.md): why directory listings are cached on go.xchunk.org/cache/v2 and how --cache-ttl is split.
- [decisions/0003-range-reads.md](decisions/0003-range-reads.md): why content streams start at the requested offset via Range and how velafs fetches them without vela/client.
- [vision.md](vision.md): likely next steps beyond the read-only milestone (caching, inode tree, writes, change notifications, integration).
- [reference/configuration.md](reference/configuration.md): flags, environment variables and host requirements of `velafs mount`.
