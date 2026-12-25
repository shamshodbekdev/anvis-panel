package ispfuncs

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/pwhash"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// The mobile panel's calls: ftpCreate (name, home, passwd, confirm), ftpPassword
// (elid, passwd, confirm), ftpDelete (elid), all with su=<account>.
func TestFTPAsTheMobilePanelCallsIt(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	su := func(fn string, v url.Values) doc {
		t.Helper()
		v.Set("su", "uxs1")
		return e.call(t, admin(), fn, v)
	}
	if d := su("ftp.user.edit", url.Values{"sok": {"ok"}, "name": {"deploy"}, "home": {"/www/a.uz"},
		"passwd": {"Ftp-secret-1"}, "confirm": {"Ftp-secret-1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	u := e.agent.ftp["deploy"]
	if u.Account != "uxs1" || u.Home != "/www/a.uz" || u.Suspended || !strings.HasPrefix(u.Hash, "$6$") {
		t.Fatalf("%+v", u)
	}
	if got, _ := pwhash.SHA512CryptSalt("Ftp-secret-1", strings.Split(u.Hash, "$")[2], pwhash.DefaultRounds); got != u.Hash {
		t.Error("hash does not check the password")
	}
	list := su("ftp.user", url.Values{})
	if len(list.Elem) != 1 || !strings.Contains(string(list.Elem[0]["home"]), "/www/a.uz") {
		t.Fatalf("%+v", list.Elem)
	}
	old := u.Hash
	if d := su("ftp.user.edit", url.Values{"sok": {"ok"}, "elid": {"deploy"}, "passwd": {"Ftp-secret-2"},
		"confirm": {"Ftp-secret-2"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if u := e.agent.ftp["deploy"]; u.Hash == old || u.Home != "/www/a.uz" {
		t.Errorf("%+v", u)
	}
	if d := su("ftp.user.suspend", url.Values{"elid": {"deploy"}}); d.Error != nil || !e.agent.ftp["deploy"].Suspended {
		t.Fatalf("suspend: %+v", d.Error)
	}
	e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if !e.agent.ftp["deploy"].Suspended {
		t.Error("account resume must keep the user's own suspension")
	}
	su("ftp.user.resume", url.Values{"elid": {"deploy"}})
	if e.agent.ftp["deploy"].Suspended {
		t.Error("not resumed")
	}
	e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	if !e.agent.ftp["deploy"].Suspended {
		t.Error("account suspension must reach its FTP users")
	}
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if d := su("ftp.user.delete", url.Values{"elid": {"deploy"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if _, ok := e.agent.ftp["deploy"]; ok {
		t.Error("still on the node")
	}
	if _, err := e.st.FTPUser(ctx, "deploy"); err == nil {
		t.Error("still in the store")
	}
}

func TestFTPChecks(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	u := "uxs1:uxs1 pw"
	if d := e.call(t, u, "ftp.user.edit", url.Values{"sok": {"ok"}, "name": {"ft1"}, "home": {"/"}, "passwd": {"Long-pw-x"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	for _, tc := range []struct {
		v    url.Values
		want string
	}{
		{url.Values{"name": {"X"}, "home": {"/"}, "passwd": {"Long-pw-x"}}, "value/name"},
		{url.Values{"name": {"ft2"}, "home": {"/../uxs2"}, "passwd": {"Long-pw-x"}}, "value/home"},
		{url.Values{"name": {"ft2"}, "home": {""}, "passwd": {"Long-pw-x"}}, "value/home"},
		{url.Values{"name": {"ft2"}, "home": {"/"}}, "value/passwd"},
		{url.Values{"name": {"ft2"}, "home": {"/"}, "passwd": {"Long-pw-x"}, "confirm": {"y"}}, "value/confirm"},
		{url.Values{"name": {"ft1"}, "home": {"/"}, "passwd": {"Long-pw-x"}}, "exists/ftp.user"},
	} {
		tc.v.Set("sok", "ok")
		if d := e.call(t, u, "ftp.user.edit", tc.v); errOf(d) != tc.want {
			t.Errorf("%v: %s, want %s", tc.v, errOf(d), tc.want)
		}
	}
	_, _ = e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error { a.Limits["limit_ftp_users"] = "1"; return nil })
	if d := e.call(t, u, "ftp.user.edit", url.Values{"sok": {"ok"}, "name": {"ft2"}, "home": {"/"}, "passwd": {"Long-pw-x"}}); errOf(d) != "limit/limit_ftp_users" {
		t.Errorf("limit: %s", errOf(d))
	}
	// another account cannot see or touch it
	_, _ = e.st.UpdateAccount(ctx, "uxs2", func(a *store.Account) error { a.Active = true; return nil })
	if d := e.call(t, "uxs2:uxs2 pw", "ftp.user.delete", url.Values{"elid": {"ft1"}}); errOf(d) != "missed/elid" {
		t.Errorf("other account: %s", errOf(d))
	}
}
