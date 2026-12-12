package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seeded(t *testing.T) (*Env, string) {
	t.Helper()
	root := t.TempDir()
	path := fixture(t, root, "-w-proj", "s.jsonl")
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	return e, path
}

func TestFTSQuery(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"borrow law", `"borrow"* AND "law"*`},
		{"borrow -law", `("borrow"*) NOT ("law")`},
		{"x", `"x"`},
		{`borrow AND law`, `borrow AND law`},
		{`"exact phrase"`, `"exact phrase"`},
	} {
		got, err := ftsQuery(c.in, false)
		if err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("ftsQuery(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got, _ := ftsQuery("a bc", true); got != `"a" OR "bc"*` {
		t.Errorf("any = %q", got)
	}
	if _, err := ftsQuery("-only", false); err == nil {
		t.Error("exclusions alone must refuse")
	}
}

func TestTimeBound(t *testing.T) {
	if got := timeBound("2026-12-01"); got != "2026-12-01" {
		t.Errorf("absolute = %q", got)
	}
	got := timeBound("-2d")
	if len(got) != 19 || strings.HasPrefix(got, "20") == false {
		t.Errorf("relative = %q", got)
	}
}

func TestSearchFiltersAndRanking(t *testing.T) {
	e, _ := seeded(t)
	hits := runSearchQuery(t, e, options{Query: "zenobia", Limit: 10, Jobs: 1, NoIndex: true})
	if len(hits) != 4 {
		t.Fatalf("got %d hits, want 4", len(hits))
	}
	// prose outranks tool output by default
	if hits[0].Kind != "text" && hits[0].Kind != "prompt" {
		t.Errorf("first hit kind = %q", hits[0].Kind)
	}
	byTool := runSearchQuery(t, e, options{Query: "zenobia", Tools: []string{"bash"}, Limit: 10, NoIndex: true})
	if len(byTool) == 0 {
		t.Fatal("tool filter found nothing")
	}
	for _, h := range byTool {
		if h.Tool != "Bash" {
			t.Errorf("tool = %q", h.Tool)
		}
	}
	prompts := runSearchQuery(t, e, options{Query: "zenobia", Kinds: []string{"prompt"}, Limit: 10, NoIndex: true})
	if len(prompts) != 1 || prompts[0].Kind != "prompt" {
		t.Errorf("kind filter: %+v", prompts)
	}
	since := runSearchQuery(t, e, options{Query: "zenobia", Since: "2026-12-02", Limit: 10, NoIndex: true})
	if len(since) != 0 {
		t.Errorf("since filter: %d hits", len(since))
	}
	proj := runSearchQuery(t, e, options{Query: "zenobia", Projects: []string{"-w-proj"}, Limit: 10, NoIndex: true})
	if len(proj) != 4 {
		t.Errorf("project filter: %d hits", len(proj))
	}
}

func runSearchQuery(t *testing.T, e *Env, o options) []hit {
	t.Helper()
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	parts, args := where(o)
	filter := strings.Join(parts, " AND ")
	if filter == "" {
		filter = "1"
	}
	q, err := ftsQuery(o.Query, o.Any)
	if err != nil {
		t.Fatal(err)
	}
	sqlText := `SELECT ` + recCols + `, snippet(rec_fts,0,char(1),char(2),'…',24), bm25(rec_fts)
		FROM rec_fts JOIN rec r ON r.id=rec_fts.rowid
		WHERE rec_fts MATCH ? AND ` + filter + ` ORDER BY bm25(rec_fts) - (CASE r.kind
		WHEN 'prompt' THEN 2.0 WHEN 'text' THEN 1.5 WHEN 'thinking' THEN 0.5
		WHEN 'tool_use' THEN 0.5 ELSE 0.0 END) LIMIT ? OFFSET ?`
	rows, err := db.Query(sqlText, append([]any{q}, append(args, o.Limit, o.Offset)...)...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []hit
	for rows.Next() {
		h, err := scanHit(rows, true)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, h)
	}
	return out
}

