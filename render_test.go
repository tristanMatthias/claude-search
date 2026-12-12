package main

import (
	"regexp"
	"testing"
)

func TestRecordID(t *testing.T) {
	for _, c := range []struct {
		uid   string
		block int
		want  string
	}{
		{"12345678-aaaa", 0, "12345678"},
		{"12345678-aaaa#2", 2, "12345678#2"},
		{"abc", 0, "abc"},
	} {
		got := recordID(hit{UID: c.uid, Block: c.block})
		if got != c.want {
			t.Errorf("recordID(%q,%d) = %q, want %q", c.uid, c.block, got, c.want)
		}
	}
}

func TestProjectLabel(t *testing.T) {
	if got := proj(hit{Project: "/Users/t/projects/avra"}); got != "avra" {
		t.Errorf("project = %q", got)
	}
	if got := proj(hit{Pdir: "-Users-t-projects-avra"}); got != "avra" {
		t.Errorf("decoded pdir = %q", got)
	}
}

func TestRoleAndKindLabels(t *testing.T) {
	cases := []struct {
		h    hit
		role string
		kind string
	}{
		{hit{Role: "user", Kind: "prompt"}, "user", "prompt"},
		{hit{Role: "assistant", Kind: "text"}, "asst", "text"},
		{hit{Role: "meta", Kind: "text"}, "meta", "text"},
		{hit{Role: "assistant", Kind: "tool_use", Tool: "Bash"}, "asst", "→Bash"},
		{hit{Role: "user", Kind: "tool_result", Tool: "Read"}, "user", "←Read"},
		{hit{Role: "assistant", Kind: "text", Agent: "lane-b2-with-a-very-long-name"}, "agent:lane-b2-with-a-ver", "text"},
	}
	for _, c := range cases {
		if got := roleLabel(c.h); got != c.role {
			t.Errorf("roleLabel(%+v) = %q, want %q", c.h, got, c.role)
		}
		if got := kindLabel(c.h); got != c.kind {
			t.Errorf("kindLabel(%+v) = %q, want %q", c.h, got, c.kind)
		}
	}
}

func TestShortIsRuneSafe(t *testing.T) {
	s := "héllo wörld"
	got := short(s, 5)
	if len([]rune(got)) != 5 || got[len(got)-len("…"):] != "…" {
		t.Errorf("short = %q", got)
	}
	if short("  a \n b  ", 40) != "a b" {
		t.Errorf("whitespace not folded: %q", short("  a \n b  ", 40))
	}
}

func TestSessionPrefix(t *testing.T) {
	if session8("abcdef0123") != "abcdef01" || session8("abc") != "abc" {
		t.Error("session prefix")
	}
}

func TestMatchSnippetHighlightsTheMatch(t *testing.T) {
	re := regexp.MustCompile(`zenobia`)
	got := matchSnippet("before zenobia after", re)
	if got != "before \x01zenobia\x02 after" {
		t.Errorf("snippet = %q", got)
	}
	if matchSnippet("nothing here", re) != "" {
		t.Error("non-match must answer no snippet")
	}
}
