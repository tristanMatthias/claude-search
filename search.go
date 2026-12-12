package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// options is one invocation's parsed flags.
type options struct {
	Query   string
	Regex   string
	Any     bool
	NoBoost bool
	Sort    string
	Asc     bool
	NoIndex bool
	JSON    bool
	Count   bool
	Limit   int
	Offset  int
	Jobs    int

	Projects []string
	Cwd      []string
	Sessions []string
	Branch   string
	Roles    []string
	Kinds    []string
	Tools    []string
	Agents   []string
	AgentT   []string
	UserType []string
	Mentions []string
	Since    string
	Until    string

	Sidechain   bool
	Main        bool
	IncludeMeta bool
}

type hit struct {
	ID        int64   `json:"id"`
	Session   string  `json:"session"`
	Project   string  `json:"project"`
	Pdir      string  `json:"pdir"`
	Cwd       string  `json:"cwd"`
	Branch    string  `json:"branch"`
	TS        string  `json:"ts"`
	Role      string  `json:"role"`
	Kind      string  `json:"kind"`
	UserType  string  `json:"usertype"`
	Tool      string  `json:"tool"`
	Agent     string  `json:"agent"`
	AgentType string  `json:"agent_type"`
	Sidechain int     `json:"sidechain"`
	UID       string  `json:"uid"`
	Block     int     `json:"block"`
	NChar     int     `json:"nchar"`
	Text      string  `json:"text"`
	File      string  `json:"file"`
	Ord       int     `json:"ord"`
	Off       int64   `json:"off"`
	Score     float64 `json:"score"`
	Snippet   string  `json:"snippet"`
}

// ---------------------------------------------------------------- query

var opRe = regexp.MustCompile(`\b(AND|OR|NOT|NEAR)\b|["(){}*:^]`)

// ftsQuery turns prose into an FTS5 expression: words are prefix-matched and
// ANDed, a leading dash excludes.
func ftsQuery(q string, any bool) (string, error) {
	if opRe.MatchString(q) {
		return q, nil
	}
	var pos, neg []string
	for _, t := range strings.Fields(q) {
		if strings.HasPrefix(t, "-") && len(t) > 1 {
			neg = append(neg, `"`+strings.ReplaceAll(t[1:], `"`, "")+`"`)
			continue
		}
		t = strings.ReplaceAll(t, `"`, "")
		if len([]rune(t)) > 1 {
			pos = append(pos, `"`+t+`"*`)
		} else {
			pos = append(pos, `"`+t+`"`)
		}
	}
	if len(pos) == 0 {
		return "", fmt.Errorf("a query needs a word to match, not only exclusions")
	}
	join := " AND "
	if any {
		join = " OR "
	}
	out := strings.Join(pos, join)
	if len(neg) > 0 {
		out = "(" + out + ") NOT (" + strings.Join(neg, " OR ") + ")"
	}
	return out, nil
}

var relTime = regexp.MustCompile(`^-(\d+)([smhdw])$`)

func timeBound(s string) string {
	if s == "" {
		return ""
	}
	if m := relTime.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		mult := map[string]int64{"s": 1, "m": 60, "h": 3600, "d": 86400, "w": 604800}[m[2]]
		return time.Now().UTC().Add(-time.Duration(int64(n)*mult) * time.Second).Format("2006-01-02T15:04:05")
	}
	return s
}

