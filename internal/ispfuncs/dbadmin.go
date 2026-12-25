package ispfuncs

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/pwhash"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// DBSessionAgent makes and sweeps the short-lived MySQL users phpMyAdmin signs in with.
type DBSessionAgent interface {
	OpenDBSession(ctx context.Context, account, name, hash, db string) error
	SweepDBSessions(ctx context.Context, before time.Time) ([]string, error)
}

// DBSessionTTL is how long a phpMyAdmin sign-in works.
const DBSessionTTL = 4 * time.Hour

// DBAdmin is /mancgi/dbadmin, the previous panel's phpMyAdmin sign-in: with
// auth=<an account's session> and elid=<"name->MySQL">, it answers with phpMyAdmin's
// login form filled in (pma_username, pma_password, server), as the mobile panel
// reads it. The previous panel handed out the database user's own password; this
// one has none to give (only hashes are kept), so the form signs in as a MySQL user
// made for this sign-in alone: one database, no GRANT, gone after DBSessionTTL or
// when the account is suspended or the database dropped.
type DBAdmin struct {
	Funcs *Funcs
	// PMAURL is phpMyAdmin's address for the form's action ("" leaves the action empty).
	PMAURL string
	Log    *slog.Logger
	Now    func() time.Time // tests
}

var dbAdminPage = template.Must(template.New("dbadmin").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><meta name="referrer" content="no-referrer"><title>phpMyAdmin</title></head>
<body><form id="pma" method="post" action="{{.Action}}">
<input type="hidden" name="pma_username" value="{{.User}}">
<input type="hidden" name="pma_password" value="{{.Password}}">
<input type="hidden" name="server" value="1">
<input type="hidden" name="db" value="{{.DB}}">
<noscript><button type="submit">phpMyAdmin</button></noscript>
</form></body></html>
`))

func (h *DBAdmin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// the address carries the session (auth=): the form's post to phpMyAdmin must not send
	// it on as the Referer (into phpMyAdmin's and the web server's logs)
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	user, password, db, err := h.open(r.Context(), r.FormValue("auth"), r.FormValue("elid"))
	if err != nil {
		status := http.StatusInternalServerError
		var deny denied
		if errors.As(err, &deny) {
			status = http.StatusForbidden
		} else {
			if h.Log != nil {
				h.Log.Error("dbadmin failed", "err", err)
			}
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action https:")
	_ = dbAdminPage.Execute(w, map[string]string{"Action": h.PMAURL, "User": user, "Password": password, "DB": db})
}

type denied struct{ why string }

func (d denied) Error() string { return "dbadmin: " + d.why }

// open checks the session and the database and makes the sign-in's MySQL user.
func (h *DBAdmin) open(ctx context.Context, sid, pair string) (user, password, db string, err error) {
	f := h.Funcs
	if sid == "" || len(sid) > 128 {
		return "", "", "", denied{"no session"}
	}
	name, kind, err := f.Store.Session(ctx, sid)
	if err != nil || kind != "account" {
		return "", "", "", denied{"no account session"}
	}
	acc, err := f.Store.Account(ctx, name)
	if err != nil || !acc.Active {
		return "", "", "", denied{"account unavailable"}
	}
	db, server, _ := strings.Cut(pair, "->")
	if server == "" {
		server = mysqlServer
	}
	owner, err := f.Store.DatabaseOwner(ctx, server, db)
	if errors.Is(err, store.ErrNotFound) || (err == nil && (owner != acc.Name || server != mysqlServer)) {
		return "", "", "", denied{"not the account's database"}
	} else if err != nil {
		return "", "", "", err
	}
	if err := f.needAgent(); err != nil {
		return "", "", "", err
	}
	sa, ok := f.Agent.(DBSessionAgent)
	if !ok {
		return "", "", "", errors.New("the node agent cannot open phpMyAdmin sessions")
	}
	now := time.Now
	if h.Now != nil {
		now = h.Now
	}
	var buf [20]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", "", "", err
	}
	password = base64.RawURLEncoding.EncodeToString(buf[:18])
	user = fmt.Sprintf("%s_S%08X%04X", acc.Name, uint32(now().Add(DBSessionTTL).Unix()), binary.BigEndian.Uint16(buf[18:]))
	if len(user) > 32 {
		return "", "", "", fmt.Errorf("account name %q too long for a MySQL session user", acc.Name)
	}
	err = sa.OpenDBSession(ctx, acc.Name, user, pwhash.MySQLNative(password), db)
	e := store.AuditEntry{Actor: acc.Name, Action: "dbadmin", Target: db} // never the password
	if err != nil {
		e.Result = err.Error()
	}
	_ = f.Store.Audit(ctx, e)
	if err != nil {
		return "", "", "", err
	}
	return user, password, db, nil
}

// SweepDBSessions drops the expired phpMyAdmin users; anvisd runs it every few minutes.
func (f *Funcs) SweepDBSessions(ctx context.Context, now time.Time) ([]string, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	sa, ok := f.Agent.(DBSessionAgent)
	if !ok {
		return nil, nil
	}
	return sa.SweepDBSessions(ctx, now)
}
