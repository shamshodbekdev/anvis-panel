package importer

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// The previous panel's Python and Node.js sites (its `python` and `nodejs` tables, one row per
// site) become apps of the site's account (docs/ISPMGR-COMPAT.md, "Python and Node.js sites"):
// the program runs in the account's container from the site's directory, and the site is
// served from the app's socket once the account is moved. Python's CGI mode stays a CGI site.

// pythonCGI is the python table's work_mode of "CGI (Apache + Python)"; the other is its
// own web server.
const pythonCGI = "0"

// listenSocket is listen_type's unix socket (the other is a TCP port).
const listenSocket = "0"

var appNameBad = regexp.MustCompile(`[^a-z0-9_-]+`)

// appName is the site's name as an app's ([a-z0-9][a-z0-9_-]{0,39}), unique in the account.
func appName(site string, taken map[string]bool) string {
	n := strings.Trim(appNameBad.ReplaceAllString(strings.ToLower(strings.ReplaceAll(site, ".", "-")), "-"), "-_")
	if n == "" {
		n = "site"
	}
	if len(n) > 36 {
		n = strings.TrimRight(n[:36], "-_")
	}
	name := n
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("%s-%d", n, i)
	}
	taken[name] = true
	return name
}

// relDir is dir relative to the account's home ("" when it is the home or outside it).
func relDir(home, dir string) string {
	if home == "" || dir == "" {
		return ""
	}
	rel, err := filepath.Rel(filepath.Clean(home), filepath.Clean(dir))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return ""
	}
	return rel
}

// shellQuote quotes one word for sh.
func shellQuote(s string) string {
	if s != "" && regexp.MustCompile(`^[A-Za-z0-9_./:=@%+-]+$`).MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// envLines turns the app's environment, as the previous panel kept it (a JSON object or
// KEY=value lines), into KEY=value lines; anything else is dropped.
func envLines(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	key := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	var out []string
	var obj map[string]any
	if json.Unmarshal([]byte(raw), &obj) == nil {
		for k, v := range obj {
			s := fmt.Sprint(v)
			if key.MatchString(k) && !strings.ContainsAny(s, "\n\r\x00") {
				out = append(out, k+"="+s)
			}
		}
		sort.Strings(out)
		return strings.Join(out, "\n")
	}
	for _, l := range strings.Split(raw, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if ok && key.MatchString(k) && !strings.ContainsRune(v, 0) {
			out = append(out, k+"="+v)
		}
	}
	return strings.Join(out, "\n")
}

// siteApps reads the python and nodejs tables; a database without them (an older panel) has none.
func (r *reader) siteApps(sn *store.Snapshot, siteIdx map[string]int) {
	homes := map[string]string{}
	for _, a := range sn.Accounts {
		homes[a.Name] = a.Home
	}
	taken := map[string]map[string]bool{}
	add := func(siteID string, a store.App) {
		i, ok := siteIdx[siteID]
		if !ok {
			return
		}
		st := sn.Sites[i]
		if st.Account == "" {
			return
		}
		if taken[st.Account] == nil {
			taken[st.Account] = map[string]bool{}
		}
		a.Account = st.Account
		a.Name = appName(st.Name, taken[st.Account])
		a.Dir = relDir(homes[st.Account], st.Docroot)
		if a.Socket {
			a.Domain = st.Name
		}
		a.Active = st.Active
		sn.Apps = append(sn.Apps, a)
	}
	r.optional(`SELECT site_id, COALESCE(version, ''), COALESCE(CAST(work_mode AS CHAR), ''),
		COALESCE(server_path, ''), COALESCE(server_args, ''), COALESCE(CAST(listen_type AS CHAR), '')
		FROM python ORDER BY id`, func(c []string) {
		if c[2] == pythonCGI || c[3] == "" {
			return
		}
		cmd := "anvis-python " + shellQuote(c[3])
		if args := strings.TrimSpace(c[4]); args != "" {
			cmd += " " + args // as the previous panel passed them: words for the shell
		}
		add(c[0], store.App{Runtime: "python", Version: c[1], Command: cmd, Socket: c[5] == listenSocket})
	})
	r.optional(`SELECT site_id, COALESCE(version, ''), COALESCE(start_command, ''), COALESCE(custom_start_command, ''),
		COALESCE(CAST(run_before_start AS CHAR), ''), COALESCE(before_start_command, ''),
		COALESCE(CAST(listen_type AS CHAR), ''), COALESCE(app_env, ''), COALESCE(server_path, '')
		FROM nodejs ORDER BY id`, func(c []string) {
		cmd := strings.TrimSpace(c[3])
		if cmd == "" {
			cmd = strings.TrimSpace(c[2])
		}
		if cmd == "" && c[8] != "" {
			cmd = "node " + shellQuote(c[8])
		}
		if cmd == "" {
			cmd = "npm start"
		}
		if before := strings.TrimSpace(c[5]); before != "" && (c[4] == "on" || c[4] == "1") {
			cmd = "sh -c " + shellQuote(before+" && exec "+cmd)
		}
		version := c[1]
		if i := strings.IndexByte(version, '.'); i > 0 {
			version = version[:i] // the runtime has majors: 20.11.1 -> 20
		}
		add(c[0], store.App{Runtime: "node", Version: version, Command: cmd, Socket: c[6] == listenSocket,
			Env: envLines(c[7])})
	})
}

// optional is each for a table that an older panel does not have.
func (r *reader) optional(q string, fn func([]string)) {
	if r.err != nil {
		return
	}
	saved := r.err
	r.each(q, fn)
	if r.err != nil && missingTable(r.err) {
		r.err = saved
	}
}

func missingTable(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "no such table") || strings.Contains(m, "doesn't exist")
}
