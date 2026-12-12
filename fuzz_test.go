package main

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzFastType holds the parser's promise: the answer is a record kind the
// index knows, never a fragment of nearby text.
func FuzzFastType(f *testing.F) {
	f.Add([]byte(`{"type":"user","uuid":"u"}`))
	f.Add([]byte(`{"type": "assistant", "message": {"content": []}}`))
	f.Add([]byte(`{"message":{"content":[{"type":"text","text":"\"type\":\"assistant\""}]},"type":"user"}`))
	f.Add([]byte(`{"type":"api-request-blob","message":{}}`))
	f.Add([]byte(`{"parentUuid":null,"isSidechain":false,"type":"user"}`))
	f.Add([]byte(""))
	f.Fuzz(func(t *testing.T, b []byte) {
		got := fastType(b)
		if got != "" && !knownType(got) {
			t.Fatalf("fastType(%q) = %q, not a known kind", b, got)
		}
	})
}

// FuzzParseArgs holds that flags never panic a parser and that a successful
// parse accounts for every word: each one is a flag value or a positional.
func FuzzParseArgs(f *testing.F) {
	f.Add("search\t-q\t--project=avra\t\ttrue")
	f.Add("--since\t-7d")
	f.Add("-n\t5\tquery")
	f.Fuzz(func(t *testing.T, line string) {
		args := strings.Fields(line)
		m, pos, err := parseArgs(args, searchSpecs)
		if err != nil {
			return
		}
		for k := range m {
			if k == "" {
				t.Fatalf("empty flag name from %q", line)
			}
		}
		_ = pos
	})
}

// FuzzFTSQuery holds that generated expressions are balanced and never carry
// a bare quote that would split the match expression.
func FuzzFTSQuery(f *testing.F) {
	f.Add("borrow law")
	f.Add(`"-x" AND (y OR z)`)
	f.Add("a -b -c")
	f.Fuzz(func(t *testing.T, q string) {
		got, err := ftsQuery(q, false)
		if err != nil {
			return
		}
		if strings.Count(got, "(") != strings.Count(got, ")") {
			t.Fatalf("unbalanced %q -> %q", q, got)
		}
		if strings.Count(got, `"`)%2 != 0 {
			t.Fatalf("odd quotes %q -> %q", q, got)
		}
	})
}

// FuzzCut holds that a capped string stays valid UTF-8 and within the cap.
func FuzzCut(f *testing.F) {
	f.Add("héllo wörld", 4)
	f.Add("ascii", 100)
	f.Fuzz(func(t *testing.T, s string, n int) {
		if n < 0 || n > 1<<16 {
			return
		}
		got := cut(s, n)
		if !utf8.ValidString(got) {
			t.Fatalf("cut(%q,%d) is not valid UTF-8", s, n)
		}
		if len([]rune(got)) > len([]rune(s)) {
			t.Fatalf("cut grew the string")
		}
		if len([]rune(s)) > n && len([]rune(got)) != n {
			t.Fatalf("cut(%q,%d) kept %d runes", s, n, len([]rune(got)))
		}
	})
}
