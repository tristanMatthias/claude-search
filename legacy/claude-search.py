#!/usr/bin/env python3
"""cs - bm25 search across every Claude Code transcript on this machine.

Index: one SQLite FTS5 database over ~/.claude/projects/**/*.jsonl.
Every content block (user prompt, assistant text, thinking, tool call,
tool result, system note) is one row, tagged with session, project,
agent, tool, role and timestamp.
"""

import argparse
import json
import os
import re
import shutil
import sqlite3
import sys
import time
from pathlib import Path

# ---------------------------------------------------------------- paths

def _cache_home():
    if sys.platform == "darwin":
        return Path.home() / "Library" / "Caches"
    return Path(os.environ.get("XDG_CACHE_HOME") or Path.home() / ".cache")


DB = Path(os.environ.get("CS_DB") or _cache_home() / "claude-sessions" / "idx.sqlite3")
CLAUDE = Path(os.environ.get("CLAUDE_CONFIG_DIR") or Path.home() / ".claude")
PROJECTS = CLAUDE / "projects"

# stored text caps, by kind
CAPS = {
    "text": 8000,
    "thinking": 12000,
    "tool_use": 6000,
    "tool_result": 6000,
    "prompt": 12000,
    "system": 2000,
}
SKIP_RECORD_TYPES = {
    "api-request", "api-request-blob", "api-request-shape", "api-request-route",
    "data-flow-records", "data-flow-incomplete", "file-history-snapshot",
    "file-history-delta", "queue-operation", "bridge-session", "atis-latch",
    "mode", "permission-mode", "session-owner", "last-prompt", "cost-state",
    "history-suppression", "attachment", "tools-used", "derived-from",
    "agent-name", "custom-title", "ai-title", "summary", "system",
}
META_TYPES = {"agent-name", "custom-title", "ai-title", "summary"}

SCHEMA = """
CREATE TABLE IF NOT EXISTS files(
  path TEXT PRIMARY KEY, size INTEGER, mtime REAL, off INTEGER,
  head TEXT, indexed REAL, rows INTEGER);
CREATE TABLE IF NOT EXISTS rec(
  id INTEGER PRIMARY KEY,
  session TEXT, project TEXT, pdir TEXT, cwd TEXT, branch TEXT,
  ts TEXT, ord INTEGER, uid TEXT, block INTEGER,
  role TEXT, kind TEXT, usertype TEXT, tool TEXT,
  agent TEXT, agent_type TEXT, sidechain INTEGER,
  text TEXT, nchar INTEGER, file TEXT, off INTEGER);
CREATE UNIQUE INDEX IF NOT EXISTS rec_uid ON rec(session, uid);
CREATE INDEX IF NOT EXISTS rec_session ON rec(session);
CREATE INDEX IF NOT EXISTS rec_ts ON rec(ts);
CREATE INDEX IF NOT EXISTS rec_tool ON rec(tool);
CREATE INDEX IF NOT EXISTS rec_agent ON rec(agent);
CREATE INDEX IF NOT EXISTS rec_kind ON rec(kind);
CREATE VIRTUAL TABLE IF NOT EXISTS rec_fts USING fts5(
  text, content='rec', content_rowid='id', tokenize='porter unicode61');
CREATE TRIGGER IF NOT EXISTS rec_ai AFTER INSERT ON rec BEGIN
  INSERT INTO rec_fts(rowid, text) VALUES (new.id, new.text);
END;
CREATE TRIGGER IF NOT EXISTS rec_ad AFTER DELETE ON rec BEGIN
  INSERT INTO rec_fts(rec_fts, rowid, text) VALUES ('delete', old.id, old.text);
END;
CREATE TABLE IF NOT EXISTS sess(
  session TEXT PRIMARY KEY, title TEXT, ai_title TEXT, agent_title TEXT,
  project TEXT, branch TEXT, first_ts TEXT, last_ts TEXT);
"""


def db(path=None, create=True):
    """Open the index. Only the creator sets journal mode; writers race it."""
    p = Path(path or DB)
    if create:
        p.parent.mkdir(parents=True, exist_ok=True)
    conn = sqlite3.connect(str(p), timeout=60)
    conn.execute("PRAGMA busy_timeout=60000")
    conn.execute("PRAGMA temp_store=MEMORY")
    conn.execute("PRAGMA cache_size=-64000")
    if create:
        conn.execute("PRAGMA journal_mode=WAL")
        conn.execute("PRAGMA synchronous=NORMAL")
        conn.executescript(SCHEMA)
    conn.row_factory = sqlite3.Row
    conn.create_function(
        "REGEXP", 2, lambda pat, s: 1 if re.search(pat, s or "", re.I) else 0,
        deterministic=True)
    return conn


