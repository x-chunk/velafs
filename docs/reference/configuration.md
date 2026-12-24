# Configuration

This doc lists every flag and environment variable `velafs mount` reads, and
what the host needs to run it.

## Command

```sh
velafs mount [--url URL] [--cache-ttl DURATION] [--content-cache-size SIZE]
             [--content-cache-dir DIR] [--debug] <mountpoint>
```

`<mountpoint>` must be an existing directory. velafs runs in the foreground
and unmounts on SIGINT (Ctrl+C) or SIGTERM:

- If the mount point is busy (a shell or an open file inside it), the unmount
  fails and velafs keeps serving, printing a hint. Close what uses it and
  press Ctrl+C again, or run `fusermount3 -u -z <mountpoint>`.
- A second signal while an unmount is still in progress (for example, stuck
  on a stalled server) exits at once. The mount may be left behind; clear it
  with `fusermount3 -u -z <mountpoint>`.
- An unmount from outside (`fusermount3 -u`) ends velafs normally.

Requests to the server time out after 10 s to connect or finish TLS and 30 s
to start answering. A download that has started is not limited in time; a
read stalled on it is aborted by interrupting the reader (Ctrl+C on `cat`).

Before mounting, velafs checks that the server answers, so a wrong URL or an
unreachable server fails at startup instead of as I/O errors later.

`velafs version` and `velafs --version` print the version the Go toolchain
recorded in the binary: the tag for a build of a tagged commit, otherwise a
pseudo-version that ends in the commit, with `+dirty` when the checkout had
uncommitted or untracked files. velafs sends the same version to the server
as `User-Agent: velafs/<version>`.

## Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `--url` | `$VELA_URL` | Vela server URL, `http://` or `https://`. |
| `--debug` | off | Log every FUSE request and reply to stderr. |
| `--cache-ttl` | `5s` | Freshness budget for metadata: changes on the server show up after at most about this delay. It is split in half between the listing cache and the kernel's attribute, entry and missing-name caches, because the two stack; the content cache keeps small files in memory for the same half. `0` disables these caches (not the content cache on disk); negative values are rejected. |
| `--content-cache-size` | `1GiB` | Disk limit of the file content cache, as bytes or with a `KiB`, `MiB` or `GiB` suffix. `0` disables the content cache, memory tier included. The cache never serves stale content: entries are keyed by SHA-256. |
| `--content-cache-dir` | user cache dir + `/velafs` (`$XDG_CACHE_HOME/velafs` or `~/.cache/velafs`) | Where cached content lives, mode 0700. It holds copies of private files; remove it to clear the cache. Several mounts may share it. |

## Environment variables

The names match the vela CLI, so an environment set up for `vela` works for
`velafs`.

| Variable | Required | Meaning |
| --- | --- | --- |
| `VELA_URL` | unless `--url` is given | Default for `--url`. |
| `VELA_KEY` | yes | Vela API key. There is deliberately no flag for it, so it does not appear in the process list or shell history. A read-only key is enough. |

## Host requirements

- Linux with FUSE3: `/dev/fuse` and `fusermount3` (on Arch, the `fuse3`
  package).
- The mount is read-only; every write fails with `EROFS`.
- Files are read with direct I/O: `mmap` of a file on the mount, and
  therefore running programs from it, fails.
