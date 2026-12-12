package main

import (
	"strings"
	"testing"
)

func TestSessionsListsOneLinePerSession(t *testing.T) {
	e, _ := seeded(t)
	out := captureStdout(t, func() { runSessions(*e, nil, "", 10) })
	if out == "" {
		t.Fatal("no output")
	}
	for _, want := range []string{"s ", "zenobia session", "2026-12-01"} {
		if !strings.Contains(out, want) {
			t.Errorf("sessions output missing %q:\n%s", want, out)
		}
	}
}

func TestSessionsFiltersByProjectAndSince(t *testing.T) {
	e, _ := seeded(t)
	if out := captureStdout(t, func() { runSessions(*e, []string{"-w-proj"}, "", 10) }); !strings.Contains(out, "zenobia") {
		t.Errorf("project filter lost the session:\n%s", out)
	}
	if out := captureStdout(t, func() { runSessions(*e, nil, "2026-12-02", 10) }); strings.Contains(out, "zenobia") {
		t.Errorf("since filter kept an older session:\n%s", out)
	}
}

func TestStatsCountsRows(t *testing.T) {
	e, _ := seeded(t)
	out := captureStdout(t, func() { runStats(*e) })
	for _, want := range []string{"records:", "by kind", "by tool", "by project", "tool_result"} {
		if !strings.Contains(out, want) {
			t.Errorf("stats output missing %q:\n%s", want, out)
		}
	}
}

func TestPathPrintsIndexLocation(t *testing.T) {
	e, _ := seeded(t)
	out := captureStdout(t, func() { runPath(*e) })
	if !strings.Contains(out, e.DB) {
		t.Errorf("path = %q, want %q", out, e.DB)
	}
}
