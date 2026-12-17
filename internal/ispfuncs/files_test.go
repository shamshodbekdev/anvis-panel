package ispfuncs

import (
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
	if d := e.call(t, u, "file.mkdir", url.Values{"path": {"/www"}}); errOf(d) != "exists/path" {
		t.Errorf("twice: %s", errOf(d))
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
