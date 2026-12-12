package main

import (
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func runSessions(e Env, projects []string, since string, limit int) int {
	db := mustDB(e, true)
	defer db.Close()

	var parts []string
	var args []any
	if len(projects) > 0 {
		var or []string
		for _, p := range projects {
			or = append(or, "r.project LIKE ? OR r.pdir LIKE ?")
			args = append(args, "%"+p+"%", "%"+p+"%")
		}
		parts = append(parts, "("+strings.Join(or, " OR ")+")")
	}
	if since != "" {
		parts = append(parts, "r.ts >= ?")
		args = append(args, timeBound(since))
	}
	filter := ""
	if len(parts) > 0 {
		filter = "WHERE " + strings.Join(parts, " AND ")
	}
	titles := map[string]map[string]string{}
	srows, err := db.Query(`SELECT session, title, ai_title, agent_title, project FROM sess`)
	if err == nil {
		for srows.Next() {
			var session string
			var title, ai, agent, project sql.NullString
			if srows.Scan(&session, &title, &ai, &agent, &project) == nil {
				titles[session] = map[string]string{
					"title": title.String, "ai": ai.String,
					"agent": agent.String, "project": project.String,
				}
			}
		}
		srows.Close()
	}

	rows, err := db.Query(`SELECT r.session, count(*) n, min(r.ts) t0, max(r.ts) t1
		FROM rec r `+filter+` GROUP BY r.session ORDER BY t1 DESC LIMIT ?`,
		append(args, limit)...)
	if err != nil {
		fatalf("%v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var session string
		var n int
		var t0, t1 sql.NullString
		if err := rows.Scan(&session, &n, &t0, &t1); err != nil {
			fatalf("%v", err)
		}
		t := titles[session]
		name := firstNonEmpty(t["title"], t["agent"], t["ai"])
		fmt.Printf("%s  %-6s %5d  %s  %s\n",
			session8(session), baseName(t["project"]), n, short(name, 60), first10(t1.String))
	}
	return 0
}

func baseName(p string) string {
	bits := strings.Split(strings.Trim(p, "/"), "/")
	if len(bits) == 0 {
		return "?"
	}
	b := bits[len(bits)-1]
	if len([]rune(b)) > 18 {
		b = string([]rune(b)[:18])
	}
	return b
}

func first10(s string) string {
	if len(s) > 10 {
		return s[:10]
	}
	return s
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if x != "" {
			return x
		}
	}
	return ""
}

func runStats(e Env) int {
	db := mustDB(e, true)
	defer db.Close()
	var n, chars int
	var files int
	db.QueryRow(`SELECT count(*), coalesce(sum(nchar),0) FROM rec`).Scan(&n, &chars)
	db.QueryRow(`SELECT count(*) FROM files`).Scan(&files)
	dbSize := int64(0)
	if st, err := os.Stat(e.DB); err == nil {
		dbSize = st.Size()
	}
	fmt.Printf("records: %-10d text: %.1f MB  files: %d  db: %.1f MB\n",
		n, float64(chars)/1e6, files, float64(dbSize)/1e6)
	for _, q := range []struct{ title, sql string }{
		{"by kind", `SELECT kind, count(*) c FROM rec GROUP BY kind ORDER BY c DESC`},
		{"by tool", `SELECT tool, count(*) c FROM rec WHERE tool IS NOT NULL GROUP BY tool ORDER BY c DESC LIMIT 15`},
		{"by project", `SELECT project, count(*) c FROM rec GROUP BY project ORDER BY c DESC LIMIT 12`},
		{"by agent", `SELECT agent, count(*) c FROM rec WHERE agent IS NOT NULL GROUP BY agent ORDER BY c DESC LIMIT 12`},
		{"by role", `SELECT role, count(*) c FROM rec GROUP BY role ORDER BY c DESC`},
		{"by agent type", `SELECT agent_type, count(*) c FROM rec WHERE agent_type IS NOT NULL GROUP BY agent_type ORDER BY c DESC LIMIT 10`},
	} {
		fmt.Println("\n" + q.title)
		rows, err := db.Query(q.sql)
		if err != nil {
			continue
		}
		for rows.Next() {
			var k sql.NullString
			var c int
			if rows.Scan(&k, &c) != nil {
				continue
			}
			v := k.String
			if len([]rune(v)) > 39 {
				v = "…" + string([]rune(v)[len([]rune(v))-38:])
			}
			fmt.Printf("  %-40s %8d\n", v, c)
		}
		rows.Close()
	}
	return 0
}

func runPath(e Env) int {
	fmt.Println(e.DB)
	return 0
}

func runIndexCmd(e Env, projects []string, jobs int) int {
	if err := runIndex(e, projects, jobs, false); err != nil {
		fatalf("%v", err)
	}
	return 0
}

func defaultLimit(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}
