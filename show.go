package main

import (
	"bufio"
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func runShow(e Env, ident string, context int, thinking bool) int {
	db := mustDB(e, true)
	defer func() { _ = db.Close() }()
	h, err := resolve(db, ident)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cs: %v\n", err)
		return 2
	}
	fmt.Println(color(fmt.Sprintf("%s  %s  %s·%s", h.TS, proj(h), session8(h.Session), roleLabel(h)), "1"))
	if d, ok := rawLine(h.File, h.Off); ok {
		printLine(d, thinking)
	} else {
		fmt.Println(h.Text)
	}
	if context > 0 {
		peers, err := neighbors(db, h, context)
		if err != nil {
			fmt.Fprintf(os.Stderr, "cs: %v\n", err)
			return 2
		}
		fmt.Println(color(fmt.Sprintf("\n--- %d surrounding ---", len(peers)), "2"))
		for _, p := range peers {
			if p.ID == h.ID {
				continue
			}
			fmt.Println("\n" + color(fmt.Sprintf("%s  %s  %s", p.TS, roleLabel(p), kindLabel(p)), "1"))
			fmt.Println(short(p.Text, 1200))
		}
	}
	return 0
}

func resolve(db *sql.DB, ident string) (hit, error) {
	base, idx := ident, ""
	if i := strings.Index(ident, "#"); i >= 0 {
		base, idx = ident[:i], ident[i+1:]
	}
	q := `SELECT ` + recCols + ` FROM rec r WHERE r.uid LIKE ?`
	args := []any{base + "%"}
	if idx != "" {
		n, err := strconv.Atoi(idx)
		if err != nil {
			return hit{}, fmt.Errorf("bad record id %q", ident)
		}
		q += ` AND r.block=?`
		args = append(args, n)
	} else {
		q += ` AND r.block=0`
	}
	rows, err := db.Query(q+` ORDER BY r.ts LIMIT 20`, args...)
	if err != nil {
		return hit{}, err
	}
	defer func() { _ = rows.Close() }()
	var found []hit
	for rows.Next() {
		h, err := scanHit(rows, false)
		if err != nil {
			return hit{}, err
		}
		found = append(found, h)
	}
	if len(found) == 0 {
		return hit{}, fmt.Errorf("no record %s", ident)
	}
	if len(found) > 1 {
		fmt.Fprintf(os.Stderr, "cs: %s is ambiguous (%d records); add more characters:\n", ident, len(found))
		for _, h := range found {
			fmt.Fprintf(os.Stderr, "   %s  %s  %s\n", recordID(h), session8(h.Session), short(h.Text, 70))
		}
		return hit{}, fmt.Errorf("ambiguous record id")
	}
	return found[0], nil
}

func neighbors(db *sql.DB, h hit, n int) ([]hit, error) {
	rows, err := db.Query(`SELECT `+recCols+` FROM rec r
		WHERE r.file=? AND r.session=? AND r.role!='meta'
		AND r.ord BETWEEN ? AND ? ORDER BY r.ord, r.block`,
		h.File, h.Session, h.Ord-n, h.Ord+n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []hit
	for rows.Next() {
		p, err := scanHit(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func rawLine(path string, off int64) (line, bool) {
	f, err := os.Open(path)
	if err != nil {
		return line{}, false
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(off, 0); err != nil {
		return line{}, false
	}
	raw, err := bufio.NewReader(f).ReadBytes('\n')
	if err != nil && len(raw) == 0 {
		return line{}, false
	}
	var d line
	if json.Unmarshal(raw, &d) != nil {
		return line{}, false
	}
	return d, true
}

func printLine(d line, thinking bool) {
	if len(d.Message.Content) > 0 && d.Message.Content[0] == '"' {
		var s string
		if json.Unmarshal(d.Message.Content, &s) == nil {
			fmt.Println(s)
		}
		return
	}
	var blocks []block
	if json.Unmarshal(d.Message.Content, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			fmt.Println(b.Text)
		case "thinking":
			if thinking {
				fmt.Println(color("· thinking ·", "2"))
				fmt.Println(b.Thinking)
			}
		case "tool_use":
			fmt.Println(color("→ "+b.Name, "36"))
			var buf bytes.Buffer
			if err := json.Indent(&buf, b.Input, "", " "); err == nil {
				fmt.Println(cut(buf.String(), 6000))
			} else {
				fmt.Println(cut(string(b.Input), 6000))
			}
		case "tool_result":
			fmt.Println(color("← result", "36"))
			fmt.Println(cut(toolResultText(b.Content), 6000))
		}
	}
}
