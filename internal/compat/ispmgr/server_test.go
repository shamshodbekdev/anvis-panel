package ispmgr

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// fakeAuth: admin (30), reseller "res1" (24) with client "uxs1", and "uxs2" of the provider.
type fakeAuth struct{}

var accounts = map[string]struct {
	pw string
	p  Principal
}{
	"admin": {"adminpw", Principal{Name: "admin", Level: LevelAdmin}},
	"res1":  {"respw", Principal{Name: "res1", Level: LevelReseller}},
	"res2":  {"res2pw", Principal{Name: "res2", Level: LevelReseller}},
	"uxs1":  {"u1pw", Principal{Name: "uxs1", Level: LevelUser, Owner: "res1"}},
	"uxs2":  {"u2pw", Principal{Name: "uxs2", Level: LevelUser}},
}

var errBad = errors.New("bad")

func (fakeAuth) Password(_ context.Context, user, pw string) (Principal, error) {
	a, ok := accounts[user]
	if !ok || a.pw != pw {
		return Principal{}, errBad
	}
	return a.p, nil
}

func (fakeAuth) Session(_ context.Context, id string) (Principal, error) {
	if id == "sess-uxs2" {
		return accounts["uxs2"].p, nil
	}
	return Principal{}, errBad
}

func (fakeAuth) Account(_ context.Context, name string) (Principal, error) {
	a, ok := accounts[name]
	if !ok {
		return Principal{}, errBad
	}
	return a.p, nil
}