// where builds the non-text predicates shared by every search path.
func where(o options) ([]string, []any) {
	var parts []string
	var args []any
	if len(o.Projects) > 0 {
		var or []string
		for _, p := range o.Projects {
			or = append(or, "(r.cwd LIKE ? OR r.pdir LIKE ?)")
			args = append(args, "%"+p+"%", "%"+p+"%")
		}
		parts = append(parts, "("+strings.Join(or, " OR ")+")")
	}
	for _, c := range o.Cwd {
		parts = append(parts, "r.cwd LIKE ?")
		args = append(args, "%"+c+"%")
	}
	if len(o.Sessions) > 0 {
		var or []string
		for _, s := range o.Sessions {
			or = append(or, "r.session LIKE ?")
			args = append(args, s+"%")
		}
		parts = append(parts, "("+strings.Join(or, " OR ")+")")
	}
	if o.Branch != "" {
		parts = append(parts, "r.branch LIKE ?")
		args = append(args, "%"+o.Branch+"%")
	}
	parts = append(parts, inClause("r.role", o.Roles, &args)...)
	parts = append(parts, inClause("r.kind", o.Kinds, &args)...)
	if len(o.Tools) > 0 {
		var or []string
		for _, t := range o.Tools {
			or = append(or, "LOWER(r.tool) = ?")
			args = append(args, strings.ToLower(t))
		}
		parts = append(parts, "("+strings.Join(or, " OR ")+")")
	}
	parts = append(parts, inClause("r.agent", o.Agents, &args)...)
	parts = append(parts, inClause("r.agent_type", o.AgentT, &args)...)
	parts = append(parts, inClause("r.usertype", o.UserType, &args)...)
	if o.Sidechain || o.Main {
		v := 0
		if o.Sidechain {
			v = 1
		}
		parts = append(parts, "r.sidechain=?")
		args = append(args, v)
	}
	if o.Since != "" {
		parts = append(parts, "r.ts >= ?")
		args = append(args, timeBound(o.Since))
	}
	if o.Until != "" {
		u := timeBound(o.Until)
		if len(u) == 10 {
			u += "T23:59:59"
		}
		parts = append(parts, "r.ts <= ?")
		args = append(args, u)
	}
	for _, m := range o.Mentions {
		parts = append(parts, "r.text LIKE ?")
		args = append(args, "%"+m+"%")
	}
	if !o.IncludeMeta && !contains(o.Roles, "meta") {
		parts = append(parts, "r.role != 'meta'")
	}
	return parts, args
}