# ------------------------------------------------------------- discovery

def decode_pdir(name):
    inner = name[1:] if name.startswith("-") else name
    return "/" + inner.replace("-", "/")


def discover(pdir_names=None):
    """Every transcript file under the projects root, main and subagent."""
    out = []
    if not PROJECTS.exists():
        return out
    for pdir in sorted(PROJECTS.iterdir()):
        if not pdir.is_dir():
            continue
        if pdir_names and not any(n in pdir.name for n in pdir_names):
            continue
        for f in sorted(pdir.glob("*.jsonl")):
            out.append({"path": str(f), "pdir": pdir.name, "session": f.stem,
                        "agent": None, "agent_type": None})
        for f in sorted(pdir.glob("*/subagents/*.jsonl")):
            name = re.sub(r"^agent-a", "", f.stem)
            name = re.sub(r"-[0-9a-f]{8,}$", "", name)
            if re.fullmatch(r"[0-9a-f]{8,}", name) or not name:
                name = None
            meta = f.with_suffix("").with_suffix(".meta.json")
            agent = name
            agent_type = "custom"
            if meta.exists():
                try:
                    m = json.loads(meta.read_text())
                    agent = m.get("agentType") or name
                    agent_type = "builtin" if m.get("isBuiltIn") else "custom"
                except Exception:
                    pass
            out.append({"path": str(f), "pdir": pdir.name,
                        "session": f.parent.parent.name,
                        "agent": agent, "agent_type": agent_type})
    return out


# --------------------------------------------------------------- extract

def _block_text(b):
    t = b.get("type")
    if t == "text":
        return "text", b.get("text") or ""
    if t == "thinking":
        return "thinking", b.get("thinking") or ""
    if t == "tool_use":
        name = b.get("name") or "?"
        try:
            inp = json.dumps(b.get("input"), ensure_ascii=False, sort_keys=False)
        except Exception:
            inp = str(b.get("input"))
        return "tool_use", "%s %s" % (name, inp)
    if t == "tool_result":
        c = b.get("content")
        if isinstance(c, str):
            s = c
        elif isinstance(c, list):
            s = "\n".join(
                x.get("text") or x.get("content") or "" for x in c if isinstance(x, dict)
            )
        else:
            s = str(c)
        return "tool_result", s
    return None, None


