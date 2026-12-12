package main

import (
	"strings"
	"testing"
)

func TestResolveAmbiguousPrefix(t *testing.T) {
	e, _ := seeded(t)
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	if _, err := resolve(db, "u"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("want ambiguous, got %v", err)
	}
}

func TestRawLineReadsTheUntruncatedRecord(t *testing.T) {
	e, path := seeded(t)
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	h, err := resolve(db, "u2")
	if err != nil {
		t.Fatal(err)
	}
	d, ok := rawLine(path, h.Off)
	if !ok {
		t.Fatal("rawLine failed")
	}
	if d.UUID != "u2" {
		t.Errorf("uuid = %q", d.UUID)
	}
	if len(d.Message.Content) == 0 {
		t.Error("content lost")
	}
	if _, ok := rawLine(path, 1<<40); ok {
		t.Error("offset past the end must fail")
	}
}

func TestPrintLineShowsBlocks(t *testing.T) {
	e, path := seeded(t)
	db := mustDB(*e, false)
	defer func() { _ = db.Close() }()
	h, err := resolve(db, "u2#1") // the tool call
	if err != nil {
		t.Fatal(err)
	}
	d, _ := rawLine(path, h.Off)
	out := captureStdout(t, func() { printLine(d, false) })
	if !strings.Contains(out, "→ Bash") || !strings.Contains(out, "echo zenobia") {
		t.Errorf("tool call not shown:\n%s", out)
	}
}

func TestShowPrintsRecordAndNeighbours(t *testing.T) {
	e, _ := seeded(t)
	out := captureStdout(t, func() { runShow(*e, "u2", 2, false) })
	if !strings.Contains(out, "zenobia answer") || !strings.Contains(out, "surrounding") {
		t.Errorf("show output:\n%s", out)
	}
	if rc := runShow(*e, "nope", 0, false); rc != 2 {
		t.Errorf("missing record exit = %d", rc)
	}
}

func TestPrintLineThinkingIsOptIn(t *testing.T) {
	d := line{}
	d.Message.Content = []byte(`[{"type":"thinking","thinking":"deep thought"},{"type":"text","text":"visible"}]`)
	quiet := captureStdout(t, func() { printLine(d, false) })
	if strings.Contains(quiet, "deep thought") || !strings.Contains(quiet, "visible") {
		t.Errorf("quiet output:\n%s", quiet)
	}
	loud := captureStdout(t, func() { printLine(d, true) })
	if !strings.Contains(loud, "deep thought") {
		t.Errorf("thinking not shown:\n%s", loud)
	}
}

func TestShowStringContent(t *testing.T) {
	d := line{}
	d.Message.Content = []byte(`"a plain prompt"`)
	out := captureStdout(t, func() { printLine(d, false) })
	if !strings.Contains(out, "plain prompt") {
		t.Errorf("string content:\n%s", out)
	}
}