func newTestServer() *Server {
	s := NewServer(fakeAuth{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	// whoami answers with who is acting and who called
	s.Handle("whoami", func(_ context.Context, c *Call) (*Doc, error) {
		return Form("whoami", Field{"acting", S(c.Acting.Name)}, Field{"caller", S(c.Caller.Name)}), nil
	})
	s.Handle("boom", func(context.Context, *Call) (*Doc, error) {
		return nil, errors.New("open /etc/shadow: permission denied")
	})
	s.Handle("exists", func(context.Context, *Call) (*Doc, error) {
		return nil, ErrExists("users", "uxs1")
	})
	s.Handle("nil", func(context.Context, *Call) (*Doc, error) { return nil, nil })
	s.HandlePublic("auth", func(_ context.Context, c *Call) (*Doc, error) {
		return Form("auth", Field{"username", S(c.Req.Get("username"))}), nil
	})
	return s
}

func do(t *testing.T, s *Server, form url.Values) (int, mobileDoc, http.Header) {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, post(form))
	return w.Code, decodeMobile(t, w.Body.Bytes()), w.Header()
}

func call(t *testing.T, s *Server, authinfo, su, fn string) mobileDoc {
	t.Helper()
	f := url.Values{"func": {fn}, "out": {"json"}}
	if authinfo != "" {
		f.Set("authinfo", authinfo)
	}
	if su != "" {
		f.Set("su", su)
	}
	_, d, _ := do(t, s, f)
	return d
}

func TestUnknownFunctionIsMissedFunction(t *testing.T) {
	d := call(t, newTestServer(), "admin:adminpw", "", "nosuch.func")
	if e := d.err(); e == nil || e.Type != "missed" || e.Object != "function" {
		t.Fatalf("got %+v", e)
	}
}

func TestFunctionsCannotBeProbedAnonymously(t *testing.T) {
	s := newTestServer()
	// anonymous: an unknown and a known function answer the same way
	for _, fn := range []string{"nosuch.func", "whoami"} {
		if e := call(t, s, "", "", fn).err(); e == nil || e.Type != "auth" {
			t.Errorf("%s: got %+v, want auth", fn, e)
		}
	}
}

func TestAuthentication(t *testing.T) {
	s := newTestServer()
	for name, ai := range map[string]string{"none": "", "wrong pw": "admin:nope", "unknown user": "ghost:pw"} {
		if e := call(t, s, ai, "", "whoami").err(); e == nil || e.Type != "auth" {
			t.Errorf("%s: got %+v", name, e)
		}
	}
	if got := mobileFlatten(call(t, s, "admin:adminpw", "", "whoami")["acting"]); got != "admin" {
		t.Fatalf("acting %q", got)
	}
	// session id instead of authinfo
	_, d, _ := do(t, s, url.Values{"func": {"whoami"}, "auth": {"sess-uxs2"}})
	if got := mobileFlatten(d["acting"]); got != "uxs2" {
		t.Fatalf("session acting %q", got)
	}
}

func TestSuDelegation(t *testing.T) {
	s := newTestServer()
	cases := []struct {
		name, authinfo, su string
		acting             string // "" = must be denied
		errType            string
	}{
		{"admin as user", "admin:adminpw", "uxs2", "uxs2", ""},
		{"admin as reseller client", "admin:adminpw", "uxs1", "uxs1", ""},
		{"reseller as own client", "res1:respw", "uxs1", "uxs1", ""},
		{"reseller as other's client", "res2:res2pw", "uxs1", "", "access"},
		{"reseller as provider's client", "res1:respw", "uxs2", "", "access"},
		{"reseller as another reseller", "res1:respw", "res2", "", "access"},
		{"reseller as admin", "res1:respw", "admin", "", "access"},
		{"user as other user", "uxs1:u1pw", "uxs2", "", "access"},
		{"user as itself", "uxs1:u1pw", "uxs1", "uxs1", ""},
		{"admin as unknown", "admin:adminpw", "ghost", "", "missed"},
		// a reseller must not learn whether an account exists
		{"reseller as unknown", "res1:respw", "ghost", "", "access"},
	}
	for _, c := range cases {
		d := call(t, s, c.authinfo, c.su, "whoami")
		e := d.err()
		if c.acting == "" {
			if e == nil || e.Type != c.errType {
				t.Errorf("%s: want %s error, got %+v", c.name, c.errType, e)
			}
			continue
		}
		if e != nil {
			t.Errorf("%s: unexpected error %+v", c.name, e)
			continue
		}
		if got := mobileFlatten(d["acting"]); got != c.acting {
			t.Errorf("%s: acting %q want %q", c.name, got, c.acting)
		}
		caller, _, _ := strings.Cut(c.authinfo, ":")
		if got := mobileFlatten(d["caller"]); got != caller {
			t.Errorf("%s: caller %q", c.name, got)
		}
	}
}

func TestHandlerErrors(t *testing.T) {
	s := newTestServer()
	// a protocol error passes through unchanged
	if e := call(t, s, "admin:adminpw", "", "exists").err(); e == nil || e.Type != "exists" || e.Object != "users" {
		t.Fatalf("got %+v", e)
	}
	// any other error is opaque: no paths, no OS messages
	e := call(t, s, "admin:adminpw", "", "boom").err()
	if e == nil || e.Type != "error" || strings.Contains(e.Message, "shadow") || strings.Contains(e.Message, "permission") {
		t.Fatalf("internal error leaked: %+v", e)
	}
}

func TestNilDocMeansDone(t *testing.T) {
	d := call(t, newTestServer(), "admin:adminpw", "", "nil")
	if d.err() != nil {
		t.Fatal(d.err())
	}
	if _, ok := d["ok"]; !ok {
		t.Fatalf("no ok in %v", d)
	}
}

func TestPublicFunctionNeedsNoCredentials(t *testing.T) {
	_, d, _ := do(t, newTestServer(), url.Values{"func": {"auth"}, "username": {"uxs1"}, "key": {"k"}})
	if d.err() != nil || mobileFlatten(d["username"]) != "uxs1" {
		t.Fatalf("got %v", d)
	}
}

func TestAlwaysHTTP200WithJSON(t *testing.T) {
	s := newTestServer()
	for _, f := range []url.Values{
		{"func": {"whoami"}, "authinfo": {"admin:adminpw"}},
		{"func": {"whoami"}},               // auth error
		{"func": {"nosuch"}},               // unknown function
		{"func": {"bad func"}},             // parse error
		{"func": {"user"}, "out": {"xml"}}, // unsupported output
	} {
		code, d, h := do(t, s, f)
		if code != http.StatusOK {
			t.Errorf("%v: HTTP %d", f, code)
		}
		if ct := h.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("%v: content-type %q", f, ct)
		}
		if h.Get("Cache-Control") != "no-store" {
			t.Errorf("%v: answers must not be cached", f)
		}
		_ = d
	}
}

