package ui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"
)

func TestServesThePagesWithAStrictPolicy(t *testing.T) {
	h := Handler()
	for _, tc := range []struct {
		path, want, ctype string
		code              int
	}{
		{"/", "AnvisPanel", "text/html", 200},
		{"/users", "AnvisPanel", "text/html", 200}, // an app route loads the page
		{"/js/main.js", "keySignIn", "javascript", 200},
		{"/js/views/login.js", "Ikki bosqichli", "javascript", 200},
		{"/app.css", "--blue", "text/css", 200},
		{"/logo.svg", "<svg", "image/svg", 200},
		{"/nosuch.js", "", "", 404},
		{"/../ui.go", "", "", 404},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) ||
			!strings.Contains(rec.Header().Get("Content-Type"), tc.ctype) {
			t.Errorf("%s: %d %q %q", tc.path, rec.Code, rec.Header().Get("Content-Type"), rec.Body.String()[:min(60, rec.Body.Len())])
		}
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe") {
			t.Errorf("%s: policy %q", tc.path, csp)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

func scripts(t *testing.T) map[string]string {
	out := map[string]string{}
	err := fs.WalkDir(static, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".js") {
			return err
		}
		b, err := static.ReadFile(p)
		out[strings.TrimPrefix(p, "static/")] = string(b)
		return err
	})
	if err != nil || len(out) < 10 {
		t.Fatalf("%d scripts: %v", len(out), err)
	}
	return out
}

// The pages build no HTML from data: no innerHTML or similar anywhere in the scripts.
func TestScriptsNeverBuildHTMLFromStrings(t *testing.T) {
	for name, src := range scripts(t) {
		for _, bad := range []string{`setAttribute("style"`, "innerHTML", "outerHTML", "insertAdjacentHTML", "document.write",
			"eval(", "new Function", "setTimeout(\"", "javascript:"} {
			if strings.Contains(src, bad) {
				t.Errorf("%s uses %s", name, bad)
			}
		}
	}
}

// Every module a script imports exists, and every name it imports is exported there:
// a typo would otherwise only show as a blank page in a browser.
func TestImportsResolve(t *testing.T) {
	all := scripts(t)
	imp := regexp.MustCompile(`(?m)^import\s+(?:\{([^}]*)\}\s+from\s+)?"([^"]+)";`)
	exp := regexp.MustCompile(`(?m)^export\s+(?:async\s+)?(?:function|const|let|class)\s+([A-Za-z0-9_$]+)`)
	exports := map[string]map[string]bool{}
	for name, src := range all {
		exports[name] = map[string]bool{}
		for _, m := range exp.FindAllStringSubmatch(src, -1) {
			exports[name][m[1]] = true
		}
	}
	for name, src := range all {
		for _, m := range imp.FindAllStringSubmatch(src, -1) {
			target := path.Join(path.Dir(name), m[2])
			if _, ok := all[target]; !ok {
				t.Errorf("%s imports %s: no such file", name, m[2])
				continue
			}
			for _, n := range strings.Split(m[1], ",") {
				if n = strings.TrimSpace(n); n != "" && !exports[target][n] {
					t.Errorf("%s imports %s from %s: not exported", name, n, m[2])
				}
			}
		}
	}
	// the entry point loads every page
	for name := range all {
		if strings.HasPrefix(name, "js/views/") && !strings.Contains(all["js/main.js"], `"./`+strings.TrimPrefix(name, "js/")+`"`) {
			t.Errorf("main.js does not load %s", name)
		}
	}
}
