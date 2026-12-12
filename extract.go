package main

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// caps bounds stored text per kind; the raw line stays on disk.
var caps = map[string]int{
	"text":        8000,
	"thinking":    12000,
	"tool_use":    6000,
	"tool_result": 6000,
	"prompt":      12000,
	"system":      2000,
}

// metaTypes feed the session table only.
var metaTypes = map[string]bool{
	"agent-name": true, "custom-title": true, "ai-title": true, "summary": true,
}

type fileJob struct {
	Path      string
	Pdir      string
	Session   string
	Agent     string
	AgentType string
	Subagent  bool
	Start     int64
	Head      string
}

type fileDone struct {
	job   fileJob
	meta  metaAgg
	rows  int
	off   int64
	size  int64
	mtime float64
	head  string
	ts0   string
	ts1   string
}

type metaAgg struct {
	title, aiTitle, agentTitle, project, branch string
}

// ------------------------------------------------------------- discovery

var (
	agentHash = regexp.MustCompile(`^agent-a(.*)-[0-9a-f]{8,}$`)
	hexOnly   = regexp.MustCompile(`^[0-9a-f]{8,}$`)
	cwdIn     = regexp.MustCompile(`"cwd"\s*:\s*"([^"]+)"`)
)

func discover(e Env, projects []string) ([]fileJob, error) {
	entries, err := os.ReadDir(e.Projects)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var dirs []string
	for _, en := range entries {
		if !en.IsDir() {
			continue
		}
		if len(projects) > 0 && !matchesAny(en.Name(), projects) {
			continue
		}
		dirs = append(dirs, filepath.Join(e.Projects, en.Name()))
	}
	sort.Strings(dirs)

	var jobs []fileJob
	for _, dir := range dirs {
		pdir := filepath.Base(dir)
		mains, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
		sort.Strings(mains)
		for _, f := range mains {
			jobs = append(jobs, fileJob{
				Path: f, Pdir: pdir, Session: strings.TrimSuffix(filepath.Base(f), ".jsonl"),
			})
		}
		subs, _ := filepath.Glob(filepath.Join(dir, "*", "subagents", "*.jsonl"))
		sort.Strings(subs)
		for _, f := range subs {
			stem := strings.TrimSuffix(filepath.Base(f), ".jsonl")
			agent := ""
			if m := agentHash.FindStringSubmatch(stem); m != nil && !hexOnly.MatchString(m[1]) {
				agent = m[1]
			}
			agentType := "custom"
			if meta, err := os.ReadFile(strings.TrimSuffix(f, ".jsonl") + ".meta.json"); err == nil {
				var m struct {
					AgentType string `json:"agentType"`
					IsBuiltIn bool   `json:"isBuiltIn"`
				}
				if json.Unmarshal(meta, &m) == nil {
					if m.AgentType != "" {
						agent = m.AgentType
					}
					if m.IsBuiltIn {
						agentType = "builtin"
					}
				}
			}
			jobs = append(jobs, fileJob{
				Path:      f,
				Pdir:      pdir,
				Session:   filepath.Base(filepath.Dir(filepath.Dir(f))),
				Agent:     agent,
				AgentType: agentType,
				Subagent:  true,
			})
		}
	}
	return jobs, nil
}

func matchesAny(s string, pats []string) bool {
	for _, p := range pats {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func rootCwd(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 256<<10)
	n, _ := f.Read(buf)
	if m := cwdIn.FindSubmatch(buf[:n]); m != nil {
		return string(m[1])
	}
	return ""
}

func decodePdir(name string) string {
	return "/" + strings.ReplaceAll(strings.TrimPrefix(name, "-"), "-", "/")
}

func headOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 64)
	n, _ := f.Read(buf)
	return fmt.Sprintf("%x", buf[:n])
}

// ---------------------------------------------------------------- index

type storedFile struct {
	Size  int64
	Mtime float64
	Off   int64
	Head  string
}

