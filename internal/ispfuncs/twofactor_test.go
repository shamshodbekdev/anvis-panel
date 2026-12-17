package ispfuncs

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/totp"
)

// twoFactorEnv: a fixed clock, moved by hand, so codes never depend on timing.
func twoFactorEnv(t *testing.T) (*writeEnv, *clock) {
	e := newWriteEnv(t)
	c := &clock{time.Unix(1797480000, 0)}
	e.auth.Now = c.now
	return e, c
}

func code(t *testing.T, secret string, at time.Time) string {
	k, err := totp.Decode(secret)
	if err != nil {
		t.Fatal(err)
	}
	return totp.Code(k, totp.Step(at), 6)
}

// enable turns two-factor sign-in on for user through the functions, as the panel's
// page does, and returns the secret and the recovery codes.
func enable(t *testing.T, e *writeEnv, c *clock, auth string) (string, []string) {
	t.Helper()
	d := e.call(t, auth, "totp.setup", nil)
	secret := formValue(d, "secret")
	if d.Error != nil || len(secret) != 32 || !strings.HasPrefix(formValue(d, "uri"), "otpauth://totp/AnvisPanel:") {
		t.Fatalf("setup: %s %v", errOf(d), d.raw)
	}
	rows := strings.Split(formValue(d, "qr"), "\n")
	if len(rows) < 21 || len(rows[0]) != len(rows) || strings.Trim(strings.Join(rows, ""), "01") != "" {
		t.Fatalf("qr: %d rows", len(rows))
	}
	if d := e.call(t, auth, "totp.enable", url.Values{"code": {"000000"}}); errOf(d) != "value/code" && code(t, secret, c.t) != "000000" {
		t.Fatalf("a wrong code enabled it: %s", errOf(d))
	}
	d = e.call(t, auth, "totp.enable", url.Values{"code": {code(t, secret, c.t)}})
	rec := strings.Fields(formValue(d, "recovery"))
	if d.Error != nil || len(rec) != RecoveryCodes || len(rec[0]) != 9 {
		t.Fatalf("enable: %s %v", errOf(d), rec)
	}
	return secret, rec
}

func TestTwoFactorSignIn(t *testing.T) {
	e, c := twoFactorEnv(t)
	u := "uxs1:uxs1 pw"
	if d := e.call(t, u, "totp", nil); formValue(d, "enabled") != "off" {
		t.Fatalf("%v", d.raw)
	}
	secret, rec := enable(t, e, c, u)
	if d := e.call(t, "", "auth", url.Values{"username": {"uxs1"}, "password": {"uxs1 pw"}}); d.Error != nil {
		// the password alone no longer works, not even per request
		if errOf(d) != "auth/totp" {
			t.Fatalf("no code: %s", errOf(d))
		}
	} else {
		t.Fatal("signed in without a code")
	}
	if d := e.call(t, u, "webdomain", nil); errOf(d) != "auth/badpassword" {
		t.Fatalf("authinfo with two-factor on: %s", errOf(d))
	}
	signIn := func(code string) doc {
		return e.call(t, "", "auth", url.Values{"username": {"uxs1"}, "password": {"uxs1 pw"}, "totp": {code}})
	}
	// the code it was enabled with is spent: the next period's code works, once
	if d := signIn(code(t, secret, c.t)); errOf(d) != "auth/totp" {
		t.Fatalf("enabling code reused: %s", errOf(d))
	}
	c.add(30 * time.Second)
	d := signIn(code(t, secret, c.t))
	if d.Error != nil || len(formValue(d, "auth")) != 64 {
		t.Fatalf("with code: %s", errOf(d))
	}
	if d := signIn(code(t, secret, c.t)); errOf(d) != "auth/totp" {
		t.Fatal("a code used twice")
	}
	// a wrong password never reaches the code question
	if d := e.call(t, "", "auth", url.Values{"username": {"uxs1"}, "password": {"wrong"}, "totp": {"123456"}}); errOf(d) != "auth/badpassword" {
		t.Fatalf("wrong password: %s", errOf(d))
	}
	// a recovery code, once, in any case and without the dash
	if d := signIn(strings.ToLower(strings.ReplaceAll(rec[0], "-", ""))); d.Error != nil {
		t.Fatalf("recovery: %s", errOf(d))
	}
	if d := signIn(rec[0]); errOf(d) != "auth/totp" {
		t.Fatal("recovery code used twice")
	}
	sid := formValue(d, "auth")
	sess := func(fn string, v url.Values) doc {
		if v == nil {
			v = url.Values{}
		}
		v.Set("auth", sid)
		return e.call(t, "", fn, v)
	}
	if d := sess("totp", nil); formValue(d, "enabled") != "on" || formValue(d, "recovery") != "9" {
		t.Fatalf("%v", d.raw)
	}
	if d := sess("totp.setup", nil); errOf(d) != "exists/totp" {
		t.Fatalf("setup while on: %s", errOf(d))
	}
	// off: only with a code
	if d := sess("totp.disable", url.Values{"code": {"999999"}}); errOf(d) != "value/code" {
		t.Fatalf("disable without a right code: %s", errOf(d))
	}
	c.add(30 * time.Second)
	if d := sess("totp.disable", url.Values{"code": {code(t, secret, c.t)}}); d.Error != nil {
		t.Fatalf("disable: %s", errOf(d))
	}
	if d := e.call(t, u, "webdomain", nil); d.Error != nil {
		t.Fatalf("authinfo after disabling: %s", errOf(d))
	}
}

