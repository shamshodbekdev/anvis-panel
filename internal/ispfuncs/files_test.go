package ispfuncs

import (
	"bytes"
	"context"
	"encoding/json"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestFileManager(t *testing.T) {
	e := newWriteEnv(t)
	u := "uxs1:uxs1 pw"
	ok := func(fn string, v url.Values) doc {
		t.Helper()
		d := e.call(t, u, fn, v)
		if d.Error != nil {
			t.Fatalf("%s: %s", fn, errOf(d))
		}
		return d
	}
	ok("file.mkdir", url.Values{"path": {"/www"}})
	ok("file.mkdir", url.Values{"path": {"www/a.uz/"}}) // cleaned to /www/a.uz
	// the audit log names where the call came from (httptest's peer address)
	if log, err := e.st.AuditLog(context.Background(), 1); err != nil || len(log) != 1 || log[0].IP != "192.0.2.1" ||
		log[0].Action != "file.mkdir" {
		t.Fatalf("%+v %v", log, err)
	}
	if d := e.call(t, u, "file.mkdir", url.Values{"path": {"/www"}}); errOf(d) != "exists/path" {
		t.Errorf("twice: %s", errOf(d))
	}
	// a new file: empty, then edited; never over one that is there
	ok("file.new", url.Values{"path": {"/www/a.uz/index.php"}})
	if d := e.call(t, u, "file.new", url.Values{"path": {"/www/a.uz/index.php"}}); errOf(d) != "exists/path" {
		t.Errorf("new over a file: %s", errOf(d))
	}
	if d := e.call(t, u, "file.new", url.Values{"path": {"/"}}); errOf(d) != "value/path" {
		t.Errorf("new at /: %s", errOf(d))
	}
	if d := e.call(t, u, "file.new", url.Values{"path": {"/nowhere/x"}}); errOf(d) != "missed/path" {
		t.Errorf("new in a missing folder: %s", errOf(d))
	}
	// the editor: save, open, save again
	ok("file.save", url.Values{"path": {"/www/a.uz/index.php"}, "content": {"<?php echo 'salom';"}})
	d := ok("file.edit", url.Values{"path": {"/www/a.uz/index.php"}})
	if formValue(d, "content") != "<?php echo 'salom';" || formValue(d, "path") != "/www/a.uz/index.php" {
		t.Fatalf("%v", d.raw)
	}
	l := ok("file", url.Values{"path": {"/www/a.uz"}})
	if len(l.Elem) != 1 || text(t, l.Elem[0]["name"]) != "index.php" || text(t, l.Elem[0]["size"]) != "19" ||
		text(t, l.Elem[0]["mode"]) != "0644" || text(t, l.Elem[0]["type"]) != "file" || formValue(l, "path") != "/www/a.uz" {
		t.Fatalf("%v %v", l.Elem, l.raw)
	}
	if root := ok("file", url.Values{}); len(root.Elem) != 1 || text(t, root.Elem[0]["name"]) != "www" {
		t.Fatalf("home: %v", root.Elem)
	}
	ok("file.chmod", url.Values{"path": {"/www/a.uz/index.php"}, "mode": {"640"}})
	if m := e.agent.tree("uxs1")["/www/a.uz/index.php"].mode; m != 0o640 {
		t.Errorf("mode %o", m)
	}
	ok("file.rename", url.Values{"from": {"/www/a.uz/index.php"}, "to": {"/www/a.uz/main.php"}})
	ok("file.copy", url.Values{"from": {"/www/a.uz/main.php"}, "to": {"/www/a.uz/copy.php"}})
	if d := e.call(t, u, "file.copy", url.Values{"from": {"/www/a.uz/main.php"}, "to": {"/www/a.uz/copy.php"}}); errOf(d) != "exists/to" {
		t.Errorf("copy over: %s", errOf(d))
	}
	ok("file.zip", url.Values{"path": {"/www/a.uz"}, "to": {"/site.zip"}})
	ok("file.extract", url.Values{"path": {"/site.zip"}, "to": {"/restore"}})
	if d := ok("file.delete", url.Values{"path": {"/www/a.uz/main.php", "/www/a.uz/copy.php"}}); formValue(d, "deleted") != "2" {
		t.Errorf("%v", d.raw)
	}
	if spooled, _ := os.ReadDir(e.agent.spool); len(spooled) != 0 {
		t.Errorf("the spool keeps %d files", len(spooled))
	}
	// the node was asked for exactly these jobs
	for _, call := range []string{"file.mkdir uxs1 /www", "file.rename uxs1 /www/a.uz/index.php /www/a.uz/main.php", "file.upload uxs1 /www/a.uz/index.php"} {
		if !e.agent.called(call) {
			t.Errorf("%q not called", call)
		}
	}
}

func TestFileManagerChecks(t *testing.T) {
	e := newWriteEnv(t)
	u := "uxs1:uxs1 pw"
	for name, c := range map[string]struct {
		fn   string
		v    url.Values
		want string
	}{
		"climbing out":      {"file", url.Values{"path": {"/www/../../uxs2"}}, "value/path"},
		"climbing out (to)": {"file.rename", url.Values{"from": {"/a"}, "to": {"../b"}}, "value/to"},
		"NUL":               {"file.mkdir", url.Values{"path": {"/a\x00b"}}, "value/path"},
		"the home itself":   {"file.delete", url.Values{"path": {"/"}}, "value/path"},
		"no paths":          {"file.delete", url.Values{}, "value/path"},
		"setuid bit":        {"file.chmod", url.Values{"path": {"/a"}, "mode": {"4755"}}, "value/mode"},
		"not octal":         {"file.chmod", url.Values{"path": {"/a"}, "mode": {"rwx"}}, "value/mode"},
		"zip name":          {"file.zip", url.Values{"path": {"/a"}, "to": {"/a.tar"}}, "value/to"},
		"missing":           {"file.edit", url.Values{"path": {"/none"}}, "missed/path"},
		"save to home":      {"file.save", url.Values{"path": {"/"}, "content": {"x"}}, "value/path"},
		"not UTF-8":         {"file.save", url.Values{"path": {"/x"}, "content": {"\xff\xfe"}}, "value/content"},
	} {
		if d := e.call(t, u, c.fn, c.v); errOf(d) != c.want {
			t.Errorf("%s: %s, want %s", name, errOf(d), c.want)
		}
	}
	// a binary or a large file is not opened in the editor
	e.agent.tree("uxs1")["/bin.dat"] = &fakeFile{data: []byte{0, 1, 2}, mode: 0o644}
	e.agent.tree("uxs1")["/big.txt"] = &fakeFile{data: []byte(strings.Repeat("a", MaxEditBytes+1)), mode: 0o644}
	for _, p := range []string{"/bin.dat", "/big.txt"} {
		if d := e.call(t, u, "file.edit", url.Values{"path": {p}}); errOf(d) != "value/path" {
			t.Errorf("%s: %s", p, errOf(d))
		}
	}
	// staff have no files of their own; through su they work on the account's
	if d := e.call(t, admin(), "file", url.Values{}); errOf(d) != "access/file" {
		t.Errorf("staff: %s", errOf(d))
	}
	if d := e.call(t, admin(), "file.mkdir", url.Values{"su": {"uxs1"}, "path": {"/by-admin"}}); d.Error != nil {
		t.Errorf("su: %s", errOf(d))
	}
	if e.agent.tree("uxs1")["/by-admin"] == nil || e.agent.tree("custom")["/by-admin"] != nil {
		t.Error("su reached the wrong account")
	}
	// the node's refusal is the panel's access error
	e.agent.failNext = "file.list:refused"
	if d := e.call(t, u, "file", url.Values{}); errOf(d) != "access/path" {
		t.Errorf("refused: %s", errOf(d))
	}
	// without a spool the editor is off, the rest works
	e.funcs.Spool = ""
	if d := e.call(t, u, "file.save", url.Values{"path": {"/x"}, "content": {"x"}}); errOf(d) != "error/spool" {
		t.Errorf("no spool: %s", errOf(d))
	}
}

// upload sends a file as a browser does: the fields, then the file.
func upload(t *testing.T, e *writeEnv, auth string, fields url.Values, name string, data []byte) doc {
	t.Helper()
	return uploadTo(t, e, auth, "file.upload", fields, name, data)
}

// uploadTo sends a multipart request with a file to any function.
func uploadTo(t *testing.T, e *writeEnv, auth, fn string, fields url.Values, name string, data []byte) doc {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	_ = mw.WriteField("func", fn)
	_ = mw.WriteField("out", "json")
	_ = mw.WriteField("authinfo", auth)
	for k, vs := range fields {
		for _, v := range vs {
			_ = mw.WriteField(k, v)
		}
	}
	field := "file"
	if fn == "branding.edit" {
		field = "logo"
	}
	fw, _ := mw.CreateFormFile(field, name)
	_, _ = fw.Write(data)
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/ispmgr", &b)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, r)
	var env struct {
		Doc json.RawMessage `json:"doc"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err, w.Body.String())
	}
	var d doc
	_ = json.Unmarshal(env.Doc, &d)
	_ = json.Unmarshal(env.Doc, &d.raw)
	return d
}

func download(e *writeEnv, auth, path string) *httptest.ResponseRecorder {
	form := url.Values{"func": {"file.download"}, "out": {"json"}, "authinfo": {auth}, "path": {path}}
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ispmgr?"+form.Encode(), nil))
	return w
}

func TestFileUploadAndDownload(t *testing.T) {
	e := newWriteEnv(t)
	u := "uxs1:uxs1 pw"
	e.agent.tree("uxs1")["/www"] = &fakeFile{dir: true, mode: 0o755}
	d := upload(t, e, u, url.Values{"path": {"/www"}}, `C:\Users\me\rasm.png`, []byte("PNG..."))
	if d.Error != nil || formValue(d, "path") != "/www/rasm.png" || formValue(d, "size") != "6" {
		t.Fatalf("%s %v", errOf(d), d.raw)
	}
	if string(e.agent.tree("uxs1")["/www/rasm.png"].data) != "PNG..." {
		t.Fatal("not uploaded")
	}
	// a name of the caller's choosing; the same name again replaces the file
	if d = upload(t, e, u, url.Values{"path": {"/www"}, "name": {"rasm.png"}}, "x", []byte("v2")); d.Error != nil {
		t.Fatal(errOf(d))
	}
	w := download(e, u, "/www/rasm.png")
	_, p, _ := mime.ParseMediaType(w.Header().Get("Content-Disposition"))
	if w.Code != 200 || w.Body.String() != "v2" || p["filename"] != "rasm.png" {
		t.Fatalf("%d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if spooled, _ := os.ReadDir(e.agent.spool); len(spooled) != 0 {
		t.Errorf("the spool keeps %d files", len(spooled))
	}
	for name, c := range map[string]struct {
		fields url.Values
		file   string
		want   string
	}{
		"dot dot":      {url.Values{"path": {"/www"}}, "..", "value/name"},
		"climbing out": {url.Values{"path": {"/../x"}}, "a", "value/path"},
		"no directory": {url.Values{"path": {"/none"}}, "a", "missed/path"},
		"staff":        {url.Values{}, "a", "access/file"},
	} {
		auth := u
		if name == "staff" {
			auth = admin()
		}
		if d := upload(t, e, auth, c.fields, c.file, []byte("x")); errOf(d) != c.want {
			t.Errorf("%s: %s, want %s", name, errOf(d), c.want)
		}
	}
	// an upload without a file, and a download of nothing, answer documents
	if d := e.call(t, u, "file.upload", url.Values{"path": {"/www"}}); errOf(d) != "value/file" {
		t.Errorf("no file: %s", errOf(d))
	}
	if w := download(e, u, "/none"); !strings.Contains(w.Body.String(), `"missed"`) {
		t.Errorf("missing: %s", w.Body.String())
	}
	if w := download(e, admin(), "/www/rasm.png"); !strings.Contains(w.Body.String(), `"access"`) {
		t.Errorf("staff: %s", w.Body.String())
	}
	if spooled, _ := os.ReadDir(e.agent.spool); len(spooled) != 0 {
		t.Errorf("failures left %d spool files", len(spooled))
	}
}
