package ispfuncs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSessionSignInAndOut(t *testing.T) {
	e := newWriteEnv(t)
	signIn := func(user, pw string) (doc, string) {
		d := e.call(t, "", "auth", url.Values{"username": {user}, "password": {pw}})
		return d, formValue(d, "auth")
	}
	withSession := func(id, fn string, v url.Values) doc {
		if v == nil {
			v = url.Values{}
		}
		v.Set("auth", id)
		return e.call(t, "", fn, v)
	}
	// a hosting account
	d, id := signIn("uxs1", "uxs1 pw")
	if d.Error != nil || len(id) != 64 || formValue(d, "user") != "uxs1" || formValue(d, "level") != "16" {
		t.Fatalf("%v %q", d.raw, id)
	}
	if l := withSession(id, "webdomain", nil); l.Error != nil || len(l.Elem) != 3 {
		t.Fatalf("session call: %s %d", errOf(l), len(l.Elem))
	}
	if w := withSession(id, "whoami", nil); formValue(w, "user") != "uxs1" || formValue(w, "level") != "16" {
		t.Errorf("whoami: %v", w.raw)
	}
	// staff, who may act for an account
	_, sid := signIn("billing", staffPW)
	if l := withSession(sid, "webdomain", url.Values{"su": {"uxs1"}}); l.Error != nil || len(l.Elem) != 3 {
		t.Fatalf("staff su: %s", errOf(l))
	}
	if w := withSession(sid, "whoami", url.Values{"su": {"uxs1"}}); formValue(w, "user") != "uxs1" {
		t.Errorf("whoami after su: %v", w.raw)
	}
	if w := withSession(sid, "whoami", nil); formValue(w, "user") != "billing" || formValue(w, "level") != "30" {
		t.Errorf("staff whoami: %v", w.raw)
	}
	// the same answer for a wrong password, an unknown user, a suspended account
	for _, c := range [][2]string{{"uxs1", "wrong"}, {"nobody", "x"}, {"uxs2", "uxs2 pw"}, {"uxs1", ""}} {
		if d, id := signIn(c[0], c[1]); errOf(d) != "auth/badpassword" || id != "" {
			t.Errorf("%v: %s", c, errOf(d))
		}
	}
	// suspension ends the session at once
	if d := e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatal(errOf(d))
	}
	if l := withSession(id, "webdomain", nil); errOf(l) != "auth/badpassword" {
		t.Error("suspended account's session still works")
	}
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if l := withSession(id, "webdomain", nil); l.Error != nil {
		t.Error("resumed account's session")
	}
	// a new password ends the sessions
	e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "passwd": {"new pw 1"}})
	if l := withSession(id, "webdomain", nil); l.Error == nil {
		t.Error("session survived a password change")
	}
	// logout
	if d := withSession(sid, "logout", nil); d.Error != nil {
		t.Fatal(errOf(d))
	}
	if l := withSession(sid, "webdomain", url.Values{"su": {"uxs1"}}); l.Error == nil {
		t.Error("session works after logout")
	}
	if l := withSession("0123", "webdomain", nil); errOf(l) != "auth/badpassword" {
		t.Error("made-up session")
	}
}

// The mobile panel's phpMyAdmin sign-in opens a session of the account with su,
// reads auth.$id, and closes it with func=logon.
func TestSuOpensAnAccountSession(t *testing.T) {
	e := newWriteEnv(t)
	d := e.call(t, admin(), "su", url.Values{"elid": {"uxs1"}})
	var auth struct {
		ID string `json:"$id"`
	}
	if d.Error != nil || json.Unmarshal(d.raw["auth"], &auth) != nil || len(auth.ID) != 64 {
		t.Fatalf("%s %s", errOf(d), d.raw["auth"])
	}
	v := url.Values{"auth": {auth.ID}}
	if l := e.call(t, "", "webdomain", v); l.Error != nil || len(l.Elem) != 3 {
		t.Fatalf("su session: %s", errOf(l))
	}
	if l := e.call(t, "", "user", v); len(l.Elem) > 1 {
		t.Error("su session is more than the account")
	}
	if d := e.call(t, "", "logon", url.Values{"auth": {auth.ID}}); d.Error != nil {
		t.Fatal(errOf(d))
	}
	if l := e.call(t, "", "webdomain", v); l.Error == nil {
		t.Error("session survived logon")
	}
	// only who manages the account; never a suspended one
	if d := e.call(t, "uxs1:uxs1 pw", "su", url.Values{"elid": {"custom"}}); errOf(d) != "missed/elid" {
		t.Errorf("account su: %s", errOf(d))
	}
	if d := e.call(t, "uxs1:uxs1 pw", "su", url.Values{"elid": {"uxs1"}}); errOf(d) != "missed/elid" {
		t.Errorf("self su: %s", errOf(d))
	}
	if d := e.call(t, admin(), "su", url.Values{"elid": {"uxs2"}}); errOf(d) != "access/" && d.Error == nil {
		t.Errorf("suspended account: %s", errOf(d))
	}
}

