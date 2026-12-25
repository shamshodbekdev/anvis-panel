package ispfuncs

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/pwhash"
)

// As the mobile panel's dbadmin package reads it: GET /mancgi/dbadmin?auth&elid&plid,
// then the <input> elements pma_username, pma_password and server.
func TestDBAdminSignInForm(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	e.call(t, "uxs1:uxs1 pw", "db.edit", url.Values{"sok": {"ok"}, "name": {"shop"}, "password": {"Long-pw-x"}})
	now := time.Unix(0x60000000, 0)
	h := &DBAdmin{Funcs: e.funcs, PMAURL: "https://node.example/pma/index.php?route=/", Now: func() time.Time { return now }}
	get := func(sid, pair string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/mancgi/dbadmin?"+url.Values{"auth": {sid}, "elid": {pair}, "plid": {""}}.Encode(), nil))
		return w
	}
	sid, _ := e.st.CreateSession(ctx, "uxs1", "account")
	w := get(sid, "uxs1_shop->MySQL")
	if w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Error("the session in the address would go on as the Referer:", w.Header())
	}
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	in := map[string]string{}
	for _, m := range regexp.MustCompile(`name="([^"]+)" value="([^"]*)"`).FindAllStringSubmatch(w.Body.String(), -1) {
		in[m[1]] = m[2]
	}
	user, pw := in["pma_username"], in["pma_password"]
	if !regexp.MustCompile(`^uxs1_S[0-9A-F]{12}$`).MatchString(user) || !strings.HasPrefix(user, "uxs1_S60003840") || len(pw) < 20 || in["server"] != "1" {
		t.Fatalf("%v", in) // expiry: now + 4h = 0x60003840
	}
	if !e.agent.called("db.session.open uxs1 " + user + " " + pwhash.MySQLNative(pw) + " uxs1_shop") {
		t.Errorf("agent: %v", e.agent.calls)
	}
	if !strings.Contains(w.Body.String(), `action="https://node.example/pma/index.php?route=/"`) {
		t.Error("form action")
	}
	if w2 := get(sid, "uxs1_shop->MySQL"); strings.Contains(w2.Body.String(), pw) {
		t.Error("a password used twice")
	}
	// refused: another account's database, a staff or unknown session, a suspended account
	staff, _ := e.st.CreateSession(ctx, "billing", "staff")
	for name, w := range map[string]*httptest.ResponseRecorder{
		"other's database": get(sid, "uxs1_wp->PostgreSQL"),
		"unknown database": get(sid, "uxs2_x->MySQL"),
		"staff session":    get(staff, "uxs1_shop->MySQL"),
		"no session":       get("", "uxs1_shop->MySQL"),
		"bad session":      get(strings.Repeat("a", 64), "uxs1_shop->MySQL"),
	} {
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	if w := get(sid, "uxs1_shop->MySQL"); w.Code != http.StatusForbidden {
		t.Errorf("suspended: %d", w.Code)
	}
	if _, err := e.funcs.SweepDBSessions(ctx, now); err != nil || !e.agent.called("db.session.sweep 1610612736") {
		t.Errorf("sweep %v %v", err, e.agent.calls)
	}
}
