package ui

import (
	"encoding/json"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// dictionary reads i18n/<lang>.js: one `"uzbek": "translation",` per line.
func dictionary(t *testing.T, lang string) map[string]string {
	t.Helper()
	b, err := fs.ReadFile(static, "static/js/i18n/"+lang+".js")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`^\s*("(?:[^"\\]|\\.)*")\s*:\s*("(?:[^"\\]|\\.)*"),$`)
	out := map[string]string{}
	for i, l := range strings.Split(string(b), "\n") {
		l = strings.TrimRight(l, "\r")
		if !strings.HasPrefix(strings.TrimSpace(l), `"`) {
			continue
		}
		m := line.FindStringSubmatch(l)
		if m == nil {
			t.Fatalf("%s.js:%d: not a `\"key\": \"value\",` line", lang, i+1)
		}
		var k, v string
		if json.Unmarshal([]byte(m[1]), &k) != nil || json.Unmarshal([]byte(m[2]), &v) != nil {
			t.Fatalf("%s.js:%d: bad string", lang, i+1)
		}
		if _, dup := out[k]; dup {
			t.Errorf("%s.js: %q twice", lang, k)
		}
		out[k] = v
	}
	if len(out) < 100 {
		t.Fatalf("%s.js: only %d entries", lang, len(out))
	}
	return out
}

// pageText: every string of the pages' scripts that people read, as the dictionaries
// write it (a template's ${…} as {}). Class lists, keys and the like are left out.
func pageText(t *testing.T) []string {
	t.Helper()
	css, err := fs.ReadFile(static, "static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	classes := map[string]bool{}
	for _, m := range regexp.MustCompile(`\.([a-zA-Z][\w-]*)`).FindAllStringSubmatch(string(css), -1) {
		classes[m[1]] = true
	}
	lit := regexp.MustCompile("\"((?:[^\"\\\\\\n]|\\\\.)*)\"|`((?:[^`\\\\]|\\\\.)*)`")
	tmpl := regexp.MustCompile(`\$\{[^}]*\}`)
	comment := regexp.MustCompile(`(?m)^\s*//.*$|/\*[\s\S]*?\*/`)
	notText := regexp.MustCompile(`^(#|/|\.|\[|\(|https?:|image/|text/|application/|[a-z]+\[|[a-z_.]+\.[a-z]+$|M\d|\d|@\w+$|[A-Z]+$|[a-z-]+:)`)
	word := regexp.MustCompile(`^[a-z][\w-]*$`)
	key := regexp.MustCompile(`^[a-z_][a-z0-9_.\-]*$`)
	code := regexp.MustCompile(`=>|;\s*$|^\w+\(|var\(--`)
	ignore := map[string]bool{ // names, codes and examples, the same in every language
		"Escape": true, "Enter": true, "Tab": true, "ArrowDown": true, "ArrowUp": true, "Content-Type": true,
		"ArrowLeft": true, "ArrowRight": true, "Backspace": true, "Delete": true, "Del": true, "CapsLock": true, "Ctrl+S": true,
		"Files": true, "input, textarea, select": true, "UTF-8": true, "JavaScript": true, "Markdown": true, "Python": true,
		"Shell": true, "Apache": true, "input, textarea, select, [contenteditable]": true,
		"AnvisPanel": true, "AnvisPanel —": true, "MySQL": true, "MySQL · localhost": true, "{} · localhost": true, "KB/s": true,
		"T00:00:00Z": true, "ABCD-EFGH": true, "-----BEGIN CERTIFICATE-----": true, "-----BEGIN PRIVATE KEY-----": true,
		"noopener noreferrer": true, "open the panel": true, "acting for": true, "sales support": true,
		"ns1.mening-hostingim.uz ns2.mening-hostingim.uz": true, "L{} {} L{} {} Z": true, "M{} {}h{}v1h-{}z": true,
		"$1 daqiqadan keyin qayta urinib ko'ring.": true, // the end of a template key
		"_» qo'shiladi.":                           true, // "Oldiga «{}» qo'shiladi." with the account's prefix
		// the apps page: runtimes, frameworks and the commands that start them
		"Node.js": true, "Redis": true, "Django (gunicorn)": true, "FastAPI (uvicorn)": true, "Flask (gunicorn)": true,
		"Express / NestJS / Next.js": true, "ssh {}@{}": true, "python bot.py": true, "node bot.js": true, "npm start": true,
		"~/venv/bin/python bot.py": true, "~/venv/bin/uvicorn main:app --uds $ANVIS_SOCKET": true,
		"~/venv/bin/gunicorn --bind unix:$ANVIS_SOCKET app:app": true, "BOT_TOKEN=...\\nTZ=Asia/Tashkent": true,
		"python3.12 -m venv ~/venv\\n~/venv/bin/pip install -r requirements.txt": true,
	}
	seen := map[string]bool{}
	var out []string
	for name, src := range scripts(t) {
		if strings.Contains(name, "/i18n") {
			continue
		}
		src = comment.ReplaceAllString(src, "")
		for _, m := range lit.FindAllStringSubmatch(src, -1) {
			s := m[1]
			if m[2] != "" {
				s = tmpl.ReplaceAllString(m[2], "{}")
			}
			s = strings.TrimSpace(strings.ReplaceAll(s, `\'`, "'"))
			if s == "" || ignore[s] || seen[s] || notText.MatchString(s) || key.MatchString(s) || code.MatchString(s) ||
				!regexp.MustCompile(`[A-Za-z]{2}`).MatchString(s) {
				continue
			}
			allClasses := true
			for _, f := range strings.Fields(s) {
				allClasses = allClasses && word.MatchString(f) && classes[f]
			}
			if allClasses {
				continue
			}
			if !(regexp.MustCompile(`^[A-ZÀ-ÿ«←@0-9]`).MatchString(s) || strings.ContainsAny(s, " '") || strings.Contains(s, "{}")) {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Russian and English say everything the pages say, with the same keys, and every key
// is still written by a page.
func TestDictionariesCoverThePages(t *testing.T) {
	ru, en := dictionary(t, "ru"), dictionary(t, "en")
	for k := range ru {
		if _, ok := en[k]; !ok {
			t.Errorf("en.js lacks %q", k)
		}
	}
	for k := range en {
		if _, ok := ru[k]; !ok {
			t.Errorf("ru.js lacks %q", k)
		}
	}
	for k, v := range ru {
		if strings.Count(k, "{}") != strings.Count(v, "{}") || strings.Count(k, "{}") != strings.Count(en[k], "{}") {
			t.Errorf("%q: the {} parts differ in a translation", k)
		}
	}
	var all strings.Builder
	for name, src := range scripts(t) {
		if !strings.Contains(name, "/i18n") {
			all.WriteString(src)
		}
	}
	for k := range ru { // stale keys: every fixed part of a key is in some page
		for _, part := range strings.Split(k, "{}") {
			if p := strings.TrimSpace(part); p != "" && !strings.Contains(all.String(), p) {
				t.Errorf("no page writes %q (key %q)", p, k)
			}
		}
	}
	for _, s := range pageText(t) { // missing keys
		covered := false
		for k := range ru {
			if strings.Contains(k, s) {
				covered = true
				break
			}
		}
		if !covered {
			t.Errorf("no translation of %q", s)
		}
	}
}
