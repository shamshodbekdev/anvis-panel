// Package ui serves the panel's own pages. They are static files that talk to /ispmgr
// with a session (func=auth), so everything they do goes through the same functions,
// checks and audit log as the billing system and the mobile panel.
package ui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed static
var static embed.FS

// Handler serves the pages. Every response carries a strict policy: scripts and styles
// only from the panel itself, no frames, no third-party connections.
func Handler() http.Handler {
	files, _ := fs.Sub(static, "static")
	fsrv := http.FileServerFS(files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
			"connect-src 'self'; font-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-cache")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		p := path.Clean("/" + r.URL.Path)
		if p == "/" || !strings.Contains(path.Base(p), ".") {
			r = r.Clone(r.Context())
			r.URL.Path = "/" // the app's own routes (#...) all load the page
		}
		fsrv.ServeHTTP(w, r)
	})
}