func jobsFor(files []fileJob, existing map[string]storedFile) []fileJob {
	var out []fileJob
	for _, f := range files {
		st, err := os.Stat(f.Path)
		if err != nil {
			continue
		}
		old, seen := existing[f.Path]
		if !seen {
			out = append(out, f)
			continue
		}
		if st.Size() == old.Size && abs(float64(st.ModTime().UnixNano())/1e9-old.Mtime) < 0.001 {
			continue
		}
		if st.Size() > old.Off && headOf(f.Path) == old.Head {
			f.Start = old.Off
		}
		out = append(out, f)
	}
	return out
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

type event struct {
	rows [][]any
	fin  *fileDone
	err  error
}

func runIndex(e Env, projects []string, workers int, quiet bool) error {
	files, err := discover(e, projects)
	if err != nil {
		return err
	}
	db := mustDB(e, true)
	existing := map[string]storedFile{}
	rows, err := db.Query(`SELECT path, size, mtime, off, head FROM files`)
	if err != nil {
		_ = db.Close()
		return err
	}
	for rows.Next() {
		var p string
		var f storedFile
		if err := rows.Scan(&p, &f.Size, &f.Mtime, &f.Off, &f.Head); err != nil {
			_ = db.Close()
			return err
		}
		existing[p] = f
	}
	_ = rows.Close()

	if len(projects) == 0 {
		present := map[string]bool{}
		for _, f := range files {
			present[f.Path] = true
		}
		for p := range existing {
			if present[p] {
				continue
			}
			if _, err := db.Exec(`DELETE FROM rec WHERE file=?`, p); err != nil {
				_ = db.Close()
				return err
			}
			if _, err := db.Exec(`DELETE FROM files WHERE path=?`, p); err != nil {
				_ = db.Close()
				return err
			}
			delete(existing, p)
		}
	}

	jobs := jobsFor(files, existing)
	if len(jobs) == 0 {
		_ = db.Close()
		if !quiet {
			fmt.Fprintf(os.Stderr, "index up to date: %d files\n", len(files))
		}
		return nil
	}
	if workers < 1 {
		workers = 1
	}
	started := time.Now()
	if !quiet {
		fmt.Fprintf(os.Stderr, "indexing %d/%d files...\n", len(jobs), len(files))
	}

	// Stale rows for the files about to be rewritten go first, so workers
	// only ever append.
	for _, j := range jobs {
		var err error
		if j.Start == 0 {
			_, err = db.Exec(`DELETE FROM rec WHERE file=?`, j.Path)
		} else {
			_, err = db.Exec(`DELETE FROM rec WHERE file=? AND off>=?`, j.Path, j.Start)
		}
		if err != nil {
			_ = db.Close()
			return err
		}
	}

	work := make(chan fileJob)
	events := make(chan event, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range work {
				extractFile(e, j, func(ev event) { events <- ev })
			}
		}()
	}
	go func() {
		for _, j := range jobs {
			work <- j
		}
		close(work)
	}()
	go func() {
		wg.Wait()
		close(events)
	}()

	insert, err := db.Prepare(`INSERT OR IGNORE INTO rec(
		session,project,pdir,cwd,branch,ts,ord,uid,block,role,kind,usertype,tool,
		agent,agent_type,sidechain,text,nchar,file,off)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		_ = db.Close()
		return err
	}
	defer func() { _ = insert.Close() }()

	done, total := 0, 0
	for ev := range events {
		if ev.err != nil {
			fmt.Fprintf(os.Stderr, "cs: %v\n", ev.err)
			continue
		}
		if len(ev.rows) > 0 {
			total += len(ev.rows)
			if err := writeRows(db, insert, ev.rows); err != nil {
				fmt.Fprintf(os.Stderr, "cs: %v\n", err)
			}
		}
		if ev.fin != nil {
			if err := writeDone(db, ev.fin); err != nil {
				fmt.Fprintf(os.Stderr, "cs: %v\n", err)
			}
			done++
			if !quiet && (done%10 == 0 || done == len(jobs)) {
				fmt.Fprintf(os.Stderr, "  %d/%d files, %d rows, %.0fs\n",
					done, len(jobs), total, time.Since(started).Seconds())
			}
		}
	}

	if _, err := db.Exec(`INSERT INTO rec_fts(rec_fts) VALUES('optimize')`); err != nil {
		_ = db.Close()
		return err
	}
	_ = db.Close()
	if !quiet {
		fmt.Fprintf(os.Stderr, "indexed %d rows in %.1fs\n", total, time.Since(started).Seconds())
	}
	return nil
}

func writeRows(db *sql.DB, insert *sql.Stmt, rows [][]any) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	st := tx.Stmt(insert)
	for _, r := range rows {
		if _, err := st.Exec(r...); err != nil {
			_ = st.Close()
			_ = tx.Rollback()
			return err
		}
	}
	_ = st.Close()
	return tx.Commit()
}

func writeDone(db *sql.DB, f *fileDone) error {
	m := f.meta
	_, err := db.Exec(`INSERT INTO sess(session,title,ai_title,agent_title,project,branch,first_ts,last_ts)
		VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(session) DO UPDATE SET
		title=COALESCE(excluded.title,sess.title),
		ai_title=COALESCE(excluded.ai_title,sess.ai_title),
		agent_title=COALESCE(excluded.agent_title,sess.agent_title),
		project=COALESCE(excluded.project,sess.project),
		branch=COALESCE(excluded.branch,sess.branch),
		first_ts=COALESCE(min(sess.first_ts,excluded.first_ts),excluded.first_ts,sess.first_ts),
		last_ts=COALESCE(max(sess.last_ts,excluded.last_ts),excluded.last_ts,sess.last_ts)`,
		f.job.Session, null(m.title), null(m.aiTitle), null(m.agentTitle),
		null(m.project), null(m.branch), null(f.ts0), null(f.ts1))
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO files(path,size,mtime,off,head,indexed,rows) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(path) DO UPDATE SET size=excluded.size,mtime=excluded.mtime,
		off=excluded.off,head=excluded.head,indexed=excluded.indexed,rows=excluded.rows`,
		f.job.Path, f.size, f.mtime, f.off, f.head, nowStamp(), f.rows)
	return err
}

