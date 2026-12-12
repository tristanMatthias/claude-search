package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixture writes one transcript with every shape the index extracts.
func fixture(t *testing.T, root, pdir, name string) string {
	t.Helper()
	dir := filepath.Join(root, pdir)
	mkdirAll(t, dir)
	lines := []string{
		`{"type":"user","uuid":"u1","sessionId":"s","timestamp":"2026-12-01T10:00:00.000Z","cwd":"/w/proj","userType":"external","message":{"role":"user","content":"hello zenobia prompt"}}`,
		`{"type":"assistant","uuid":"u2","timestamp":"2026-12-01T10:00:05.000Z","cwd":"/w/proj","message":{"role":"assistant","content":[{"type":"text","text":"zenobia answer"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"echo zenobia"}}]}}`,
		`{"type":"user","uuid":"u3","timestamp":"2026-12-01T10:00:09.000Z","cwd":"/w/proj","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"zenobia output"}]}}`,
		`{"type":"custom-title","customTitle":"zenobia session","sessionId":"s"}`,
		`{"type":"api-request-blob","hash":"x","message":{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("blob ", 500) + `"}]}}`,
	}
	path := filepath.Join(dir, name)
	writeFile(t, path, []byte(strings.Join(lines, "\n")+"\n"))
	return path
}

func openTest(t *testing.T, root string) *Env {
	t.Helper()
	return &Env{Projects: root, DB: filepath.Join(root, "idx.sqlite3")}
}

func countKind(t *testing.T, e *Env, where string, args ...any) int {
	t.Helper()
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	var n int
	q := `SELECT count(*) FROM rec r`
	if where != "" {
		q += " WHERE " + where
	}
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestExtractEveryBlockShape(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "-w-proj", "s.jsonl")
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		where string
		want  int
	}{
		{"kind='prompt'", 1},
		{"kind='text'", 1},
		{"kind='tool_use' AND tool='Bash'", 1},
		{"kind='tool_result' AND tool='Bash'", 1},
	} {
		got := countKind(t, e, c.where)
		if got != c.want {
			t.Errorf("%s: got %d, want %d", c.where, got, c.want)
		}
	}
	// the blob record is machinery and never becomes a row
	if n := countKind(t, e, "kind='text' OR kind='prompt'"); n != 2 {
		t.Errorf("blob record leaked: %d rows", n)
	}
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	var uid, project, title string
	scanOne(t, db.QueryRow(`SELECT uid FROM rec WHERE kind='tool_use'`), &uid)
	if uid != "u2#1" {
		t.Errorf("uid = %q, want u2#1", uid)
	}
	scanOne(t, db.QueryRow(`SELECT project FROM rec WHERE kind='prompt'`), &project)
	if project != "/w/proj" {
		t.Errorf("project = %q, want /w/proj", project)
	}
	scanOne(t, db.QueryRow(`SELECT title FROM sess WHERE session='s'`), &title)
	if title != "zenobia session" {
		t.Errorf("title = %q", title)
	}
}

func TestIndexAppendsWithoutDuplicates(t *testing.T) {
	root := t.TempDir()
	path := fixture(t, root, "-w-proj", "s.jsonl")
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	before := countKind(t, e, "")

	more := `{"type":"user","uuid":"u9","timestamp":"2026-12-01T11:00:00.000Z","cwd":"/w/proj","message":{"role":"user","content":"zenobia follows"}}` + "\n"
	appendTo(t, path, more[:40]) // half a line: consumed on the next pass
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if got := countKind(t, e, ""); got != before {
		t.Fatalf("partial line indexed: %d -> %d", before, got)
	}
	appendTo(t, path, more[40:])
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if got := countKind(t, e, ""); got != before+1 {
		t.Errorf("resumed append: %d -> %d, want %d", before, got, before+1)
	}
	// a second full pass over an unchanged tree changes nothing
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if got := countKind(t, e, ""); got != before+1 {
		t.Errorf("reindex duplicated rows: %d", got)
	}
}

func TestRemovedTranscriptIsPurged(t *testing.T) {
	root := t.TempDir()
	path := fixture(t, root, "-w-proj", "s.jsonl")
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if n := countKind(t, e, ""); n != 0 {
		t.Errorf("deleted transcript still indexed: %d rows", n)
	}
}

func TestSubagentNameAndType(t *testing.T) {
	root := t.TempDir()
	pdir := filepath.Join(root, "-w-proj")
	sub := filepath.Join(pdir, "sess", "subagents")
	mkdirAll(t, sub)
	writeFile(t, filepath.Join(sub, "agent-alane-b2-0123456789abcdef.jsonl"),
		[]byte(`{"type":"user","uuid":"a1","timestamp":"2026-12-01T10:00:00.000Z","message":{"role":"user","content":"lane words"}}`+"\n"))
	writeFile(t, filepath.Join(sub, "agent-alane-b2-0123456789abcdef.meta.json"),
		[]byte(`{"agentType":"lane-b2","isBuiltIn":false}`))
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if n := countKind(t, e, "agent='lane-b2' AND agent_type='custom' AND sidechain=1 AND session='sess'"); n != 1 {
		t.Errorf("subagent row missing: %d", n)
	}
}

