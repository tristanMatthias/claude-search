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
	defer db.Close()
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
		WHEN 'tool_use' THEN 0.5 ELSE 0.0 END) LIMIT ?`
	rows, err := db.Query(sqlText, append([]any{q}, append(args, o.Limit)...)...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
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
	defer db.Close()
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
	defer db.Close()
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
