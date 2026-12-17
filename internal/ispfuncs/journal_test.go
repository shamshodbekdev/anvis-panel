package ispfuncs

import (
	"net/url"
	"testing"
)

func TestJournal(t *testing.T) {
	e := newWriteEnv(t)
	if d := e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatal(errOf(d))
	}
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	d := e.call(t, admin(), "journal", url.Values{"limit": {"2"}})
	if d.Error != nil || len(d.Elem) != 2 {
		t.Fatalf("%s %d", errOf(d), len(d.Elem))
	}
	first := d.Elem[0]
	if text(t, first["func"]) != "user.resume" || text(t, first["user"]) != "billing" || text(t, first["target"]) != "uxs1" ||
		text(t, first["ip"]) != "192.0.2.1" || text(t, first["result"]) != "ok" || len(text(t, first["time"])) != 19 {
		t.Fatalf("%v", first)
	}
	for _, c := range []struct{ auth, limit, want string }{
		{"uxs1:uxs1 pw", "", "access/journal"},
		{admin(), "0", "value/limit"},
		{admin(), "501", "value/limit"},
	} {
		if d := e.call(t, c.auth, "journal", url.Values{"limit": {c.limit}}); errOf(d) != c.want {
			t.Errorf("%+v: %s", c, errOf(d))
		}
	}
	// staff acting for an account see as that account: no journal
	if d := e.call(t, admin(), "journal", url.Values{"su": {"uxs1"}}); errOf(d) != "access/journal" {
		t.Errorf("su: %s", errOf(d))
	}
}
