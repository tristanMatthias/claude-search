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
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"user","uuid":"u1","sessionId":"s","timestamp":"2026-12-01T10:00:00.000Z","cwd":"/w/proj","userType":"external","message":{"role":"user","content":"hello zenobia prompt"}}`,
		`{"type":"assistant","uuid":"u2","timestamp":"2026-12-01T10:00:05.000Z","cwd":"/w/proj","message":{"role":"assistant","content":[{"type":"text","text":"zenobia answer"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"echo zenobia"}}]}}`,
		`{"type":"user","uuid":"u3","timestamp":"2026-12-01T10:00:09.000Z","cwd":"/w/proj","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"zenobia output"}]}}`,
		`{"type":"custom-title","customTitle":"zenobia session","sessionId":"s"}`,
		`{"type":"api-request-blob","hash":"x","message":{"role":"user","content":[{"type":"text","text":"` + strings.Repeat("blob ", 500) + `"}]}}`,
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func openTest(t *testing.T, root string) *Env {
	t.Helper()
	return &Env{Projects: root, DB: filepath.Join(root, "idx.sqlite3")}
}

func countKind(t *testing.T, e *Env, where string, args ...any) int {
	t.Helper()
	db := mustDB(*e, false)
	defer db.Close()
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
	defer db.Close()
	var uid, project, title string
	db.QueryRow(`SELECT uid FROM rec WHERE kind='tool_use'`).Scan(&uid)
	if uid != "u2#1" {
		t.Errorf("uid = %q, want u2#1", uid)
	}
	db.QueryRow(`SELECT project FROM rec WHERE kind='prompt'`).Scan(&project)
	if project != "/w/proj" {
		t.Errorf("project = %q, want /w/proj", project)
	}
	db.QueryRow(`SELECT title FROM sess WHERE session='s'`).Scan(&title)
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
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(more[:40]) // half a line: consumed on the next pass
	f.Close()
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if got := countKind(t, e, ""); got != before {
		t.Fatalf("partial line indexed: %d -> %d", before, got)
	}
	f, _ = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(more[40:])
	f.Close()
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
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "agent-alane-b2-0123456789abcdef.jsonl"),
		[]byte(`{"type":"user","uuid":"a1","timestamp":"2026-12-01T10:00:00.000Z","message":{"role":"user","content":"lane words"}}`+"\n"), 0o644)
	os.WriteFile(filepath.Join(sub, "agent-alane-b2-0123456789abcdef.meta.json"),
		[]byte(`{"agentType":"lane-b2","isBuiltIn":false}`), 0o644)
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
	os.MkdirAll(dir, 0o755)
	rec := map[string]any{
		"type": "user", "uuid": "u1", "timestamp": "2026-12-01T10:00:00.000Z",
		"message": map[string]any{"role": "user", "content": long},
	}
	b, _ := json.Marshal(rec)
	os.WriteFile(filepath.Join(dir, "s.jsonl"), append(b, '\n'), 0o644)
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	db := mustDB(*e, false)
	defer db.Close()
	var text string
	var nchar int
	db.QueryRow(`SELECT text, nchar FROM rec`).Scan(&text, &nchar)
	if len([]rune(text)) != 12000 {
		t.Errorf("stored %d chars, want cap 12000", len([]rune(text)))
	}
	if nchar != 12000 {
		t.Errorf("nchar = %d", nchar)
	}
}