def extract(job):
    """Index one transcript file, resuming from the last complete line."""
    path = job["path"]
    start = job.get("start", 0)
    conn = db(create=False)
    pdir = job["pdir"]
    session = job["session"]
    agent = job.get("agent")
    agent_type = job.get("agent_type")
    sidechain = 1 if agent else 0
    fallback_project = _root_cwd(path) or decode_pdir(pdir)
    rows = []
    tools_by_id = {}
    meta_rows = []
    n = 0
    off = start
    head = job.get("head")
    ins = ("INSERT OR IGNORE INTO rec(session,project,pdir,cwd,branch,ts,ord,"
           "uid,block,role,kind,usertype,tool,agent,agent_type,sidechain,"
           "text,nchar,file,off) VALUES (" + ",".join("?" * 20) + ")")
    total = 0

    def flush():
        if not rows:
            return
        conn.executemany(ins, rows)
        conn.commit()
        rows.clear()

    try:
        fh = open(path, "rb")
    except OSError:
        conn.close()
        return {"path": path, "rows": 0, "skip": True}

    if start == 0:
        conn.execute("DELETE FROM rec WHERE file=?", (path,))
        head = _head(fh)
    conn.execute("DELETE FROM rec WHERE file=? AND off>=?", (path, start))
    conn.commit()
    with fh:
        fh.seek(start)
        for raw in fh:
            if not raw.endswith(b"\n"):
                break  # a live write mid-line; leave it for next time
            off += len(raw)
            n += 1
            try:
                d = json.loads(raw)
            except Exception:
                continue
            t = d.get("type")
            ts = (d.get("timestamp") or "")[:19]
            cwd = d.get("cwd")
            project = fallback_project
            branch = d.get("gitBranch")
            uuid = d.get("uuid")
            order = n
            base = dict(session=session, project=project, pdir=pdir,
                        cwd=cwd, branch=branch, ts=ts or None, ord=order,
                        usertype=d.get("userType"), sidechain=sidechain,
                        agent=agent, agent_type=agent_type, file=path, off=off - len(raw))

            if t in META_TYPES:
                meta_rows.append((t, d, session, project, branch, ts))
                continue
            if t in SKIP_RECORD_TYPES or t not in ("user", "assistant"):
                continue

            msg = d.get("message") or {}
            role = msg.get("role") or t
            content = msg.get("content")
            if d.get("isMeta") and role == "user":
                role = "meta"
            blocks = []
            if isinstance(content, str):
                kind = "prompt" if role == "user" else "text"
                blocks.append((kind, content, None))
            elif isinstance(content, list):
                for b in content:
                    if not isinstance(b, dict):
                        continue
                    kind, s = _block_text(b)
                    if kind is None or not s:
                        continue
                    tool = None
                    if kind == "tool_use":
                        tool = b.get("name")
                        if b.get("id"):
                            tools_by_id[b.get("id")] = tool
                    elif kind == "tool_result":
                        tool = tools_by_id.get(b.get("tool_use_id"))
                        if b.get("is_error"):
                            s = "[error] " + s
                    blocks.append((kind, s, tool))
            for i, (kind, s, tool) in enumerate(blocks):
                cap = CAPS.get(kind, 8000)
                uid = uuid or "L%d" % order
                if i:
                    uid = "%s#%d" % (uid, i)
                rows.append((
                    base["session"], project, pdir, cwd, branch, base["ts"],
                    order, uid, i, role, kind, base["usertype"], tool,
                    agent, agent_type, sidechain, s[:cap], len(s), path,
                    base["off"],
                ))
            if len(rows) >= 1000:
                total += len(rows)
                flush()
    total += len(rows)
    flush()
    _write_meta(conn, meta_rows, session, fallback_project, agent)
    conn.execute(
        "INSERT INTO files(path,size,mtime,off,head,indexed,rows) VALUES(?,?,?,?,?,?,?) "
        "ON CONFLICT(path) DO UPDATE SET size=excluded.size,mtime=excluded.mtime,"
        "off=excluded.off,head=excluded.head,indexed=excluded.indexed,rows=excluded.rows",
        (path, os.path.getsize(path), os.path.getmtime(path), off, head, time.time(), total),
    )
    conn.commit()
    conn.close()
    return {"path": path, "rows": total, "lines": n, "bytes": off - start}


def _root_cwd(path):
    try:
        with open(path, "rb") as fh:
            chunk = fh.read(262144)
        m = re.search(rb'"cwd"\s*:\s*"([^"]+)"', chunk)
        return m.group(1).decode("utf-8", "replace") if m else None
    except OSError:
        return None


def _head(fh):
    fh.seek(0)
    return fh.read(512).hex()[:64]


def _write_meta(conn, meta_rows, session, project, agent):
    title = ai_title = agent_title = None
    branch = None
    ts_list = []
    for t, d, _s, _p, br, ts in meta_rows:
        if t == "custom-title":
            title = d.get("customTitle")
        elif t == "ai-title":
            ai_title = d.get("aiTitle")
        elif t == "agent-name":
            agent_title = d.get("agentName")
        elif t == "summary":
            ai_title = ai_title or d.get("summary")
        branch = branch or br
        if ts:
            ts_list.append(ts)
    conn.execute(
        "INSERT INTO sess(session,title,ai_title,agent_title,project,branch,first_ts,last_ts) "
        "VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(session) DO UPDATE SET "
        "title=COALESCE(excluded.title,sess.title),"
        "ai_title=COALESCE(excluded.ai_title,sess.ai_title),"
        "agent_title=COALESCE(excluded.agent_title,sess.agent_title),"
        "project=COALESCE(excluded.project,sess.project),"
        "branch=COALESCE(excluded.branch,sess.branch),"
        "first_ts=COALESCE(min(sess.first_ts,excluded.first_ts),excluded.first_ts,sess.first_ts),"
        "last_ts=COALESCE(max(sess.last_ts,excluded.last_ts),excluded.last_ts,sess.last_ts)",
        (session, title, ai_title, agent_title, project, branch,
         min(ts_list) if ts_list else None, max(ts_list) if ts_list else None),
    )


# ---------------------------------------------------------------- index

def _head_of(path):
    try:
        with open(path, "rb") as fh:
            return fh.read(512).hex()[:64]
    except OSError:
        return None


