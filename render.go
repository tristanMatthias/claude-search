package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
)

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func color(s, code string) string {
	if !isTTY(os.Stdout) || os.Getenv("NO_COLOR") != "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func stdoutWidth() int {
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 40 {
		return w
	}
	return 120
}

// short folds whitespace into one line and trims to n columns.
func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

func proj(h hit) string {
	p := h.Project
	if p == "" {
		p = decodePdir(h.Pdir)
	}
	bits := strings.Split(strings.Trim(p, "/"), "/")
	if len(bits) == 0 {
		return p
	}
	return bits[len(bits)-1]
}

func roleLabel(h hit) string {
	if h.Agent != "" {
		a := h.Agent
		if len([]rune(a)) > 18 {
			a = string([]rune(a)[:18])
		}
		return "agent:" + a
	}
	switch h.Role {
	case "user":
		return "user"
	case "assistant":
		return "asst"
	case "meta":
		return "meta"
	}
	return h.Role
}

func kindLabel(h hit) string {
	switch h.Kind {
	case "tool_use":
		return "→" + h.Tool
	case "tool_result":
		return "←" + h.Tool
	}
	return h.Kind
}

func recordID(h hit) string {
	base := strings.SplitN(h.UID, "#", 2)[0]
	if len(base) > 8 {
		base = base[:8]
	}
	if h.Block > 0 {
		return base + "#" + strconv.Itoa(h.Block)
	}
	return base
}

func session8(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// render prints hits as one block each, mirroring the index's shape.
func render(hits []hit, o options) {
	width := stdoutWidth()
	for i, h := range hits {
		ts := strings.ReplaceAll(h.TS, "T", " ")
		if len(ts) > 16 {
			ts = ts[:16]
		}
		fmt.Printf(" %2d  %s  %s  %s  %s·%s  %s\n",
			i+1+o.Offset, color(recordID(h), "2"), ts, proj(h),
			session8(h.Session), roleLabel(h), color(kindLabel(h), "36"))
		text := h.Snippet
		if text == "" {
			text = short(h.Text, width-6)
		}
		text = strings.ReplaceAll(text, "\n", " ")
		text = strings.ReplaceAll(text, "\x01", "\x1b[1;33m")
		text = strings.ReplaceAll(text, "\x02", "\x1b[0m")
		text = short(text, width-6)
		if !isTTY(os.Stdout) || os.Getenv("NO_COLOR") != "" {
			text = strings.ReplaceAll(text, "\x1b[1;33m", "«")
			text = strings.ReplaceAll(text, "\x1b[0m", "»")
		}
		fmt.Println("     " + text)
		if h.Snippet == "" && h.NChar > len(h.Text) {
			fmt.Println("     " + color(fmt.Sprintf("(%d chars, truncated)", h.NChar), "2"))
		}
	}
	if isTTY(os.Stderr) {
		fmt.Fprintln(os.Stderr, color("  cs show <id>          full record (--context N for neighbours)\n"+
			"  --json --count --limit --sort date --regex --any", "2"))
	}
}
