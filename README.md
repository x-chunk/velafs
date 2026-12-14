# velafs

velafs mounts a [Vela](https://github.com/x-chunk/vela) file store as a local
filesystem using FUSE.

> [!WARNING]
> **Research Preview.** velafs is an experiment. Its behavior, flags and
> on-disk expectations may change without notice, and it is not ready for
> production data. The goal is to mature it and accept it into mainline Vela.

## Scope

The first milestone is a minimal read-only mount: listing directories, reading
file metadata and contents, and following symlinks. Writes are rejected by the
kernel because the filesystem is mounted read-only.