def jobs_for(files, existing):
    jobs = []
    for f in files:
        try:
            st = os.stat(f["path"])
        except OSError:
            continue
        old = existing.get(f["path"])
        job = dict(f)
        if old is None:
            job["start"] = 0
        elif old["size"] == st.st_size and abs(old["mtime"] - st.st_mtime) < 1e-6:
            continue
        elif st.st_size > old["off"] and old["head"] == _head_of(f["path"]):
            job["start"] = old["off"]  # appended only
        else:
            job["start"] = 0
        jobs.append(job)
    return jobs


def cmd_index(args):
    return run_index(args.project, args.jobs, quiet=False)


def run_index(projects=None, workers=4, quiet=False):
    files = discover(projects)
    conn = db()
    existing = {r["path"]: dict(r) for r in conn.execute("SELECT * FROM files")}
    present = {f["path"] for f in files}
    gone = [] if projects else [p for p in existing if p not in present]
    for p in gone:
        conn.execute("DELETE FROM rec WHERE file=?", (p,))
        conn.execute("DELETE FROM files WHERE path=?", (p,))
        existing.pop(p, None)
    conn.commit()
    conn.close()
    jobs = jobs_for(files, existing)
    if not jobs:
        if not quiet:
            print("index up to date: %d files" % len(files), file=sys.stderr)
        return 0
    t0 = time.time()
    done = rows = 0
    total = len(jobs)
    if not quiet or sys.stderr.isatty():
        print("indexing %d/%d files..." % (total, len(files)), file=sys.stderr)
    if workers == 1:
        it = map(extract, jobs)
        ctx = None
    else:
        import multiprocessing as mp
        ctx = mp.get_context("spawn")
        pool = ctx.Pool(processes=workers)
        it = pool.imap_unordered(extract, jobs, chunksize=1)
    try:
        for res in it:
            done += 1
            rows += res.get("rows", 0)
            if not quiet and (done % 10 == 0 or done == total):
                print("  %d/%d files, %d rows, %.0fs" %
                      (done, total, rows, time.time() - t0), file=sys.stderr)
    finally:
        if ctx:
            pool.close()
            pool.join()
    conn = db(create=False)
    conn.execute("INSERT INTO rec_fts(rec_fts) VALUES('optimize')")
    conn.commit()
    if not quiet:
        print("indexed %d rows in %.1fs" % (rows, time.time() - t0), file=sys.stderr)
    return 0


# --------------------------------------------------------------- search

OP_RE = re.compile(r'\b(AND|OR|NOT|NEAR)\b|["(){}*:^]')


def fts_query(q, any_mode=False):
    if OP_RE.search(q):
        return q
    pos, neg = [], []
    for term in q.split():
        if term.startswith("-") and len(term) > 1:
            neg.append('"%s"' % term[1:].replace('"', ""))
        elif term:
            term = term.replace('"', "")
            pos.append('"%s"*' % term if len(term) > 1 else '"%s"' % term)
    if not pos:
        raise SystemExit("cs: a query needs a word to match, not only exclusions")
    joiner = " OR " if any_mode else " AND "
    out = joiner.join(pos)
    if neg:
        out = "(%s) NOT (%s)" % (out, " OR ".join(neg))
    return out


def time_bound(s):
    if not s:
        return None
    m = re.fullmatch(r"-(\d+)([smhdw])", s)
    if m:
        mult = dict(s=1, m=60, h=3600, d=86400, w=604800)[m.group(2)]
        return time.strftime("%Y-%m-%dT%H:%M:%S",
                             time.localtime(time.time() - int(m.group(1)) * mult))
    return s


