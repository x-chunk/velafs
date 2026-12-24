# Running the checks

This doc covers the checks every change must pass, how to run them locally
and what CI adds.

```sh
go vet ./...
go test -race ./...
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0 run ./...
```

- **FUSE tests** in `internal/fusefs` mount a real filesystem. They need
  `/dev/fuse` and `fusermount3` (package `fuse3`) and are skipped without
  them, so a green local run may not have covered them; `go test -v` shows
  skips. CI fails if either is missing.
- **The linter** uses `.golangci.yml`, kept close to Vela's. Its version is
  pinned here and in `.github/workflows/ci.yml`; change both together. A
  finding that does not apply gets a `//nolint:<linter> // <reason>`.
- **CI** (`.github/workflows/ci.yml`) runs all of this and a build on every
  push and pull request.
