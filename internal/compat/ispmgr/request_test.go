package ispmgr

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func post(form url.Values) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/ispmgr", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

func parse(t *testing.T, r *http.Request) (*Request, *Error) {
	t.Helper()
	return ParseRequest(httptest.NewRecorder(), r)
}

func TestParseFullRequest(t *testing.T) {
	req, perr := parse(t, post(url.Values{
		"func": {"user.edit"}, "out": {"json"}, "authinfo": {"admin:s3:cr:et"},
		"su": {"uxs1a2b"}, "elid": {"uxs1a2b"}, "sok": {"ok"},
		"passwd": {"hunter2"}, "preset": {"nano"},
	}))
	if perr != nil {
		t.Fatal(perr)
	}
	if req.Func != "user.edit" || req.Out != "json" || req.SU != "uxs1a2b" || req.ElID != "uxs1a2b" || !req.Submit {
		t.Fatalf("request %+v", req)
	}
	// the password may contain ':' — only the first one separates the user
	if req.User != "admin" || req.Password != "s3:cr:et" {
		t.Fatalf("authinfo split wrong: %q / %q", req.User, req.Password)
	}
	// protocol parameters are not function parameters
	for _, k := range []string{"func", "out", "authinfo", "su", "elid", "sok"} {
		if req.Params.Has(k) {
			t.Errorf("%s leaked into Params", k)
		}
	}
	if req.Get("preset") != "nano" {
		t.Fatalf("params %v", req.Params)
	}
}

func TestParseGETQuery(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/ispmgr?func=auth&username=uxs1&key=abc", nil)
	req, perr := parse(t, r)
	if perr != nil || req.Func != "auth" || req.Get("username") != "uxs1" {
		t.Fatalf("%+v %v", req, perr)
	}
}

func TestBodyWinsOverQuery(t *testing.T) {
	r := post(url.Values{"func": {"user"}})
	r.URL.RawQuery = "func=user.delete"
	req, _ := parse(t, r)
	if req.Func != "user" {
		t.Fatalf("func %q", req.Func)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]struct {
		form url.Values
		typ  string
		obj  string
	}{
		"bad func":      {url.Values{"func": {"../etc"}}, TypeValue, "func"},
		"func injected": {url.Values{"func": {"user;rm -rf"}}, TypeValue, "func"},
		"xml output":    {url.Values{"func": {"user"}, "out": {"xml"}}, TypeValue, "out"},
		"bad su":        {url.Values{"func": {"user"}, "su": {"a b"}}, TypeValue, "su"},
		"no password":   {url.Values{"func": {"user"}, "authinfo": {"admin:"}}, TypeAuth, "badpassword"},
		"no colon":      {url.Values{"func": {"user"}, "authinfo": {"admin"}}, TypeAuth, "badpassword"},
		"bad user":      {url.Values{"func": {"user"}, "authinfo": {"a/b:pw"}}, TypeAuth, "badpassword"},
	}
	for name, c := range cases {
		_, perr := parse(t, post(c.form))
		if perr == nil || perr.Type != c.typ || perr.Object != c.obj {
			t.Errorf("%s: got %+v, want %s(%s)", name, perr, c.typ, c.obj)
		}
	}
}

func TestParseRejectsMethod(t *testing.T) {
	_, perr := parse(t, httptest.NewRequest(http.MethodDelete, "/ispmgr", nil))
	if perr == nil || perr.Object != "method" {
		t.Fatalf("got %+v", perr)
	}
}

func TestParseBodyLimit(t *testing.T) {
	big := url.Values{"func": {"user"}, "x": {strings.Repeat("a", MaxBodyBytes+1)}}
	_, perr := parse(t, post(big))
	if perr == nil || perr.Object != "body" {
		t.Fatalf("got %+v", perr)
	}
}

func TestDefaultFunc(t *testing.T) {
	req, _ := parse(t, post(url.Values{}))
	if req.Func != "dashboard" {
		t.Fatalf("func %q", req.Func)
	}
}

func TestRedactedHidesSecrets(t *testing.T) {
	req, _ := parse(t, post(url.Values{
		"func": {"user.edit"}, "authinfo": {"admin:pw"}, "elid": {"uxs1"},
		"passwd": {"hunter2"}, "confirm": {"hunter2"}, "key": {"k"}, "preset": {"nano"},
	}))
	red := req.Redacted()
	for _, k := range []string{"passwd", "confirm", "key"} {
		if red[k] != "***" {
			t.Errorf("%s = %q", k, red[k])
		}
	}
	if red["preset"] != "nano" || red["elid"] != "uxs1" {
		t.Fatalf("redacted %v", red)
	}
	for _, v := range red {
		if strings.Contains(v, "hunter2") || strings.Contains(v, "pw") && v != "***" {
			t.Fatalf("secret leaked: %v", red)
		}
	}
}