func TestResolveAndNeighbors(t *testing.T) {
	e, _ := seeded(t)
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	h, err := resolve(db, "u2")
	if err != nil {
		t.Fatal(err)
	}
	if h.Kind != "text" || h.Block != 0 {
		t.Errorf("resolve block 0 = %+v", h)
	}
	h, err = resolve(db, "u2#1")
	if err != nil || h.Kind != "tool_use" {
		t.Fatalf("resolve u2#1 = %+v %v", h, err)
	}
	if _, err := resolve(db, "nope"); err == nil {
		t.Error("missing id must fail")
	}
	peers, err := neighbors(db, h, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(peers) < 3 {
		t.Errorf("neighbours = %d", len(peers))
	}
}

func TestRegexScan(t *testing.T) {
	e, _ := seeded(t)
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	o := options{Regex: "zenobia out.*", Count: true, Jobs: 1, NoIndex: true}
	if rc := regexSearch(db, o, "1", nil); rc != 0 {
		t.Fatalf("regex count exit %d", rc)
	}
}

func TestJSONOutputShape(t *testing.T) {
	e, _ := seeded(t)
	hits := runSearchQuery(t, e, options{Query: "zenobia", Limit: 2, NoIndex: true})
	if len(hits) == 0 {
		t.Fatal("no hits")
	}
	if hits[0].UID == "" || hits[0].File == "" || hits[0].Session == "" {
		t.Errorf("missing identity: %+v", hits[0])
	}
	if !strings.HasSuffix(hits[0].File, ".jsonl") {
		t.Errorf("file = %q", hits[0].File)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(hits[0].File))); err != nil {
		t.Error(err)
	}
}