func TestTwoFactorWhoMay(t *testing.T) {
	e, c := twoFactorEnv(t)
	enable(t, e, c, "uxs1:uxs1 pw")
	// staff acting for an account: may look and turn it off (a lost phone), not set it up
	if d := e.call(t, admin(), "totp", url.Values{"su": {"uxs1"}}); formValue(d, "enabled") != "on" {
		t.Fatalf("%v", d.raw)
	}
	for _, fn := range []string{"totp.setup", "totp.enable"} {
		if d := e.call(t, admin(), fn, url.Values{"su": {"uxs1"}}); errOf(d) != "access/"+fn {
			t.Errorf("%s for another: %s", fn, errOf(d))
		}
	}
	if d := e.call(t, admin(), "totp.disable", url.Values{"su": {"uxs1"}}); d.Error != nil {
		t.Fatal(errOf(d))
	}
	if on, _ := e.st.TOTPEnabled(t.Context(), "uxs1"); on {
		t.Fatal("still on")
	}
	log, _ := e.st.AuditLog(t.Context(), 1)
	if len(log) != 1 || log[0].Action != "totp.disable" || log[0].Actor != "billing as uxs1" {
		t.Fatalf("%+v", log)
	}
	// one account cannot reach another's
	if d := e.call(t, "custom:custom pw", "totp.disable", url.Values{"su": {"uxs1"}}); errOf(d) != "access/su" {
		t.Fatalf("%s", errOf(d))
	}
	// enable without setup
	if d := e.call(t, "custom:custom pw", "totp.enable", url.Values{"code": {"123456"}}); errOf(d) != "value/totp" {
		t.Fatalf("%s", errOf(d))
	}
}

func TestSignInThrottle(t *testing.T) {
	e, c := twoFactorEnv(t)
	th := NewThrottle()
	th.Now = c.now
	e.auth.Throttle = th
	signIn := func(pw string) doc {
		return e.call(t, "", "auth", url.Values{"username": {"uxs1"}, "password": {pw}})
	}
	for i := 0; i < 5; i++ {
		if d := signIn("wrong"); errOf(d) != "auth/badpassword" {
			t.Fatal(errOf(d))
		}
	}
	// now even the right password is refused, and says for how long
	d := signIn("uxs1 pw")
	if errOf(d) != "auth/throttle" || !strings.Contains(string(d.raw["error"]), "15 min") {
		t.Fatalf("%s %v", errOf(d), d.raw)
	}
	if d := e.call(t, "uxs1:uxs1 pw", "webdomain", nil); errOf(d) != "auth/badpassword" {
		t.Fatal("authinfo past the throttle")
	}
	// another name from the same address is not refused
	if d := e.call(t, "", "auth", url.Values{"username": {"custom"}, "password": {"custom pw"}}); d.Error != nil {
		t.Fatal(errOf(d))
	}
	c.add(15 * time.Minute)
	if d := signIn("uxs1 pw"); d.Error != nil {
		t.Fatal(errOf(d))
	}
}
