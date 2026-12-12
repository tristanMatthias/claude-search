# claude-search

[![ci](https://github.com/tristanmatthias/claude-search/actions/workflows/ci.yml/badge.svg)](https://github.com/tristanmatthias/claude-search/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/tristanmatthias/claude-search)](https://github.com/tristanmatthias/claude-search/releases/latest)
[![Go Reference](https://pkg.go.dev/badge/github.com/tristanmatthias/claude-search.svg)](https://pkg.go.dev/github.com/tristanmatthias/claude-search)
[![Go Report Card](https://goreportcard.com/badge/github.com/tristanmatthias/claude-search)](https://goreportcard.com/report/github.com/tristanmatthias/claude-search)
[![license](https://img.shields.io/github/license/tristanmatthias/claude-search)](LICENSE)

`cs` is bm25 search over every Claude Code transcript on your machine: one
Go binary, SQLite FTS5 underneath, no server and no daemon. Every prompt,
reply, thought, tool call and tool output is one searchable row, tagged with
the project, session, subagent, tool, role and timestamp it came from.

```console
$ cs "borrow law" -p avra -t Bash -n 2
  1  6c31f735  2026-12-09 09:16  avra  3ef563ac·asst  →Bash
     …grep -n «borrow»ed\|brought_twice( *.av …
```

## Install

```sh
# a release binary (linux, macOS, Windows, FreeBSD; amd64, arm64, 386, arm)
curl -fsSL https://github.com/tristanmatthias/claude-search/releases/latest/download/cs_1.0.0_darwin_arm64.tar.gz | tar xz

# or with Go
go install github.com/tristanmatthias/claude-search@latest

# or from source, which also links `cs` into ~/.local/bin
make install
```

Transcripts live in `~/.claude/projects/<slugged-cwd>/<session>.jsonl`, with
subagent threads in `<session>/subagents/agent-*.jsonl`; the index lives in
`~/Library/Caches/claude-sessions/idx.sqlite3` on macOS
(`$XDG_CACHE_HOME/claude-sessions` elsewhere, or `$CS_DB`).

## Use

```
cs "borrow law"                 # bm25 over every project
cs "gate" -p avra -t Bash       # one project, one tool
cs "why is" --kind prompt       # the user's own words only
cs "lane" --agent lane-b2       # a named subagent's transcript
cs "presize" --since -2d        # recent (also -12h, 2026-12-01)
cs -r 'ZERO_COST\.[A-Z_]+'      # regex fallback
cs show 6c31f735 -c 2           # one record in full, with neighbours
cs sessions -p avra             # sessions with titles
cs stats                        # what is indexed
cs index                        # force a refresh
```

Filters: `-p/--project`, `-s/--session`, `--kind` (`prompt`, `text`,
`thinking`, `tool_use`, `tool_result`), `-t/--tool`, `--agent`,
`--agent-type` (`builtin`/`custom`), `--role`, `--sidechain`, `--main`,
`--cwd`, `--branch`, `--mentions`, `--user-type`, `--since`, `--until`,
`-n/--limit`, `--offset`, `--sort bm25|date`, `--asc`, `--json`, `--count`,
`-r/--regex`, `--any`, `--no-boost`, `--no-index`, `--include-meta`.

Queries are FTS5: words are prefix-matched and ANDed (`worksp` finds
`workspace_path`), `-word` excludes, quoted phrases and `AND`/`OR`/`NOT`
pass through. Ranking is bm25 with a small boost for prose over tool output
(`--no-boost` turns it off). `--regex` scans instead (~2 s tree-wide) using
Go's RE2 engine, so no backreferences or lookaround, and ASCII case folding.

## How it indexes

- First build parses ~3.8 GB / 348 transcripts in about a minute; afterwards
  every search stats the tree (~80 ms when nothing changed) and re-reads only
  files that grew, from the last complete line.
- Rows are deduplicated by `(session, uid, block)`, so a resumed session
  copied into another project directory does not double up.
- Stored text is capped per kind (4–12 KB) to keep the index ~700 MB;
  `cs show` reads the original line from disk, untruncated.
- A transcript that disappears is purged on the next refresh.
- Everything an Avra-style transcript carries that is not a message — request
  blobs, file-history snapshots, hooks — is skipped after its first bytes.

```
main.go       CLI, flag parser, dispatch
extract.go    transcript discovery, block extraction, incremental indexing
store.go      schema, SQLite open
search.go     bm25 query build, filters, regex scan
show.go       one record, untruncated, with neighbours
render.go     hit rendering
commands.go   sessions, stats, path
```

## Develop

```sh
make check        # tidy, lint, race tests, govulncheck (what CI runs)
make test         # go test -race ./...
make cover        # coverage profile + total
make fuzz         # 30s each: parser, flags, query builder
make build        # build/cs with the version stamped in
```

See [CONTRIBUTING](CONTRIBUTING.md).

The original Python implementation lives in `legacy/claude-search.py` for
reference; the Go tool is the source of truth.