def filters(a):
    where, params = [], []
    if a.project:
        parts = " OR ".join("(r.cwd LIKE ? OR r.pdir LIKE ?)" for _ in a.project)
        where.append("(" + parts + ")")
        for p in a.project:
            params += ["%" + p + "%", "%" + p + "%"]
    if a.cwd:
        where.append("r.cwd LIKE ?")
        params.append("%" + a.cwd + "%")
    if a.session:
        parts = " OR ".join("r.session LIKE ?" for _ in a.session)
        where.append("(" + parts + ")")
        params += [s + "%" for s in a.session]
    if a.branch:
        where.append("r.branch LIKE ?")
        params.append("%" + a.branch + "%")
    if a.role:
        where.append("r.role IN (%s)" % ",".join("?" * len(a.role)))
        params += a.role
    if a.kind:
        where.append("r.kind IN (%s)" % ",".join("?" * len(a.kind)))
        params += a.kind
    if a.tool:
        where.append("LOWER(r.tool) IN (%s)" % ",".join("?" * len(a.tool)))
        params += [t.lower() for t in a.tool]
    if a.agent:
        where.append("r.agent IN (%s)" % ",".join("?" * len(a.agent)))
        params += a.agent
    if a.agent_type:
        where.append("r.agent_type IN (%s)" % ",".join("?" * len(a.agent_type)))
        params += a.agent_type
    if a.sidechain is not None:
        where.append("r.sidechain=?")
        params.append(1 if a.sidechain else 0)
    if a.since:
        where.append("r.ts >= ?")
        params.append(time_bound(a.since))
    if a.until:
        u = time_bound(a.until)
        where.append("r.ts <= ?")
        params.append(u + "T23:59:59" if len(u) == 10 else u)
    if a.mentions:
        for m in a.mentions:
            where.append("r.text LIKE ?")
            params.append("%" + m + "%")
    if a.user_type:
        where.append("r.usertype IN (%s)" % ",".join("?" * len(a.user_type)))
        params += a.user_type
    if not a.include_meta and not (a.role and "meta" in a.role):
        where.append("r.role != 'meta'")
    return where, params


def ensure_fresh(a):
    """Keep the index current; an unchanged tree costs one stat sweep."""
    if getattr(a, "no_index", False):
        return
    try:
        files = discover(None)
        conn = db(create=not DB.exists())
        existing = {r["path"]: dict(r) for r in conn.execute("SELECT * FROM files")}
        conn.close()
    except sqlite3.DatabaseError:
        existing = {}
    if jobs_for(files, existing):
        run_index(None, getattr(a, "jobs", 4), quiet=True)


def cmd_search(a):
    ensure_fresh(a)
    conn = db(create=False)
    where, params = filters(a)
    cols = ("r.id, r.session, r.project, r.pdir, r.ts, r.role, r.kind, r.tool, "
            "r.agent, r.agent_type, r.uid, r.block, r.nchar, r.text, r.file, r.ord")
    if a.regex:
        order = "r.ts ASC" if a.asc else "r.ts DESC"
        sql = ("SELECT %s FROM rec r WHERE %s ORDER BY %s"
               % (cols, " AND ".join(where + ["r.text REGEXP ?"]), order))
        rows = conn.execute(sql, params + [a.regex])
        hits = rows.fetchall() if hasattr(rows, "fetchall") else [r for r in rows]
        hits = hits[: a.limit + a.offset][a.offset:]
        scored = [(0.0, r, None) for r in hits]
    else:
        q = fts_query(a.query, a.any)
        order = "r.ts DESC" if a.sort == "date" else "bm25(rec_fts)"
        if a.sort == "date" and a.asc:
            order = "r.ts ASC"
        if a.sort == "bm25" and not a.no_boost:
            order = ("bm25(rec_fts) - (CASE r.kind WHEN 'prompt' THEN 2.0 "
                     "WHEN 'text' THEN 1.5 WHEN 'thinking' THEN 0.5 "
                     "WHEN 'tool_use' THEN 0.5 ELSE 0.0 END)")
        sql = ("SELECT %s, snippet(rec_fts,0,char(1),char(2),'…',24) AS snip, "
               "bm25(rec_fts) AS score FROM rec_fts JOIN rec r ON r.id=rec_fts.rowid "
               "WHERE rec_fts MATCH ? AND %s ORDER BY %s LIMIT ? OFFSET ?"
               % (cols, " AND ".join(where) or "1", order))
        try:
            cur = conn.execute(sql, [q] + params + [a.limit, a.offset])
            scored = [(r["score"], r, r["snip"]) for r in cur]
        except sqlite3.OperationalError:
            phrase = '"%s"' % a.query.replace('"', "")
            cur = conn.execute(sql, [phrase] + params + [a.limit, a.offset])
            scored = [(r["score"], r, r["snip"]) for r in cur]
    if a.json:
        print(json.dumps([dict(r, score=s, snippet=sn) for s, r, sn in scored], indent=1, default=str))
        return 0
    if a.count:
        where_sql = " AND ".join(where) or "1"
        if a.regex:
            n = conn.execute("SELECT count(*) FROM rec r WHERE %s AND r.text REGEXP ?" % where_sql,
                             params + [a.regex]).fetchone()[0]
        else:
            n = conn.execute("SELECT count(*) FROM rec_fts JOIN rec r ON r.id=rec_fts.rowid "
                             "WHERE rec_fts MATCH ? AND %s" % where_sql,
                             [q] + params).fetchone()[0]
        print(n)
        return 0
    if not scored:
        print("no matches", file=sys.stderr)
        return 1
    _render(scored, a)
    return 0