// hosting-service (app/ispmanager.py new_session_key): session.newkey as the
// administrator with username and key = secrets.token_hex(32), then the customer's
// browser opens /ispmgr?func=auth&username=<u>&key=<key>.
func TestOneTimeKeySignIn(t *testing.T) {
	e := newWriteEnv(t)
	key := strings.Repeat("ab12", 16)
	if d := e.call(t, admin(), "session.newkey", url.Values{"username": {"uxs1"}, "key": {key}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	// the browser: sent on to the panel's page, the key in the fragment, nothing spent
	browser := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		e.srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ispmgr?func=auth&username=uxs1&key="+key, nil))
		return w
	}
	for range 2 {
		w := browser()
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/#key="+key+"&username=uxs1" ||
			w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%d %v", w.Code, w.Header())
		}
	}
	// the page spends the key once
	spend := func(user, k string) (doc, string) {
		d := e.call(t, "", "auth", url.Values{"username": {user}, "key": {k}})
		return d, formValue(d, "auth")
	}
	if d, _ := spend("uxs2", key); errOf(d) != "auth/badpassword" {
		t.Errorf("another name: %s", errOf(d))
	}
	d, id := spend("uxs1", key)
	if d.Error != nil || len(id) != 64 || formValue(d, "user") != "uxs1" || formValue(d, "level") != "16" {
		t.Fatalf("%s %v", errOf(d), d.raw)
	}
	if l := e.call(t, "", "webdomain", url.Values{"auth": {id}}); l.Error != nil {
		t.Errorf("the session: %s", errOf(l))
	}
	if d, _ := spend("uxs1", key); errOf(d) != "auth/badpassword" {
		t.Error("a key worked twice")
	}

	// a suspended account cannot use its key
	e.call(t, admin(), "session.newkey", url.Values{"username": {"uxs2"}, "key": {key}})
	if d, _ := spend("uxs2", key); errOf(d) != "auth/badpassword" {
		t.Error("suspended account signed in")
	}
	// bad shapes are refused before the store is asked
	for _, k := range []string{"short", strings.Repeat("x", 257), key + "!", key + " "} {
		if d, _ := spend("uxs1", k); errOf(d) != "auth/badpassword" {
			t.Errorf("%q: %s", k, errOf(d))
		}
		if d := e.call(t, admin(), "session.newkey", url.Values{"username": {"uxs1"}, "key": {k}}); errOf(d) != "value/key" {
			t.Errorf("newkey %q: %s", k, errOf(d))
		}
	}
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ispmgr?func=auth&username=uxs1&key=short", nil))
	if w.Code == http.StatusSeeOther {
		t.Error("a bad key was sent on")
	}
}

func TestNewKeyWhoMay(t *testing.T) {
	e := newWriteEnv(t)
	key := strings.Repeat("cd34", 16)
	// unknown account: the answer hosting-service's tests expect
	if d := e.call(t, admin(), "session.newkey", url.Values{"username": {"nobody"}, "key": {key}}); errOf(d) != "missed/users" {
		t.Errorf("unknown: %s", errOf(d))
	}
	// an account cannot make keys, for itself or another
	if d := e.call(t, "uxs1:uxs1 pw", "session.newkey", url.Values{"username": {"uxs1"}, "key": {key}}); errOf(d) != "access/session.newkey" {
		t.Errorf("account: %s", errOf(d))
	}
	// staff accounts and administrators are not reached this way
	if d := e.call(t, admin(), "session.newkey", url.Values{"username": {"billing"}, "key": {key}}); errOf(d) != "missed/users" {
		t.Errorf("staff: %s", errOf(d))
	}
	// a reseller, for its own clients only (uxs2 is res1's, uxs1 is not)
	if d := e.call(t, "res1:res1 pw", "session.newkey", url.Values{"username": {"uxs2"}, "key": {key}}); d.Error != nil {
		t.Errorf("reseller's client: %s", errOf(d))
	}
	if d := e.call(t, "res1:res1 pw", "session.newkey", url.Values{"username": {"uxs1"}, "key": {key}}); errOf(d) != "missed/users" {
		t.Errorf("another client: %s", errOf(d))
	}
}
