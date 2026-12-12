package main

import (
	"path/filepath"
	"testing"
)

func TestParseArgsFlagsAnywhere(t *testing.T) {
	m, pos, err := parseArgs([]string{"borrow", "law", "-p", "avra", "--tool=Bash", "-n", "5"}, searchSpecs)
	if err != nil {
		t.Fatal(err)
	}
	f := flags(m)
	if len(pos) != 2 || pos[0] != "borrow" {
		t.Errorf("positionals = %v", pos)
	}
	if f.str("project") != "avra" || f.list("tool")[0] != "Bash" || f.num("limit", 0) != 5 {
		t.Errorf("parsed = %v", m)
	}
}

func TestParseArgsRelativeSince(t *testing.T) {
	_, _, err := parseArgs([]string{"x", "--since", "-7d"}, searchSpecs)
	if err != nil {
		t.Fatalf("relative date swallowed as a flag: %v", err)
	}
	m, _, _ := parseArgs([]string{"x", "--since", "-7d"}, searchSpecs)
	if flags(m).str("since") != "-7d" {
		t.Errorf("since = %q", flags(m).str("since"))
	}
}

func TestParseArgsRepeatsAndAliases(t *testing.T) {
	m, _, err := parseArgs([]string{"--project", "a", "--project", "b", "--type", "text", "--kind", "prompt"}, searchSpecs)
	if err != nil {
		t.Fatal(err)
	}
	f := flags(m)
	if len(f.list("project")) != 2 {
		t.Errorf("repeat lost: %v", f.list("project"))
	}
	if len(f.list("kind")) != 2 {
		t.Errorf("alias lost: %v", f.list("kind"))
	}
}

func TestParseArgsUnknownFlag(t *testing.T) {
	if _, _, err := parseArgs([]string{"--nope"}, searchSpecs); err == nil {
		t.Error("unknown flag accepted")
	}
}

func TestSearchOptionsMainExcludesSidechain(t *testing.T) {
	m, _, _ := parseArgs([]string{"q", "--sidechain", "--main"}, searchSpecs)
	o := searchOptions(flags(m), []string{"q"})
	if o.Sidechain {
		t.Error("--main must win")
	}
}

func TestDefaultEnvPrefersOverrides(t *testing.T) {
	t.Setenv("CS_DB", "/tmp/idx.sqlite3")
	t.Setenv("CLAUDE_CONFIG_DIR", "/tmp/claude-home")
	e := defaultEnv()
	if e.DB != "/tmp/idx.sqlite3" {
		t.Errorf("db = %q", e.DB)
	}
	if want := filepath.Join("/tmp/claude-home", "projects"); e.Projects != want {
		t.Errorf("projects = %q, want %q", e.Projects, want)
	}
	t.Setenv("CS_DB", "")
	t.Setenv("XDG_CACHE_HOME", "/tmp/cache")
	want := filepath.Join("/tmp/cache", "claude-sessions", "idx.sqlite3")
	if got := defaultEnv().DB; got != want {
		t.Errorf("xdg db = %q, want %q", got, want)
	}
}

func TestVersionFallsBackToBuildInfo(t *testing.T) {
	old := version
	defer func() { version = old }()
	version = "v9.9.9"
	if got := Version(); got != "v9.9.9" {
		t.Errorf("version = %q", got)
	}
	version = ""
	if got := Version(); got == "" {
		t.Error("version must never be empty")
	}
}

func TestSearchOptionsDefaults(t *testing.T) {
	m, _, err := parseArgs([]string{"q"}, searchSpecs)
	if err != nil {
		t.Fatal(err)
	}
	o := searchOptions(flags(m), []string{"q"})
	if o.Sort != "bm25" || o.Limit != 20 || o.Jobs < 1 {
		t.Errorf("defaults = %+v", o)
	}
	m, _, _ = parseArgs([]string{"q", "--limit", "0", "--sort", "date", "--asc"}, searchSpecs)
	o = searchOptions(flags(m), []string{"q"})
	if o.Limit != 20 {
		t.Errorf("limit 0 must fall back to 20, got %d", o.Limit)
	}
	if o.Sort != "date" || !o.Asc {
		t.Errorf("sort = %q asc = %v", o.Sort, o.Asc)
	}
}

func TestParseDoubleDashEndsFlags(t *testing.T) {
	_, pos, err := parseArgs([]string{"--", "-p", "not-a-flag"}, searchSpecs)
	if err != nil {
		t.Fatal(err)
	}
	if len(pos) != 2 || pos[0] != "-p" {
		t.Errorf("positionals = %v", pos)
	}
}

func TestParseNeedsValue(t *testing.T) {
	if _, _, err := parseArgs([]string{"--limit"}, searchSpecs); err == nil {
		t.Error("missing value accepted")
	}
}