# -------------------------------------------------------------- render

def _color(s, c):
    if not sys.stdout.isatty() or os.environ.get("NO_COLOR"):
        return s
    return "\x1b[%sm%s\x1b[0m" % (c, s)


def _short(s, n):
    s = " ".join(s.split())
    return s if len(s) <= n else s[: n - 1] + "…"


def _proj(r):
    p = r["project"] or decode_pdir(r["pdir"])
    bits = [b for b in p.split("/") if b]
    return bits[-1] if bits else p


def _role(r):
    if r["agent"]:
        return "agent:" + (r["agent"] or "")[:18]
    return {"user": "user", "assistant": "asst", "meta": "meta", "system": "sys"}.get(r["role"], r["role"])


def _kind(r):
    if r["kind"] == "tool_use":
        return "→" + (r["tool"] or "?")
    if r["kind"] == "tool_result":
        return "←" + (r["tool"] or "?")
    return r["kind"]


def _id(r):
    uid = (r["uid"] or "").split("#")[0]
    return uid[:8] + ("#%d" % r["block"] if r["block"] else "")


def _render(scored, a):
    width = shutil.get_terminal_size((120, 24)).columns
    for i, (score, r, snip) in enumerate(scored, 1 + a.offset):
        ts = (r["ts"] or "").replace("T", " ")[:16]
        head = " %2d  %s  %s  %s  %s·%s" % (
            i, _color(_id(r), "2"), ts, _proj(r), r["session"][:8], _role(r))
        print(head + "  " + _color(_kind(r), "36"))
        text = snip if snip else _short(r["text"] or "", width - 6)
        text = text.replace("\n", " ").replace("\x01", "\x1b[1;33m").replace("\x02", "\x1b[0m")
        if not sys.stdout.isatty():
            text = text.replace("\x1b[1;33m", "«").replace("\x1b[0m", "»")
        print("     " + _short(text, width - 6))
        if r["nchar"] and r["nchar"] > len(r["text"] or "") and not snip:
            print("     " + _color("(%d chars, truncated)" % r["nchar"], "2"))
    if sys.stderr.isatty():
        print(_color("  cs show <id>          full record (--context N for neighbours)\n"
                     "  --json --count --limit --sort date --regex --any", "2"),
              file=sys.stderr)


# --------------------------------------------------------------- show

def _resolve(conn, ident):
    base, _, idx = ident.partition("#")
    q = "SELECT * FROM rec r WHERE r.uid LIKE ?"
    ps = [base + "%"]
    if idx:
        q += " AND r.block=?"
        ps.append(int(idx))
    else:
        q += " AND r.block=0"
    rows = conn.execute(q + " ORDER BY r.ts LIMIT 20", ps).fetchall()
    if not rows:
        raise SystemExit("cs: no record %s" % ident)
    if len(rows) > 1:
        print("cs: %s is ambiguous (%d records); add more characters:" % (ident, len(rows)),
              file=sys.stderr)
        for r in rows:
            print("   %s  %s  %s" % (_id(r), r["session"][:8], _short(r["text"], 70)),
                  file=sys.stderr)
        raise SystemExit(2)
    return rows[0]


def _raw(path, off):
    try:
        with open(path, "rb") as fh:
            fh.seek(off)
            return json.loads(fh.readline())
    except Exception:
        return None


def _print_block(d, show_think=True):
    role = d.get("message", {}).get("role") or d.get("type")
    c = d.get("message", {}).get("content")
    if isinstance(c, str):
        print(c)
        return
    for b in c or []:
        t = b.get("type")
        if t == "text":
            print(b.get("text"))
        elif t == "thinking" and show_think:
            print(_color("· thinking ·", "2"))
            print(b.get("thinking"))
        elif t == "tool_use":
            print(_color("→ %s" % b.get("name"), "36"))
            print(json.dumps(b.get("input"), indent=1, ensure_ascii=False)[:6000])
        elif t == "tool_result":
            print(_color("← result", "36"))
            print(b.get("content") if isinstance(b.get("content"), str)
                  else json.dumps(b.get("content"), ensure_ascii=False)[:6000])


