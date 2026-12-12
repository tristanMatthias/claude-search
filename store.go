// Package main implements cs: a bm25 index over Claude Code transcripts.
package main

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Env is where the transcripts and the index live.
type Env struct {
	Projects string // ~/.claude/projects
	DB       string // the sqlite file
}

func defaultEnv() Env {
	home, _ := os.UserHomeDir()
	root := os.Getenv("CLAUDE_CONFIG_DIR")
	if root == "" {
		root = filepath.Join(home, ".claude")
	}
	db := os.Getenv("CS_DB")
	if db == "" {
		cache := os.Getenv("XDG_CACHE_HOME")
		if cache == "" {
			if runtime.GOOS == "darwin" {
				cache = filepath.Join(home, "Library", "Caches")
			} else {
				cache = filepath.Join(home, ".cache")
			}
		}
		db = filepath.Join(cache, "claude-sessions", "idx.sqlite3")
	}
	return Env{Projects: filepath.Join(root, "projects"), DB: db}
}

const schema = `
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
`

// openDB opens the index, creating the schema when create is set.
func openDB(path string, create bool) (*sql.DB, error) {
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
	}
	q := url.Values{}
	q.Set("_pragma", "busy_timeout(60000)")
	if create {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
		q.Add("_pragma", "temp_store(MEMORY)")
		q.Add("_pragma", "cache_size(-64000)")
	}
	dsn := "file:" + path
	if create {
		dsn += "?" + q.Encode()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if create {
		if _, err := db.Exec(schema); err != nil {
			db.Close()
			return nil, err
		}
	}
	return db, nil
}

func mustDB(e Env, create bool) *sql.DB {
	db, err := openDB(e.DB, create)
	if err != nil {
		fatalf("%v", err)
	}
	return db
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "cs: "+format+"\n", args...)
	os.Exit(2)
}

// null keeps an empty column empty rather than a zero value.
func null(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nowStamp() float64 { return float64(time.Now().UnixNano()) / 1e9 }

func clampInt(s string, def, lo, hi int) int {
	n := def
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n); err != nil {
		return def
	}
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}