func TestFuncEchoedInAnswer(t *testing.T) {
	d := call(t, newTestServer(), "admin:adminpw", "", "whoami")
	if mobileFlatten(d["$func"]) != "whoami" {
		t.Fatalf("$func = %s", d["$func"])
	}
}

func TestFunctionsListed(t *testing.T) {
	got := strings.Join(newTestServer().Functions(), ",")
	if got != "auth,boom,exists,nil,whoami" {
		t.Fatalf("functions %s", got)
	}
}

func TestCanActAs(t *testing.T) {
	admin := Principal{Name: "a", Level: LevelAdmin}
	res := Principal{Name: "r", Level: LevelReseller}
	client := Principal{Name: "c", Level: LevelUser, Owner: "r"}
	other := Principal{Name: "o", Level: LevelUser}
	subres := Principal{Name: "r2", Level: LevelReseller, Owner: "r"}
	checks := []struct {
		caller, target Principal
		want           bool
	}{
		{admin, other, true}, {admin, res, true},
		{res, client, true}, {res, other, false}, {res, subres, false}, {res, admin, false},
		{client, client, true}, {client, other, false},
	}
	for _, c := range checks {
		if got := CanActAs(c.caller, c.target); got != c.want {
			t.Errorf("CanActAs(%s, %s) = %v", c.caller.Name, c.target.Name, got)
		}
	}
}

func TestRedirect(t *testing.T) {
	s := NewServer(fakeAuth{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	to := ""
	s.HandlePublic("go", func(context.Context, *Call) (*Doc, error) { return &Doc{Func: "go", Redirect: to}, nil })
	for _, c := range []struct {
		to   string
		code int
	}{
		{"/#login=a", http.StatusSeeOther}, {"/", http.StatusSeeOther},
		{"//evil.example/", http.StatusOK}, {"/\\evil.example", http.StatusOK}, {"https://evil.example/", http.StatusOK},
		{"/a\r\nSet-Cookie: x=1", http.StatusOK}, {"", http.StatusOK},
	} {
		to = c.to
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ispmgr?func=go", nil))
		if w.Code != c.code {
			t.Errorf("%q: %d", c.to, w.Code)
		}
		if c.code == http.StatusSeeOther && (w.Header().Get("Location") != c.to ||
			w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("Cache-Control") != "no-store") {
			t.Errorf("%q: %v", c.to, w.Header())
		}
	}
}

type closeCounter struct {
	io.Reader
	closed *int
}

func (c closeCounter) Close() error { *c.closed++; return nil }

func TestFileDownload(t *testing.T) {
	s := NewServer(fakeAuth{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	closed := 0
	s.HandlePublic("dl", func(context.Context, *Call) (*Doc, error) {
		return &Doc{Func: "dl", File: &FileBody{Name: "hisobot \"2026\".txt", Size: 5,
			Body: closeCounter{strings.NewReader("hello and more"), &closed}}}, nil
	})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ispmgr?func=dl&out=json", nil))
	h := w.Header()
	if w.Code != 200 || w.Body.String() != "hello" || h.Get("Content-Type") != "application/octet-stream" ||
		h.Get("Content-Length") != "5" || h.Get("Content-Security-Policy") != "sandbox" || closed != 1 {
		t.Fatalf("%d %q %v closed=%d", w.Code, w.Body.String(), h, closed)
	}
	if _, p, err := mime.ParseMediaType(h.Get("Content-Disposition")); err != nil || p["filename"] != "hisobot \"2026\".txt" {
		t.Fatalf("%q %v", h.Get("Content-Disposition"), err)
	}
}
