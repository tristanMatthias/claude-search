# Contributing

1. Fork and branch from `main`.
2. Make your change. Add or update tests next to the code (`*_test.go`).
3. Run `make check` (needs [golangci-lint](https://golangci-lint.run/welcome/install/)).
   This is what CI runs: `go mod tidy`, `golangci-lint run`, `go test -race`,
   and `govulncheck`.
4. Open a pull request describing what changed and why.

## Commit messages

Commits and PR titles follow [Conventional Commits](https://www.conventionalcommits.org),
checked by commitlint in CI. Release notes are generated from them, so write
them for users:

- `feat: filter by agent type` → **Features**
- `fix(index): resume an appended transcript at its last full line` → **Fixes**
- `perf:`, `refactor:`, `docs:` get their own sections
- `chore:`, `ci:`, `test:`, `build:`, `style:` are left out of the notes
- `feat!:` or a `BREAKING CHANGE:` footer marks a breaking change

## Layout

The tool is one `main` package at the repo root, one file per concern:

```
main.go       CLI, flag parser, dispatch
extract.go    transcript discovery, block extraction, incremental indexing
store.go      schema, SQLite open
search.go     bm25 query build, filters, regex scan
show.go       one record, untruncated, with neighbours
render.go     hit rendering
commands.go   sessions, stats, path
```

## Writing tests

Every test builds its own transcript tree in `t.TempDir()` and points an
`Env{Projects, DB}` at it — the real `~/.claude` is never touched.

- `fixture()` writes a transcript with every block shape (prompt, text,
  tool call, tool result, meta record, request blob).
- `seeded()` indexes one fixture and returns the environment, for tests
  that query.
- Assert on rows, not output, where you can (`countKind`, `runSearchQuery`);
  render tests call the helpers directly on `hit` values.

Fuzzing (`make fuzz`) covers the transcript line parser, the flag parser and
the FTS query builder; each target must hold its invariant, not just avoid a
panic.

## Benchmarking an index change

```sh
go test -bench=BenchmarkExtract -benchtime 3x .
```

A full cold index of the real transcripts is the honest measurement:
`rm -rf ~/Library/Caches/claude-sessions && time cs index`.
