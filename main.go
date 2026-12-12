package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
)

// version is stamped by -ldflags "-X main.version=..."; otherwise the
// module's own version from `go install module@latest` is used.
var version string

func Version() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if v := bi.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return "dev"
}

const helpText = `cs - bm25 search across every Claude Code transcript on this machine.

Index: one SQLite FTS5 database over <claude>/projects/**/*.jsonl.
Every content block (user prompt, assistant text, thinking, tool call,
tool result) is one row, tagged with session, project, agent, tool,
role and timestamp.

usage:
  cs <query> [filters]           bm25 search (the default)
  cs index [--project P]         build or update the index
  cs show <id> [--context N]     print one record in full
  cs sessions                    list sessions with titles
  cs stats                       what is indexed
  cs path                        print the index path

filters:
  -p, --project NAME    project path substring (repeatable)
  -s, --session ID      session id prefix (repeatable)
      --kind KIND       prompt|text|thinking|tool_use|tool_result
      --type KIND       alias for --kind
  -t, --tool NAME       Bash, Edit, Read, Grep, ... (case-insensitive)
      --agent NAME      subagent name (lane-b2, Explore, ...)
      --agent-type T    builtin|custom
      --role ROLE       user|assistant|meta|system
      --sidechain       subagent transcripts only
      --main            main thread only
      --cwd PATH        working-directory substring
      --branch NAME     git branch substring
      --mentions TEXT   stored text contains TEXT
      --user-type T     external|internal
      --since WHEN      2026-12-01 or -7d / -12h / -30m
      --until WHEN      the same forms
  -n, --limit N         hits to show (default 20)
      --offset N        skip N hits
      --sort HOW        bm25 (default) or date
      --asc             oldest first
      --json            machine output
      --count           print the number of matches
  -r, --regex RE        scan with a regular expression instead of bm25
      --any             OR the words instead of AND
      --no-boost        rank on bm25 alone (default favours prose)
      --no-index        do not refresh stale transcripts first
      --include-meta    also search injected meta/server notes
      --jobs N          index workers

examples:
  cs "borrow law"                bm25 over every transcript
  cs "gate" -p avra -t Bash      one project, one tool
  cs "why is" --kind prompt      the user's own words only
  cs "lane" --agent lane-b2      what a named subagent said
  cs "presize" --since -2d       recent only
  cs "fix" --sort date --asc     oldest first
  cs -r 'ZERO_COST\\.[A-Z_]+'     regex instead of bm25
  cs "x" --json --limit 100      machine output
  cs show 6c31f735 -c 2          one record in full, with neighbours
  cs sessions -p avra            sessions with their titles
  cs stats                       what is indexed
`

// spec is one flag this tool accepts.
type spec struct {
	long, short, dest string
	value, repeat     bool
}

var searchSpecs = []spec{
	{long: "regex", short: "r", dest: "regex", value: true},
	{long: "any", dest: "any"},
	{long: "sort", dest: "sort", value: true},
	{long: "asc", dest: "asc"},
	{long: "no-boost", dest: "no_boost"},
	{long: "no-index", dest: "no_index"},
	{long: "project", short: "p", dest: "project", value: true, repeat: true},
	{long: "cwd", dest: "cwd", value: true, repeat: true},
	{long: "session", short: "s", dest: "session", value: true, repeat: true},
	{long: "branch", dest: "branch", value: true},
	{long: "role", dest: "role", value: true, repeat: true},
	{long: "kind", dest: "kind", value: true, repeat: true},
	{long: "type", dest: "kind", value: true, repeat: true},
	{long: "tool", short: "t", dest: "tool", value: true, repeat: true},
	{long: "agent", dest: "agent", value: true, repeat: true},
	{long: "agent-type", dest: "agent_type", value: true, repeat: true},
	{long: "user-type", dest: "user_type", value: true, repeat: true},
	{long: "mentions", dest: "mentions", value: true, repeat: true},
	{long: "since", dest: "since", value: true},
	{long: "until", dest: "until", value: true},
	{long: "sidechain", dest: "sidechain"},
	{long: "main", dest: "main"},
	{long: "include-meta", dest: "include_meta"},
	{long: "limit", short: "n", dest: "limit", value: true},
	{long: "offset", dest: "offset", value: true},
	{long: "json", dest: "json"},
	{long: "count", dest: "count"},
	{long: "jobs", dest: "jobs", value: true},
}

var indexSpecs = []spec{
	{long: "project", short: "p", dest: "project", value: true, repeat: true},
	{long: "jobs", dest: "jobs", value: true},
}

var showSpecs = []spec{
	{long: "context", short: "c", dest: "context", value: true},
	{long: "thinking", dest: "thinking"},
}

var sessionSpecs = []spec{
	{long: "project", short: "p", dest: "project", value: true, repeat: true},
	{long: "since", dest: "since", value: true},
	{long: "limit", short: "n", dest: "limit", value: true},
}