def cmd_show(a):
    conn = db(create=False)
    r = _resolve(conn, a.id)
    d = _raw(r["file"], r["off"])
    print(_color("%s  %s  %s·%s" % (r["ts"], _proj(r), r["session"][:8], _role(r)), "1"))
    if d:
        _print_block(d, a.thinking)
    else:
        print(r["text"])
    if a.context:
        peers = conn.execute(
            "SELECT * FROM rec WHERE file=? AND session=? AND role!='meta' "
            "AND ord BETWEEN ? AND ? ORDER BY ord, block",
            (r["file"], r["session"], r["ord"] - a.context, r["ord"] + a.context)).fetchall()
        print(_color("\n--- %d surrounding ---" % len(peers), "2"))
        for p in peers:
            if p["id"] == r["id"]:
                continue
            print("\n" + _color("%s  %s  %s" % (p["ts"], _role(p), _kind(p)), "1"))
            print(_short(p["text"], 1200))
    return 0


# ------------------------------------------------------------- sessions

def cmd_path(_a):
    print(DB)
    return 0


def cmd_sessions(a):
    conn = db(create=False)
    where, params = [], []
    if a.project:
        where.append("(%s)" % " OR ".join("r.project LIKE ? OR r.pdir LIKE ?" for _ in a.project))
        for p in a.project:
            params += ["%" + p + "%", "%" + p + "%"]
    if a.since:
        where.append("r.ts >= ?")
        params.append(time_bound(a.since))
    sql = ("SELECT r.session, count(*) n, min(r.ts) t0, max(r.ts) t1, "
           "max(r.agent) agent FROM rec r " + ("WHERE " + " AND ".join(where) if where else "") +
           " GROUP BY r.session ORDER BY t1 DESC LIMIT ?")
    rows = conn.execute(sql, params + [a.limit]).fetchall()
    sess = {x["session"]: dict(x) for x in conn.execute("SELECT * FROM sess")}
    for r in rows:
        s = sess.get(r["session"]) or {}
        title = s.get("title") or s.get("agent_title") or s.get("ai_title") or ""
        print("%s  %-6s %5d  %s  %s" % (
            r["session"][:8], (s.get("project") or "").split("/")[-1][:18] or "?",
            r["n"], _short(title, 60), (r["t1"] or "")[:10]))
    return 0


def cmd_stats(a):
    conn = db(create=False)
    n, size = conn.execute("SELECT count(*), sum(nchar) FROM rec").fetchone()
    nf = conn.execute("SELECT count(*) FROM files").fetchone()[0]
    print("records: %-10d text: %.1f MB  files: %d  db: %.1f MB" %
          (n, (size or 0) / 1e6, nf, DB.stat().st_size / 1e6 if DB.exists() else 0))
    for title, sql in [
        ("by kind", "SELECT kind, count(*) c FROM rec GROUP BY kind ORDER BY c DESC"),
        ("by tool", "SELECT tool, count(*) c FROM rec WHERE tool IS NOT NULL GROUP BY tool ORDER BY c DESC LIMIT 15"),
        ("by project", "SELECT project, count(*) c FROM rec GROUP BY project ORDER BY c DESC LIMIT 12"),
        ("by agent", "SELECT agent, count(*) c FROM rec WHERE agent IS NOT NULL GROUP BY agent ORDER BY c DESC LIMIT 12"),
        ("by role", "SELECT role, count(*) c FROM rec GROUP BY role ORDER BY c DESC"),
        ("by agent type", "SELECT agent_type, count(*) c FROM rec WHERE agent_type IS NOT NULL GROUP BY agent_type ORDER BY c DESC LIMIT 10"),
    ]:
        print("\n" + title)
        for r in conn.execute(sql):
            v = str(r[0])
            v = ("…" + v[-38:]) if len(v) > 39 else v
            print("  %-40s %8d" % (v, r[1]))
    return 0


# ----------------------------------------------------------------- main