func inClause(col string, vals []string, args *[]any) []string {
	if len(vals) == 0 {
		return nil
	}
	var marks []string
	for _, v := range vals {
		marks = append(marks, "?")
		*args = append(*args, v)
	}
	return []string{col + " IN (" + strings.Join(marks, ",") + ")"}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

const recCols = `r.id, r.session, r.project, r.pdir, r.cwd, r.branch, r.ts, r.role,
	r.kind, r.usertype, r.tool, r.agent, r.agent_type, r.sidechain, r.uid,
	r.block, r.nchar, r.text, r.file, r.ord, r.off`

// scanHit reads one row of recCols, plus snippet and bm25 when asked.
func scanHit(sc interface{ Scan(...any) error }, withExtra bool) (hit, error) {
	var h hit
	var project, pdir, cwd, branch, ts, usertype, tool, agent, agentType sql.NullString
	dest := []any{&h.ID, &h.Session, &project, &pdir, &cwd, &branch, &ts, &h.Role,
		&h.Kind, &usertype, &tool, &agent, &agentType, &h.Sidechain, &h.UID,
		&h.Block, &h.NChar, &h.Text, &h.File, &h.Ord, &h.Off}
	var snip sql.NullString
	var score float64
	if withExtra {
		dest = append(dest, &snip, &score)
	}
	err := sc.Scan(dest...)
	h.Project, h.Pdir, h.Cwd, h.Branch = project.String, pdir.String, cwd.String, branch.String
	h.TS, h.UserType, h.Tool = ts.String, usertype.String, tool.String
	h.Agent, h.AgentType = agent.String, agentType.String
	h.Snippet, h.Score = snip.String, score
	return h, err
}

// --------------------------------------------------------------- search

func runSearch(e Env, o options) int {
	ensureFresh(e, o)
	db := mustDB(e, true)
	defer func() { _ = db.Close() }()

	parts, args := where(o)
	filter := strings.Join(parts, " AND ")
	if filter == "" {
		filter = "1"
	}
	if o.Regex != "" {
		return regexSearch(db, o, filter, args)
	}
	q, err := ftsQuery(o.Query, o.Any)
	if err != nil {
		fatalf("%v", err)
	}
	order := "r.ts DESC"
	if o.Sort == "date" {
		if o.Asc {
			order = "r.ts ASC"
		}
	} else if o.NoBoost {
		order = "bm25(rec_fts)"
	} else {
		order = `bm25(rec_fts) - (CASE r.kind WHEN 'prompt' THEN 2.0
			WHEN 'text' THEN 1.5 WHEN 'thinking' THEN 0.5
			WHEN 'tool_use' THEN 0.5 ELSE 0.0 END)`
	}
	if o.Count {
		n, err := countFTS(db, q, filter, args)
		if err != nil {
			n = countFTSPhrase(db, o.Query, filter, args)
		}
		fmt.Println(n)
		return 0
	}
	sqlText := `SELECT ` + recCols + `,
		snippet(rec_fts,0,char(1),char(2),'…',24) AS snip, bm25(rec_fts) AS score
		FROM rec_fts JOIN rec r ON r.id=rec_fts.rowid
		WHERE rec_fts MATCH ? AND ` + filter + ` ORDER BY ` + order + ` LIMIT ? OFFSET ?`
	hits, err := queryHits(db, sqlText, q, args, o.Limit, o.Offset)
	if err != nil {
		// FTS5 could not parse the expression: treat it as one phrase.
		hits, err = queryHits(db, sqlText, `"`+strings.ReplaceAll(o.Query, `"`, "")+`"`, args, o.Limit, o.Offset)
	}
	if err != nil {
		fatalf("%v", err)
	}
	if o.JSON {
		return printJSON(hits)
	}
	if len(hits) == 0 {
		fmt.Fprintln(os.Stderr, "no matches")
		return 1
	}
	render(hits, o)
	return 0
}

func queryHits(db *sql.DB, sqlText, match string, args []any, limit, offset int) ([]hit, error) {
	full := append([]any{match}, args...)
	full = append(full, limit, offset)
	rows, err := db.Query(sqlText, full...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []hit
	for rows.Next() {
		h, err := scanHit(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func countFTS(db *sql.DB, q, filter string, args []any) (int, error) {
	var n int
	err := db.QueryRow(`SELECT count(*) FROM rec_fts JOIN rec r ON r.id=rec_fts.rowid
		WHERE rec_fts MATCH ? AND `+filter, append([]any{q}, args...)...).Scan(&n)
	return n, err
}

func countFTSPhrase(db *sql.DB, q, filter string, args []any) int {
	n, err := countFTS(db, `"`+strings.ReplaceAll(q, `"`, "")+`"`, filter, args)
	if err != nil {
		return 0
	}
	return n
}

func regexSearch(db *sql.DB, o options, filter string, args []any) int {
	re, err := regexp.Compile(`(?i)` + o.Regex)
	if err != nil {
		fatalf("bad regex: %v", err)
	}
	order := "r.ts DESC"
	if o.Asc {
		order = "r.ts ASC"
	}
	rows, err := db.Query(`SELECT `+recCols+` FROM rec r WHERE `+filter+` ORDER BY `+order, args...)
	if err != nil {
		fatalf("%v", err)
	}
	defer func() { _ = rows.Close() }()
	var hits []hit
	n := 0
	for rows.Next() {
		h, err := scanHit(rows, false)
		if err != nil {
			fatalf("%v", err)
		}
		if !re.MatchString(h.Text) {
			continue
		}
		n++
		if o.Count {
			continue
		}
		if n > o.Offset && len(hits) < o.Limit {
			h.Snippet = matchSnippet(h.Text, re)
			hits = append(hits, h)
			if len(hits) == o.Limit {
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		fatalf("%v", err)
	}
	if o.Count {
		fmt.Println(n)
		return 0
	}
	if o.JSON {
		return printJSON(hits)
	}
	if len(hits) == 0 {
		fmt.Fprintln(os.Stderr, "no matches")
		return 1
	}
	render(hits, o)
	return 0
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// matchSnippet frames the first regex match with the highlight markers.
func matchSnippet(text string, re *regexp.Regexp) string {
	loc := re.FindStringIndex(text)
	if loc == nil {
		return ""
	}
	start := loc[0] - 60
	if start < 0 {
		start = 0
	}
	end := loc[1] + 80
	if end > len(text) {
		end = len(text)
	}
	for start > 0 && !utf8Start(text[start]) {
		start--
	}
	for end < len(text) && !utf8Start(text[end]) {
		end++
	}
	return text[start:loc[0]] + "\x01" + text[loc[0]:loc[1]] + "\x02" + text[loc[1]:end]
}

func printJSON(hits []hit) int {
	if hits == nil {
		hits = []hit{}
	}
	b, err := json.MarshalIndent(hits, "", " ")
	if err != nil {
		fatalf("%v", err)
	}
	fmt.Println(string(b))
	return 0
}

// -------------------------------------------------------------- refresh

func ensureFresh(e Env, o options) {
	if o.NoIndex {
		return
	}
	files, err := discover(e, nil)
	if err != nil {
		return
	}
	db, err := openDB(e.DB, false)
	if err != nil {
		return
	}
	existing := map[string]storedFile{}
	rows, err := db.Query(`SELECT path, size, mtime, off, head FROM files`)
	if err == nil {
		for rows.Next() {
			var p string
			var f storedFile
			if rows.Scan(&p, &f.Size, &f.Mtime, &f.Off, &f.Head) == nil {
				existing[p] = f
			}
		}
		_ = rows.Close()
	}
	_ = db.Close()
	if len(jobsFor(files, existing)) > 0 {
		_ = runIndex(e, nil, o.Jobs, true)
	}
}
