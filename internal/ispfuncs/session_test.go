package ispfuncs

import (
	"encoding/json"
	"net/url"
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
	// staff, who may act for an account
	_, sid := signIn("billing", staffPW)
	if l := withSession(sid, "webdomain", url.Values{"su": {"uxs1"}}); l.Error != nil || len(l.Elem) != 3 {
		t.Fatalf("staff su: %s", errOf(l))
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
