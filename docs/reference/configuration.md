# Configuration

This doc lists every flag and environment variable `velafs mount` reads, and
what the host needs to run it.

## Command

```sh
velafs mount [--url URL] [--debug] <mountpoint>
```

`<mountpoint>` must be an existing directory. velafs runs in the foreground
and unmounts on SIGINT (Ctrl+C) or SIGTERM. If the mount point is busy at
that moment, unmounting fails; close what uses it or run
`fusermount3 -u -z <mountpoint>`.

Before mounting, velafs checks that the server answers, so a wrong URL or an
unreachable server fails at startup instead of as I/O errors later.

## Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `--url` | `$VELA_URL` | Vela server URL, `http://` or `https://`. |
| `--debug` | off | Log every FUSE request and reply to stderr. |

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