def add_filters(p):
    p.add_argument("--project", "-p", action="append", help="project path substring (repeatable)")
    p.add_argument("--cwd", action="append")
    p.add_argument("--session", "-s", action="append", help="session id prefix")
    p.add_argument("--branch")
    p.add_argument("--role", action="append", choices=["user", "assistant", "meta", "system"])
    p.add_argument("--kind", "--type", dest="kind", action="append",
                   choices=["prompt", "text", "thinking", "tool_use", "tool_result", "system"])
    p.add_argument("--tool", "-t", action="append", help="Bash, Edit, Read, Grep, Agent, ...")
    p.add_argument("--agent", action="append", help="subagent name")
    p.add_argument("--agent-type", action="append", dest="agent_type")
    p.add_argument("--sidechain", action="store_true", default=None,
                   help="only subagent transcripts (--main for the opposite)")
    p.add_argument("--main", action="store_true", help="only main-thread records")
    p.add_argument("--since", help="2026-11-01 or -7d/-12h")
    p.add_argument("--until")
    p.add_argument("--mentions", action="append", help="text contains this substring")
    p.add_argument("--user-type", action="append", dest="user_type",
                   choices=["external", "internal"])
    p.add_argument("--include-meta", action="store_true", help="also search injected meta")
    p.add_argument("--limit", "-n", type=int, default=20)
    p.add_argument("--offset", type=int, default=0)
    p.add_argument("--json", action="store_true")
    p.add_argument("--count", action="store_true")
    p.add_argument("--jobs", type=int, default=min(4, os.cpu_count() or 4))


EXAMPLES = """examples:
  cs "borrow law"                bm25 over every transcript
  cs "gate" -p avra -t Bash      one project, one tool (case-insensitive)
  cs "why is" --kind prompt      the user's own words only
  cs "lane" --agent lane-b2      what a named subagent said
  cs "presize" --since -2d       recent only (-3h, -12d, 2026-12-01)
  cs "fix" --sort date --asc     oldest first
  cs -r 'ZERO_COST\.[A-Z_]+'     regex instead of bm25
  cs "x" --json --limit 100      machine output
  cs show 6c31f735 -c 2          one record in full, with neighbours
  cs sessions -p avra            sessions with their titles
  cs stats                       what is indexed
"""

COMMANDS = ("index", "search", "show", "sessions", "stats", "path", "-h", "--help")


def main(argv=None):
    argv = list(sys.argv[1:] if argv is None else argv)
    # `--since -7d` reads as an option; fold the relative form into --since=-7d
    out = []
    i = 0
    while i < len(argv):
        if argv[i] in ("--since", "--until") and i + 1 < len(argv) \
                and re.fullmatch(r"-\d+[smhdw]", argv[i + 1]):
            out.append(argv[i] + "=" + argv[i + 1])
            i += 2
            continue
        out.append(argv[i])
        i += 1
    argv = out
    if not argv or argv[0] not in COMMANDS:
        argv = ["search"] + argv
    ap = argparse.ArgumentParser(prog="cs", description=__doc__,
                                 epilog=EXAMPLES,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd")

    pi = sub.add_parser("index", help="build/update the index")
    pi.add_argument("--project", action="append")
    pi.add_argument("--jobs", type=int, default=min(4, os.cpu_count() or 4))

    ps = sub.add_parser("search", help="bm25 search (the default)")
    ps.add_argument("query", nargs="*")
    ps.add_argument("--regex", "-r", help="regular expression instead of bm25")
    ps.add_argument("--any", action="store_true", help="OR the words instead of AND")
    ps.add_argument("--sort", choices=["bm25", "date"], default="bm25")
    ps.add_argument("--asc", action="store_true")
    ps.add_argument("--no-boost", action="store_true", dest="no_boost",
                    help="rank on bm25 alone (default favours prose over tool output)")
    ps.add_argument("--no-index", action="store_true", dest="no_index",
                    help="do not refresh stale transcripts first")
    add_filters(ps)

    psh = sub.add_parser("show", help="print one record in full")
    psh.add_argument("id")
    psh.add_argument("--context", "-c", type=int, default=0)
    psh.add_argument("--thinking", action="store_true")

    pse = sub.add_parser("sessions", help="list sessions")
    pse.add_argument("--project", "-p", action="append")
    pse.add_argument("--since")
    pse.add_argument("--limit", "-n", type=int, default=40)

    sub.add_parser("stats", help="what is indexed")
    sub.add_parser("path", help="print the index path")

    a = ap.parse_args(argv)
    if a.cmd in (None, "search"):
        if not a.query and not a.regex:
            ap.print_help()
            return 0
        if getattr(a, "main", False):
            a.sidechain = False
        a.query = " ".join(a.query)
        return cmd_search(a)
    return {"index": cmd_index, "show": cmd_show, "sessions": cmd_sessions,
            "stats": cmd_stats, "path": cmd_path}[a.cmd](a)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except BrokenPipeError:
        os._exit(0)
    except KeyboardInterrupt:
        sys.exit(130)