// -------------------------------------------------------------- extract

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Name      string          `json:"name"`
	ID        string          `json:"id"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   bool            `json:"is_error"`
	Input     json.RawMessage `json:"input"`
	Content   json.RawMessage `json:"content"`
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type line struct {
	Type      string  `json:"type"`
	Timestamp string  `json:"timestamp"`
	Cwd       string  `json:"cwd"`
	GitBranch string  `json:"gitBranch"`
	UUID      string  `json:"uuid"`
	UserType  string  `json:"userType"`
	IsMeta    bool    `json:"isMeta"`
	Message   message `json:"message"`

	raw []byte
}

// fastType reads the record kind without parsing the whole line, so a
// multi-megabyte request blob is skipped for its first bytes alone.
func fastType(b []byte) string {
	const key = `"type"`
	for off := 0; off < len(b); {
		i := bytes.Index(b[off:], []byte(key))
		if i < 0 {
			return ""
		}
		i += off
		k := i + len(key)
		for k < len(b) && (b[k] == ' ' || b[k] == '\t' || b[k] == ':') {
			k++
		}
		if k < len(b) && b[k] == '"' {
			k++
			j := k
			for j < len(b) && b[j] != '"' {
				j++
			}
			if v := string(b[k:j]); knownType(v) {
				return v
			}
		}
		off = i + len(key)
	}
	return ""
}

// knownType is the set of records the index keeps: everything else in a
// transcript is machinery (request blobs, hooks, state) and is skipped.
func knownType(t string) bool {
	switch t {
	case "user", "assistant", "summary", "custom-title", "ai-title", "agent-name":
		return true
	}
	return false
}

// cut keeps n characters, counting runes as the transcripts do.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// extractFile reads one transcript and streams row batches to the writer.
func extractFile(e Env, j fileJob, emit func(event)) {
	f, err := os.Open(j.Path)
	if err != nil {
		emit(event{err: err})
		return
	}
	defer func() { _ = f.Close() }()

	project := rootCwd(j.Path)
	if project == "" {
		project = decodePdir(j.Pdir)
	}
	fin := &fileDone{job: j, meta: metaAgg{project: project}}
	if st, err := f.Stat(); err == nil {
		fin.size, fin.mtime = st.Size(), float64(st.ModTime().UnixNano())/1e9
	}
	if j.Start == 0 {
		fin.head = headOf(j.Path)
	}

	tools := map[string]string{}
	var batch [][]any
	off := j.Start
	ord := 0
	flush := func() {
		if len(batch) == 0 {
			return
		}
		emit(event{rows: batch})
		batch = nil
	}
	if _, err := f.Seek(j.Start, io.SeekStart); err != nil {
		emit(event{err: err})
		return
	}
	r := bufio.NewReaderSize(f, 1<<16)

	// add records one content block; blockNo keeps uid unique per message.
	add := func(d *line, ts, project, role, kind, text, tool string, blockNo int) {
		if text == "" {
			return
		}
		full := text
		if c := caps[kind]; c > 0 {
			text = cut(text, c)
		}
		uid := d.UUID
		if uid == "" {
			uid = fmt.Sprintf("L%d", ord)
		}
		if blockNo > 0 {
			uid = fmt.Sprintf("%s#%d", uid, blockNo)
		}
		sidechain := 0
		if j.Subagent {
			sidechain = 1
		}
		batch = append(batch, []any{
			null(j.Session), null(project), null(j.Pdir), null(d.Cwd),
			null(d.GitBranch), null(ts), ord, uid, blockNo,
			role, kind, null(d.UserType), null(tool),
			null(j.Agent), null(j.AgentType), sidechain,
			text, utf8.RuneCountInString(full), j.Path, off - int64(len(d.raw)),
		})
		fin.rows++
		if ts != "" {
			if fin.ts0 == "" || ts < fin.ts0 {
				fin.ts0 = ts
			}
			if ts > fin.ts1 {
				fin.ts1 = ts
			}
		}
	}

	for {
		raw, err := r.ReadBytes('\n')
		if err != nil {
			break // a live write mid-line: leave it for the next run
		}
		off += int64(len(raw))
		ord++
		t := fastType(raw)
		if t == "" {
			continue
		}
		if metaTypes[t] {
			noteMeta(&fin.meta, t, raw)
			continue
		}
		if t != "user" && t != "assistant" {
			continue
		}
		var d line
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		d.raw = raw
		role := d.Message.Role
		if role == "" {
			role = t
		}
		if d.IsMeta && role == "user" {
			role = "meta"
		}
		var ts string
		if len(d.Timestamp) >= 19 {
			ts = d.Timestamp[:19]
		}
		if n := len(d.Message.Content); n > 0 && d.Message.Content[0] == '"' {
			var text string
			if json.Unmarshal(d.Message.Content, &text) == nil {
				kind := "text"
				if role == "user" || role == "meta" {
					kind = "prompt"
				}
				add(&d, ts, project, role, kind, text, "", 0)
			}
		} else if len(d.Message.Content) > 0 {
			var blocks []block
			if json.Unmarshal(d.Message.Content, &blocks) == nil {
				for i, b := range blocks {
					kind, text, tool := blockText(b, tools)
					if kind == "" || text == "" {
						continue
					}
					add(&d, ts, project, role, kind, text, tool, i)
				}
			}
		}
		if len(batch) >= 1000 {
			flush()
		}
	}
	flush()
	fin.off = off
	emit(event{fin: fin})
}

func blockText(b block, tools map[string]string) (kind, text, tool string) {
	switch b.Type {
	case "text":
		return "text", b.Text, ""
	case "thinking":
		return "thinking", b.Thinking, ""
	case "tool_use":
		in := string(b.Input)
		if in == "" {
			in = "null"
		}
		if b.ID != "" {
			tools[b.ID] = b.Name
		}
		return "tool_use", b.Name + " " + in, b.Name
	case "tool_result":
		t := tools[b.ToolUseID]
		s := toolResultText(b.Content)
		if b.IsError {
			s = "[error] " + s
		}
		return "tool_result", s, t
	}
	return "", "", ""
}

func toolResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if raw[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		return ""
	}
	var parts []struct {
		Text    string `json:"text"`
		Content string `json:"content"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var sb strings.Builder
	for i, p := range parts {
		if i > 0 {
			sb.WriteByte('\n')
		}
		if p.Text != "" {
			sb.WriteString(p.Text)
		} else {
			sb.WriteString(p.Content)
		}
	}
	return sb.String()
}

// ------------------------------------------------------------- meta read

func noteMeta(m *metaAgg, kind string, b []byte) {
	var d struct {
		CustomTitle string `json:"customTitle"`
		AiTitle     string `json:"aiTitle"`
		AgentName   string `json:"agentName"`
		Summary     string `json:"summary"`
		GitBranch   string `json:"gitBranch"`
	}
	if json.Unmarshal(b, &d) != nil {
		return
	}
	switch kind {
	case "custom-title":
		m.title = d.CustomTitle
	case "ai-title":
		m.aiTitle = d.AiTitle
	case "agent-name":
		m.agentTitle = d.AgentName
	case "summary":
		if m.aiTitle == "" {
			m.aiTitle = d.Summary
		}
	}
	if m.branch == "" {
		m.branch = d.GitBranch
	}
}