func TestCapsCountCharacters(t *testing.T) {
	long := strings.Repeat("é", 12000)
	root := t.TempDir()
	dir := filepath.Join(root, "-w-proj")
	mkdirAll(t, dir)
	rec := map[string]any{
		"type": "user", "uuid": "u1", "timestamp": "2026-12-01T10:00:00.000Z",
		"message": map[string]any{"role": "user", "content": long},
	}
	b, _ := json.Marshal(rec)
	writeFile(t, filepath.Join(dir, "s.jsonl"), append(b, '\n'))
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	var text string
	var nchar int
	scanOne(t, db.QueryRow(`SELECT text, nchar FROM rec`), &text, &nchar)
	if len([]rune(text)) != 12000 {
		t.Errorf("stored %d chars, want cap 12000", len([]rune(text)))
	}
	if nchar != 12000 {
		t.Errorf("nchar = %d", nchar)
	}
}

func TestFastType(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string
	}{
		{`{"type":"user"}`, "user"},
		{`{"type": "assistant"}`, "assistant"},
		{`{"message":{"content":[{"type":"text","text":"\"type\":\"assistant\""}]},"type":"user"}`, "user"},
		{`{"type":"api-request-blob","message":{}}`, ""},
		{`{"parentUuid":null,"isSidechain":false,"type":"user"}`, "user"},
		{`{"type":"custom-title","customTitle":"x"}`, "custom-title"},
		{`{"message":"no type here"}`, ""},
		{``, ""},
	} {
		if got := fastType([]byte(c.in)); got != c.want {
			t.Errorf("fastType(%s) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestToolResultShapes(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-w-proj")
	mkdirAll(t, dir)
	lines := []string{
		`{"type":"assistant","uuid":"a1","timestamp":"2026-12-01T10:00:00.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t9","name":"Grep","input":{"pattern":"x"}}]}}`,
		`{"type":"user","uuid":"a2","timestamp":"2026-12-01T10:00:01.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t9","content":[{"type":"text","text":"line one"},{"type":"text","text":"line two"}]}]}}`,
		`{"type":"user","uuid":"a3","timestamp":"2026-12-01T10:00:02.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t9","is_error":true,"content":"boom"}]}}`,
	}
	writeFile(t, filepath.Join(dir, "s.jsonl"), []byte(strings.Join(lines, "\n")+"\n"))
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	var text string
	scanOne(t, db.QueryRow(`SELECT text FROM rec WHERE uid='a2'`), &text)
	if text != "line one\nline two" {
		t.Errorf("list content = %q", text)
	}
	scanOne(t, db.QueryRow(`SELECT text FROM rec WHERE uid='a3'`), &text)
	if text != "[error] boom" {
		t.Errorf("error content = %q", text)
	}
	if n := countKind(t, e, "kind='tool_result' AND tool='Grep'"); n != 2 {
		t.Errorf("tool name not carried to results: %d", n)
	}
}

func TestMetaTitlesAndBranch(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-w-proj")
	mkdirAll(t, dir)
	lines := []string{
		`{"type":"user","uuid":"m1","timestamp":"2026-12-01T10:00:00.000Z","gitBranch":"feat/x","message":{"role":"user","content":"hi"}}`,
		`{"type":"ai-title","aiTitle":"generated title","sessionId":"s"}`,
		`{"type":"summary","summary":"older summary","leafUuid":"m1"}`,
	}
	writeFile(t, filepath.Join(dir, "s.jsonl"), []byte(strings.Join(lines, "\n")+"\n"))
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	var ai, branch string
	scanOne(t, db.QueryRow(`SELECT ai_title FROM sess WHERE session='s'`), &ai)
	if ai != "generated title" {
		t.Errorf("ai title = %q", ai)
	}
	scanOne(t, db.QueryRow(`SELECT branch FROM rec WHERE uid='m1'`), &branch)
	if branch != "feat/x" {
		t.Errorf("branch = %q", branch)
	}
}

func TestUnnamedAgentWithoutMeta(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "-w-proj", "sess", "subagents")
	mkdirAll(t, sub)
	rec := `{"type":"user","uuid":"z1","timestamp":"2026-12-01T10:00:00.000Z","message":{"role":"user","content":"anonymous"}}` + "\n"
	writeFile(t, filepath.Join(sub, "agent-a0123456789abcdef.jsonl"), []byte(rec))
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if n := countKind(t, e, "agent IS NULL AND sidechain=1"); n != 1 {
		t.Errorf("unnamed agent row = %d", n)
	}
}

