# 0006. Confirm known directories by listing them

## Status

Accepted

Amends in [ADR 0002](0002-listing-cache.md) how `Stat` works without a fresh
parent listing; its other decisions stand.

## Context

Vela has no directory objects, so a `Stat` of a directory costs two requests:
the object lookup fails, then a listing limited to one entry shows that the
prefix exists. Once the caches expire, after a few seconds, opening a
directory pays this for every directory on its path, one after another, and
then lists it. At 110 ms per request, opening a directory after a pause took
550 ms one level deep and 770 ms two levels deep.

Options considered:

- Longer TTLs or serving expired listings while refreshing them. Removes the
  wait altogether, but shows server changes later. It can be added on top.
- Send the two requests of `Stat` in parallel. Halves the wait of a lookup,
  but makes a useless request for each file and directory.
- Answer every `Stat` by listing the parent. One request too, but looking up
  a file by its full path would download listings nobody asked for.
- Remember which paths are directories, and confirm such a path by listing
  it.

## Decision

- The listing cache remembers paths seen as directories, in listings and in
  `Stat` answers: at most 16384, for a day.
- Without a fresh parent listing, `Stat` of a remembered path lists it. A
  listing with entries proves that it is still a directory. An empty one
  means it is gone or is now a file, and `Stat` asks the backend.
- A directory that had more than 200 entries when last listed, one page of a
  Vela listing, is not confirmed this way: listing it takes several requests.

## Consequences

- Opening a directory again after a pause costs one request per level of its
  path: the listing that confirms a directory also answers the lookups in it
  and its own `readdir`. In the example above, 110 ms and 220 ms.
- Freshness does not change: the memory is only a hint, checked on each use.
- The first lookup of a path never seen before still costs two requests.
- Looking up a file by its full path lists the known directories on the way,
  which transfers more than the lookups did.
- A directory that grew large is listed in full once before it is known to
  be large.
