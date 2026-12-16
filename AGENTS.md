## Project overview

velafs mounts a [Vela](https://github.com/x-chunk/vela) file store as a local filesystem using FUSE. It is a Research Preview; the goal is to accept it into mainline Vela, likely as `vela mount`. The current milestone is a minimal read-only mount.

Layout:

- `cmd/velafs`: the `velafs mount` command: flags, API key from the environment, mount lifecycle, signals.
- `internal/store`: the `Store` interface (`Stat`, `List`, `OpenAt`), `Entry` and sentinel errors. Imports neither go-fuse nor Vela packages.
- `internal/store/cache`: a `Store` decorator caching directory listings with `go.xchunk.org/cache/v2`; answers `Stat` from a fresh parent listing.
- `internal/store/contentcache`: a `Store` decorator caching file content in memory and on disk, keyed by SHA-256 digest, with background fills.
- `internal/store/vela`: the `Store` implementation over `go.xchunk.org/vela/client`.
- `internal/fusefs`: go-fuse v2 nodes, streaming file handles and errno mapping. Depends only on `internal/store`.

Read [docs/architecture/overview.md](docs/architecture/overview.md) before changing the structure, and [docs/vision.md](docs/vision.md) for what is deliberately left for later.

## Code comments and documentation

- Write all code comments in American English, in plain but technical language.
- Write comments the way an engineer writes them in a production codebase: short, direct and specific. No filler, no chatty tone, no narrating the obvious.
- Explain why, not what. Use comments for intent, constraints, invariants, edge cases, side effects and non-obvious trade-offs.
- Code must be well documented by default. Every exported or public package, type, function, method, constant and variable gets a doc comment that follows the language's convention (for example, in Go the comment starts with the identifier name).
- In doc comments, describe parameters, return values, returned errors and, where relevant, concurrency, ownership and lifetime expectations.
- Keep comments in sync with the code. Update or delete a stale comment in the same change that makes it stale.
- Do not leave commented-out code. Do not leave a TODO without context on what is missing and why.

## Documentation (docs/)

- Keep project documentation in `docs/` at the repository root, in Markdown, in American English. Write it as you work, without waiting to be asked.
- Write or update a doc in `docs/` when a change:
  - makes an architectural decision: picks a library, protocol, storage schema or pattern, or rejects a plausible alternative. Record it as an ADR.
  - adds a subsystem, module or service, or changes layer boundaries or data flow.
  - introduces or depends on non-obvious behavior: a gotcha, a workaround, a known bug in a dependency, an ordering or timing constraint.
  - adds or changes how the project is run, configured, deployed or migrated, or changes a contract other code depends on: public API, message or event schema, database schema, config keys, environment variables.
- Do not repeat what the code and its doc comments already say. `docs/` is for what spans files: structure, reasons, procedures and contracts.
- Put the doc in the same commit as the change it describes. A stale doc is a bug: update or delete it in the change that makes it stale.
- List every doc in `docs/README.md`: one line per doc with a relative link and a one-sentence purpose. Create `docs/` and the index together with the first real doc. Do not create empty folders or placeholder files.
- ADRs live in the decisions folder given under Layout, named `NNNN-kebab-case-title.md` and numbered sequentially from `0001`. Each ADR has the sections Status, Context, Decision and Consequences. Status is one of Proposed, Accepted, or Superseded by NNNN. Never rewrite the decision of an accepted ADR; write a new ADR that supersedes it and update the old one's status.
- Other docs have no fixed template. Start each with an H1 title and one sentence stating what the doc covers. Name files in kebab-case. Prefer several short, focused docs over one long one.

### Layout

Use these top-level folders in `docs/` and put each doc in the one that fits. Inside a folder, organize freely. Do not add another top-level folder without asking.

- `architecture/`: how the system is built: components, layers, data flow.
- `decisions/`: ADRs. This is the decisions folder.
- `guides/`: how to do a task: run, build, deploy, debug, migrate.
- `reference/`: exact facts to look up: APIs, events, schemas, config keys, environment variables.

Exception: `docs/vision.md` lives directly in `docs/`, next to the index. It collects likely next steps beyond the current milestone; it is not committed work.

## Commits

- Make every change as atomic commits: one logical change per commit.
- Each commit must leave the project in a working state (it builds and tests pass).
- Do not mix unrelated changes in one commit. Keep features, bug fixes, refactors, formatting and dependency updates in separate commits.
- Write commit messages in American English, imperative mood, with a concise subject line (72 characters or fewer). Add a body only when the reason for the change is not obvious from the diff.