func TestMalformedAndUnterminatedLines(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-w-proj")
	mkdirAll(t, dir)
	body := "not json\n" +
		`{"type":"user","uuid":"ok1","timestamp":"2026-12-01T10:00:00.000Z","message":{"role":"user","content":"kept"}}` + "\n" +
		`{"type":"user","uuid":"ok2","timestamp":"2026-12-01T10:00:01.000Z","message":{"role":"user","content":"no newline"}}`
	writeFile(t, filepath.Join(dir, "s.jsonl"), []byte(body))
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if n := countKind(t, e, ""); n != 1 {
		t.Fatalf("rows = %d, want only the complete line", n)
	}
	appendTo(t, filepath.Join(dir, "s.jsonl"), "\n")
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if n := countKind(t, e, ""); n != 2 {
		t.Errorf("terminated line not picked up: %d", n)
	}
}

func TestRewrittenTranscriptReplacesItsRows(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "-w-proj")
	mkdirAll(t, dir)
	path := filepath.Join(dir, "s.jsonl")
	big := `{"type":"user","uuid":"r1","timestamp":"2026-12-01T10:00:00.000Z","message":{"role":"user","content":"` + strings.Repeat("a", 200) + `"}}` + "\n"
	writeFile(t, path, []byte(big))
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	small := `{"type":"user","uuid":"r2","timestamp":"2026-12-01T11:00:00.000Z","message":{"role":"user","content":"rewritten"}}` + "\n"
	writeFile(t, path, []byte(small))
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	var uid string
	scanOne(t, db.QueryRow(`SELECT uid FROM rec`), &uid)
	if uid != "r2" {
		t.Errorf("rewritten file kept %q", uid)
	}
}

func TestScopedIndexLeavesOtherProjects(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "-w-a", "a.jsonl")
	fixture(t, root, "-w-b", "b.jsonl")
	e := openTest(t, root)
	if err := runIndex(*e, []string{"-w-a"}, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := runIndex(*e, []string{"-w-b"}, 1, true); err != nil {
		t.Fatal(err)
	}
	if n := countKind(t, e, "pdir='-w-a'"); n == 0 {
		t.Error("a scoped run purged another project's rows")
	}
	if n := countKind(t, e, "pdir='-w-b'"); n == 0 {
		t.Error("b was not indexed")
	}
}

func TestJobsFor(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	writeFile(t, path, []byte(strings.Repeat("x", 100)))
	st, _ := os.Stat(path)
	head := headOf(path)
	files := []fileJob{{Path: path}}

	if got := jobsFor(files, nil); len(got) != 1 || got[0].Start != 0 {
		t.Errorf("new file job = %+v", got)
	}
	same := map[string]storedFile{path: {Size: st.Size(), Mtime: float64(st.ModTime().UnixNano()) / 1e9, Off: st.Size(), Head: head}}
	if got := jobsFor(files, same); len(got) != 0 {
		t.Errorf("unchanged file requeued: %+v", got)
	}
	writeFile(t, path, []byte(strings.Repeat("x", 100)+"yy"))
	if got := jobsFor(files, same); len(got) != 1 || got[0].Start != st.Size() {
		t.Errorf("appended file job = %+v", got)
	}
	writeFile(t, path, []byte(strings.Repeat("x", 100))) // same size, new mtime
	changed := map[string]storedFile{path: {Size: st.Size(), Mtime: 1, Off: st.Size(), Head: "deadbeef"}}
	if got := jobsFor(files, changed); len(got) != 1 || got[0].Start != 0 {
		t.Errorf("rewritten file job = %+v", got)
	}
}

func BenchmarkExtract(b *testing.B) {
	root := b.TempDir()
	dir := filepath.Join(root, "-w-proj")
	mkdirAll(b, dir)
	path := filepath.Join(dir, "s.jsonl")
	var sb strings.Builder
	for i := 0; i < 2000; i++ {
		sb.WriteString(`{"type":"assistant","uuid":"u` + string(rune('a'+i%26)) + `","timestamp":"2026-12-01T10:00:00.000Z","message":{"role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("word ", 60) + `"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}` + "\n")
	}
	writeFile(b, path, []byte(sb.String()))
	e := Env{Projects: root, DB: filepath.Join(root, "idx.sqlite3")}
	db := mustDB(e, true)
	defer func() { _ = db.Close() }()
	j := fileJob{Path: path, Pdir: "-w-proj", Session: "s"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n := 0
		extractFile(e, j, func(ev event) { n += len(ev.rows) })
		if n == 0 {
			b.Fatal("no rows")
		}
	}
}
