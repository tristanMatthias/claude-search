# claude-search (`cs`)

bm25 search over every Claude Code transcript on this machine, as a
single Go binary: SQLite FTS5 underneath, no server, no daemon.

Transcripts live in `~/.claude/projects/<slugged-cwd>/<session>.jsonl`,
with subagent threads in `<session>/subagents/agent-*.jsonl`. This tool
indexes every content block — user prompts, assistant text, thinking,
tool calls and their results — one row each, tagged with project,
session, subagent, tool, role and timestamp.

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

## Install

```sh
make install        # build/cs -> ~/.local/bin/claude-search, symlink cs
```

The index lives in `~/Library/Caches/claude-sessions/idx.sqlite3` on
macOS (`$XDG_CACHE_HOME/claude-sessions` elsewhere, or `$CS_DB`).

## How it indexes

- First build parses ~3.8 GB / 348 transcripts in about a minute;
  afterwards every search stats the tree (~80 ms when nothing changed)
  and re-reads only files that grew, from the last complete line.
- Rows are deduplicated by `(session, uid, block)`, so a resumed session
  copied into another project directory does not double up.
- Stored text is capped per kind (4–12 KB) to keep the index small;
  `cs show` reads the original line from disk, untruncated.
- A transcript that disappears is purged on the next refresh.

## Filters

`-p/--project`, `-s/--session`, `--kind` (`prompt`, `text`, `thinking`,
`tool_use`, `tool_result`), `-t/--tool`, `--agent`, `--agent-type`
(`builtin`/`custom`), `--role`, `--sidechain`, `--main`, `--cwd`,
`--branch`, `--mentions`, `--user-type`, `--since`, `--until`,
`-n/--limit`, `--offset`, `--sort bm25|date`, `--asc`, `--json`,
`--count`, `-r/--regex`, `--any`, `--no-boost`, `--no-index`,
`--include-meta`.

Queries are FTS5: words are prefix-matched and ANDed (`worksp` finds
`workspace_path`), `-word` excludes, quoted phrases and `AND`/`OR`/`NOT`
pass through. Ranking is bm25 with a small boost for prose over tool
output (`--no-boost` turns it off).

`--regex` uses Go's RE2 engine: no backreferences or lookaround, and
case folding is ASCII.

## Tests

```sh
make test
```