// parseArgs accepts flags anywhere, unlike the stdlib flag package.
func parseArgs(args []string, specs []spec) (map[string][]string, []string, error) {
	long := map[string]spec{}
	short := map[string]spec{}
	for _, s := range specs {
		long[s.long] = s
		if s.short != "" {
			short[s.short] = s
		}
	}
	out := map[string][]string{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "--") {
			name, val, hasVal := strings.Cut(a[2:], "=")
			sp, ok := long[name]
			if !ok {
				return nil, nil, fmt.Errorf("unknown flag --%s", name)
			}
			if !sp.value {
				if hasVal {
					return nil, nil, fmt.Errorf("flag --%s takes no value", name)
				}
				out[sp.dest] = append(out[sp.dest], "true")
				continue
			}
			if !hasVal {
				if i+1 >= len(args) {
					return nil, nil, fmt.Errorf("flag --%s needs a value", name)
				}
				i++
				val = args[i]
			}
			out[sp.dest] = append(out[sp.dest], val)
			continue
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			name := a[1:]
			sp, ok := short[name]
			if !ok {
				return nil, nil, fmt.Errorf("unknown flag -%s", name)
			}
			if !sp.value {
				out[sp.dest] = append(out[sp.dest], "true")
				continue
			}
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("flag -%s needs a value", name)
			}
			i++
			out[sp.dest] = append(out[sp.dest], args[i])
			continue
		}
		pos = append(pos, a)
	}
	return out, pos, nil
}

type flags map[string][]string

func (f flags) str(k string) string {
	v := f[k]
	if len(v) == 0 {
		return ""
	}
	return v[len(v)-1]
}

func (f flags) list(k string) []string { return f[k] }

func (f flags) on(k string) bool { return f.str(k) == "true" }

func (f flags) num(k string, def int) int {
	s := f.str(k)
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

func defaultJobs() int {
	if n := runtime.NumCPU(); n < 4 {
		return n
	}
	return 4
}

func searchOptions(f flags, pos []string) options {
	o := options{
		Query:       strings.Join(pos, " "),
		Regex:       f.str("regex"),
		Any:         f.on("any"),
		NoBoost:     f.on("no_boost"),
		Sort:        firstNonEmpty(f.str("sort"), "bm25"),
		Asc:         f.on("asc"),
		NoIndex:     f.on("no_index"),
		JSON:        f.on("json"),
		Count:       f.on("count"),
		Limit:       f.num("limit", 20),
		Offset:      f.num("offset", 0),
		Jobs:        f.num("jobs", defaultJobs()),
		Projects:    f.list("project"),
		Cwd:         f.list("cwd"),
		Sessions:    f.list("session"),
		Branch:      f.str("branch"),
		Roles:       f.list("role"),
		Kinds:       f.list("kind"),
		Tools:       f.list("tool"),
		Agents:      f.list("agent"),
		AgentT:      f.list("agent_type"),
		UserType:    f.list("user_type"),
		Mentions:    f.list("mentions"),
		Since:       f.str("since"),
		Until:       f.str("until"),
		Sidechain:   f.on("sidechain"),
		Main:        f.on("main"),
		IncludeMeta: f.on("include_meta"),
	}
	if o.Main {
		o.Sidechain = false
	}
	if o.Limit < 1 {
		o.Limit = 20
	}
	return o
}

func usageErr(err error, specs []spec) {
	fmt.Fprintf(os.Stderr, "cs: %v\n", err)
	var names []string
	for _, s := range specs {
		if s.short != "" {
			names = append(names, "-"+s.short+"/--"+s.long)
		} else {
			names = append(names, "--"+s.long)
		}
	}
	fmt.Fprintf(os.Stderr, "flags: %s\n", strings.Join(names, " "))
	os.Exit(2)
}

func main() {
	args := os.Args[1:]
	e := defaultEnv()

	if len(args) == 0 {
		fmt.Print(helpText)
		return
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(helpText)
		return
	case "--version", "version", "-v":
		fmt.Println("cs " + Version())
		return
	}

	cmd := args[0]
	switch cmd {
	case "index", "show", "sessions", "stats", "path", "search":
		args = args[1:]
	default:
		cmd = "search"
	}

	switch cmd {
	case "index":
		m, _, err := parseArgs(args, indexSpecs)
		if err != nil {
			usageErr(err, indexSpecs)
		}
		f := flags(m)
		os.Exit(runIndexCmd(e, f.list("project"), f.num("jobs", defaultJobs())))
	case "show":
		m, pos, err := parseArgs(args, showSpecs)
		if err != nil {
			usageErr(err, showSpecs)
		}
		f := flags(m)
		if len(pos) != 1 {
			fmt.Fprintln(os.Stderr, "cs: show takes one record id")
			os.Exit(2)
		}
		os.Exit(runShow(e, pos[0], f.num("context", 0), f.on("thinking")))
	case "sessions":
		m, _, err := parseArgs(args, sessionSpecs)
		if err != nil {
			usageErr(err, sessionSpecs)
		}
		f := flags(m)
		os.Exit(runSessions(e, f.list("project"), f.str("since"), f.num("limit", 40)))
	case "stats":
		os.Exit(runStats(e))
	case "path":
		os.Exit(runPath(e))
	default:
		m, pos, err := parseArgs(args, searchSpecs)
		if err != nil {
			usageErr(err, searchSpecs)
		}
		f := flags(m)
		o := searchOptions(f, pos)
		if o.Query == "" && o.Regex == "" {
			fmt.Print(helpText)
			return
		}
		os.Exit(runSearch(e, o))
	}
}
