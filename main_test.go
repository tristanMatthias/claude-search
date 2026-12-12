package main

import "testing"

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
