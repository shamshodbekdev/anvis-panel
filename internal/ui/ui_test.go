package ui

import (
	"net/http"
	"net/http/httptest"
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
		{"/app.js", "textContent", "javascript", 200},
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

// The page builds no HTML from data: no innerHTML or similar anywhere in the script.
func TestScriptNeverBuildsHTMLFromStrings(t *testing.T) {
	b, err := static.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`setAttribute("style"`, "innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("app.js uses %s", bad)
		}
	}
}
