package ispmgr

import (
	"bytes"
	"io"
	"mime/multipart"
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

func multipartPost(t *testing.T, fields [][2]string, file string, data []byte) *http.Request {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for _, f := range fields {
		_ = mw.WriteField(f[0], f[1])
	}
	if file != "" {
		fw, _ := mw.CreateFormFile("file", file)
		_, _ = fw.Write(data)
	}
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/ispmgr?out=json", &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

// An upload: the fields before the file are parsed, the file is left for the function
// to read (after the caller is signed in).
func TestParseMultipartUpload(t *testing.T) {
	r := multipartPost(t, [][2]string{{"func", "file.upload"}, {"path", "/www"}, {"auth", "k"}}, "a.txt", []byte("hello"))
	req, perr := parse(t, r)
	if perr != nil {
		t.Fatal(perr)
	}
	if req.Func != "file.upload" || req.Get("path") != "/www" || req.Out != "json" || req.Upload == nil || req.Upload.Name != "a.txt" {
		t.Fatalf("%+v", req)
	}
	if got, _ := io.ReadAll(req.Upload.Body); string(got) != "hello" {
		t.Fatalf("%q", got)
	}
	// a form sent as multipart, without a file
	req, perr = parse(t, multipartPost(t, [][2]string{{"func", "user"}}, "", nil))
	if perr != nil || req.Func != "user" || req.Upload != nil {
		t.Fatalf("%+v %v", req, perr)
	}
	// the fields are capped like a urlencoded form
	_, perr = parse(t, multipartPost(t, [][2]string{{"func", "user"}, {"x", strings.Repeat("a", MaxBodyBytes+1)}}, "", nil))
	if perr == nil || perr.Object != "body" {
		t.Fatalf("big fields: %+v", perr)
	}
	r = httptest.NewRequest(http.MethodPost, "/ispmgr", strings.NewReader("garbage"))
	r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	// a body without parts is an empty form: no function, no file
	if req, perr = parse(t, r); perr != nil || req.Upload != nil || len(req.Params) != 0 {
		t.Fatalf("garbage: %+v %+v", req, perr)
	}
}