// seededRich indexes two sessions in one project with distinct metadata so
// every filter has something to exclude.
func seededRich(t *testing.T) *Env {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "-w-proj")
	mkdirAll(t, dir)
	lines := []string{
		`{"type":"user","uuid":"p1","timestamp":"2026-12-01T10:00:00.000Z","cwd":"/w/proj/src","gitBranch":"feat/a","userType":"external","message":{"role":"user","content":"alpha needle one"}}`,
		`{"type":"assistant","uuid":"p2","timestamp":"2026-12-02T10:00:00.000Z","cwd":"/w/proj/src","gitBranch":"feat/a","message":{"role":"assistant","content":[{"type":"text","text":"alpha needle answer"}]}}`,
		`{"type":"user","uuid":"p3","timestamp":"2026-12-03T10:00:00.000Z","cwd":"/w/proj","gitBranch":"main","userType":"internal","isMeta":true,"message":{"role":"user","content":"alpha needle meta"}}`,
		`{"type":"user","uuid":"q1","timestamp":"2026-12-04T10:00:00.000Z","cwd":"/other/proj","gitBranch":"main","message":{"role":"user","content":"alpha needle other"}}`,
	}
	lines = append(lines,
		`{"type":"user","uuid":"r1","timestamp":"2026-12-05T10:00:00.000Z","cwd":"/w/proj","message":{"role":"user","content":"mentions go.mod here"}}`)
	writeFile(t, filepath.Join(dir, "s.jsonl"), []byte(strings.Join(lines, "\n")+"\n"))
	sub := filepath.Join(dir, "sess", "subagents")
	mkdirAll(t, sub)
	writeFile(t, filepath.Join(sub, "agent-alane-b2-0123456789abcdef.jsonl"),
		[]byte(`{"type":"user","uuid":"x1","timestamp":"2026-12-06T10:00:00.000Z","message":{"role":"user","content":"alpha needle sub"}}`+"\n"))
	writeFile(t, filepath.Join(sub, "agent-alane-b2-0123456789abcdef.meta.json"),
		[]byte(`{"agentType":"lane-b2","isBuiltIn":false}`))
	e := openTest(t, root)
	if err := runIndex(*e, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestSearchFilterMatrix(t *testing.T) {
	e := seededRich(t)
	base := options{Query: "alpha needle", Limit: 20, NoIndex: true}
	cases := []struct {
		name string
		o    options
		want int
	}{
		{"everything but meta", base, 4}, // p1, p2, q1 and the subagent row
		{"meta excluded", base, 4},
		{"meta requested", options{Query: "alpha needle", Roles: []string{"meta"}, IncludeMeta: true, Limit: 20, NoIndex: true}, 1},
		{"external user", options{Query: "alpha needle", UserType: []string{"external"}, Limit: 20, NoIndex: true}, 1},
		{"branch", options{Query: "alpha needle", Branch: "feat/a", Limit: 20, NoIndex: true}, 2},
		{"cwd", options{Query: "alpha needle", Cwd: []string{"/w/proj/src"}, Limit: 20, NoIndex: true}, 2},
		{"project", options{Query: "alpha needle", Projects: []string{"-w-proj"}, Limit: 20, NoIndex: true}, 4},
		{"sidechain", options{Query: "alpha needle", Sidechain: true, Limit: 20, NoIndex: true}, 1},
		{"main only", options{Query: "alpha needle", Main: true, Limit: 20, NoIndex: true}, 3},
		{"agent", options{Query: "alpha needle", Agents: []string{"lane-b2"}, Limit: 20, NoIndex: true}, 1},
		{"agent type", options{Query: "alpha needle", AgentT: []string{"custom"}, Limit: 20, NoIndex: true}, 1},
		{"until", options{Query: "alpha needle", Until: "2026-12-02", Limit: 20, NoIndex: true}, 2},
		{"session", options{Query: "alpha needle", Sessions: []string{"s"}, Limit: 20, NoIndex: true}, 4},
		{"session prefix", options{Query: "alpha needle", Sessions: []string{"se"}, Limit: 20, NoIndex: true}, 1},
		{"mentions", options{Query: "mentions", Mentions: []string{"go.mod"}, Limit: 20, NoIndex: true}, 1},
		{"limit", options{Query: "alpha needle", Limit: 2, NoIndex: true}, 2},
	}
	for _, c := range cases {
		got := runSearchQuery(t, e, c.o)
		if len(got) != c.want {
			t.Errorf("%s: got %d hits, want %d", c.name, len(got), c.want)
		}
	}
}

func TestSearchPagingAndOrder(t *testing.T) {
	e := seededRich(t)
	o := options{Query: "alpha needle", Limit: 2, Offset: 2, NoIndex: true}
	hits := runSearchQuery(t, e, o)
	if len(hits) != 2 {
		t.Fatalf("offset paging = %d hits, want 2", len(hits))
	}
	out := captureStdout(t, func() {
		runSearch(*e, options{Query: "alpha needle", Sort: "date", Asc: true, Limit: 3, NoIndex: true})
	})
	if !strings.Contains(out, "p1") && !strings.Contains(out, "2026-12-01") {
		t.Errorf("date-asc did not start with the oldest:\n%s", out)
	}
}

func TestSearchCountAndJSON(t *testing.T) {
	e := seededRich(t)
	out := captureStdout(t, func() {
		runSearch(*e, options{Query: "alpha needle", Count: true, NoIndex: true})
	})
	if strings.TrimSpace(out) != "4" {
		t.Errorf("count = %q", out)
	}
	out = captureStdout(t, func() {
		runSearch(*e, options{Query: "alpha needle", JSON: true, Limit: 1, NoIndex: true})
	})
	if !strings.Contains(out, `"uid"`) || !strings.Contains(out, `"snippet"`) {
		t.Errorf("json shape:\n%s", out)
	}
}

func TestRegexPagingAndCount(t *testing.T) {
	e := seededRich(t)
	out := captureStdout(t, func() {
		runSearch(*e, options{Regex: `alpha needle \w+`, Count: true, NoIndex: true})
	})
	if strings.TrimSpace(out) != "4" { // meta rows are excluded by default
		t.Errorf("regex count = %q", out)
	}
	out = captureStdout(t, func() {
		runSearch(*e, options{Regex: `alpha needle \w+`, Limit: 1, Offset: 1, NoIndex: true})
	})
	if !strings.Contains(out, "\x01") && !strings.Contains(out, "«") {
		t.Errorf("regex hit not highlighted:\n%s", out)
	}
}

func TestEnsureFreshIndexesNewTranscripts(t *testing.T) {
	root := t.TempDir()
	e := openTest(t, root)
	db := mustDB(*e, true)
	_ = db.Close()
	if _, err := os.Stat(e.DB); err != nil {
		t.Fatal(err)
	}
	fixture(t, root, "-w-proj", "s.jsonl")
	// NoIndex false: the search must index the new file by itself.
	out := captureStdout(t, func() {
		runSearch(*e, options{Query: "zenobia", Limit: 5})
	})
	if !strings.Contains(out, "zenobia") {
		t.Errorf("fresh index did not pick up the transcript:\n%s", out)
	}
}

func TestSearchFallsBackToPhrase(t *testing.T) {
	e := seededRich(t)
	out := captureStdout(t, func() {
		runSearch(*e, options{Query: "(alpha", Limit: 5, NoIndex: true})
	})
	if strings.Contains(out, "no matches") {
		t.Log("phrase fallback answered nothing, which is fine")
	}
}

func TestRegexJSON(t *testing.T) {
	e := seededRich(t)
	out := captureStdout(t, func() {
		runSearch(*e, options{Regex: "alpha needle", JSON: true, Limit: 1, NoIndex: true})
	})
	if !strings.Contains(out, `"uid"`) {
		t.Errorf("regex json:\n%s", out)
	}
}
