package ispfuncs

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/pwhash"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// The mobile panel's calls (internal/panel/services.go), with su=<account>.
func TestDatabasesAsTheMobilePanelCallsThem(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	su := func(fn string, v url.Values) doc {
		t.Helper()
		v.Set("su", "uxs1")
		return e.call(t, admin(), fn, v)
	}
	// dbCreate: prefixed names, a new user, MySQL, utf8mb4
	if d := su("db.edit", url.Values{"sok": {"ok"}, "name": {"uxs1_shop"}, "username": {"uxs1_shop"},
		"password": {"Db-secret-1"}, "confirm": {"Db-secret-1"}, "server": {"MySQL"}, "charset": {"utf8mb4"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if e.agent.dbs["uxs1_shop"] != "uxs1" || e.agent.dbUsers["uxs1_shop"][0] != "uxs1_shop" {
		t.Fatalf("%v %v", e.agent.dbs, e.agent.dbUsers)
	}
	if !e.agent.called("db.user.set uxs1_shop " + pwhash.MySQLNative("Db-secret-1")) {
		t.Error("user not created with the password's hash")
	}
	// the list gives the pair the mobile panel sends back
	list := su("db", url.Values{})
	pair := ""
	for _, r := range list.Elem {
		var name, p struct {
			V string `json:"$"`
		}
		_ = json.Unmarshal(r["name"], &name)
		_ = json.Unmarshal(r["pair"], &p)
		if name.V == "uxs1_shop" {
			pair = p.V
		}
	}
	if pair != "uxs1_shop->MySQL" {
		t.Fatalf("pair %q in %+v", pair, list.Elem)
	}
	for _, r := range list.Elem {
		if strings.Contains(string(r["name"]), "uxs1_shop") && (!strings.Contains(string(r["user_count"]), `"1"`) ||
			!strings.Contains(string(r["server_host"]), "localhost")) {
			t.Errorf("%v", r)
		}
		if strings.Contains(string(r["name"]), "uxs1_wp") && !strings.Contains(string(r["size"]), `"5"`) {
			t.Errorf("size from the node: %s", r["size"])
		}
		// the server's version and address as the live panel shows them (the mobile
		// panel lists the version)
		if !strings.Contains(string(r["version"]), `"mysql-8.0.46"`) ||
			!strings.Contains(string(r["server_hostandport"]), `"127.0.0.1:3306"`) {
			t.Errorf("version %s, server_hostandport %s", r["version"], r["server_hostandport"])
		}
	}
	// dbPassword: the users of the database, then db.users.edit with plid and elid
	users := su("db.users", url.Values{"elid": {pair}})
	if len(users.Elem) != 1 || !strings.Contains(string(users.Elem[0]["name"]), "uxs1_shop") {
		t.Fatalf("%+v", users.Elem)
	}
	if d := su("db.users.edit", url.Values{"sok": {"ok"}, "plid": {pair}, "elid": {"uxs1_shop"},
		"password": {"Db-secret-2"}, "confirm": {"Db-secret-2"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if !e.agent.called("db.user.set uxs1_shop " + pwhash.MySQLNative("Db-secret-2")) {
		t.Error("password not changed")
	}
	// a second database for the same user, by the panel's "user" choice
	if d := su("db.edit", url.Values{"sok": {"ok"}, "name": {"blog"}, "user": {"uxs1_shop"}}); d.Error != nil {
		t.Fatalf("existing user: %+v", d.Error)
	}
	if e.agent.dbs["uxs1_blog"] != "uxs1" {
		t.Fatalf("unprefixed name not prefixed: %v", e.agent.dbs)
	}
	// dbDelete: the user stays while it has another database, goes with its last one
	if d := su("db.delete", url.Values{"elid": {pair}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if _, ok := e.agent.dbHosts["uxs1_shop"]; !ok {
		t.Error("user dropped while it still has a database")
	}
	su("db.delete", url.Values{"elid": {"uxs1_blog->MySQL"}})
	if _, ok := e.agent.dbHosts["uxs1_shop"]; ok {
		t.Error("user left without databases")
	}
	if n, _ := e.st.CountDBUsers(ctx, "uxs1"); n != 0 {
		t.Errorf("store users %d", n)
	}
	// a user the node already dropped with its last database (named without the
	// prefix by the previous panel) still leaves the store
	_ = e.st.CreateDatabase(ctx, store.Database{Server: "MySQL", Name: "uxs1_old", Account: "uxs1"})
	_ = e.st.PutDBUser(ctx, store.DBUser{Server: "MySQL", Name: "olduser", Account: "uxs1"}, "uxs1_old")
	if d := su("db.delete", url.Values{"elid": {"uxs1_old->MySQL"}}); d.Error != nil {
		t.Fatalf("legacy user gone on the node: %+v", d.Error)
	}
	if _, err := e.st.DBUserOwner(ctx, "MySQL", "olduser"); err == nil {
		t.Error("legacy user left in the store")
	}
}

func TestDatabaseChecks(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	u := "uxs1:uxs1 pw"
	ok := url.Values{"sok": {"ok"}, "name": {"a"}, "username": {"a"}, "password": {"Long-pw-x"}}
	if d := e.call(t, u, "db.edit", ok); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	for _, tc := range []struct {
		v    url.Values
		want string
	}{
		{url.Values{"name": {"a-b"}, "password": {"Long-pw-x"}}, "value/name"},
		{url.Values{"name": {"uxs1_" + strings.Repeat("x", 60)}, "password": {"Long-pw-x"}}, "value/name"},
		{url.Values{"name": {"b"}, "username": {"uxs1_" + strings.Repeat("u", 28)}, "password": {"Long-pw-x"}}, "value/username"},
		{url.Values{"name": {"b"}, "username": {"b"}}, "value/password"},
		{url.Values{"name": {"b"}, "password": {"Long-pw-x"}, "confirm": {"y"}}, "value/confirm"},
		{url.Values{"name": {"b"}, "password": {"Long-pw-x"}, "server": {"Oracle"}}, "value/server"},
		{url.Values{"name": {"b"}, "password": {"Long-pw-x"}, "charset": {"utf8; DROP"}}, "value/charset"},
		{url.Values{"name": {"a"}, "username": {"z"}, "password": {"Long-pw-x"}}, "exists/db"},
	} {
		tc.v.Set("sok", "ok")
		if d := e.call(t, u, "db.edit", tc.v); errOf(d) != tc.want {
			t.Errorf("%v: %s, want %s", tc.v, errOf(d), tc.want)
		}
	}
	// another account's user name cannot be taken over
	_ = e.st.PutDBUser(ctx, store.DBUser{Server: "MySQL", Name: "uxs1_other", Account: "uxs2"}, "")
	if d := e.call(t, u, "db.edit", url.Values{"sok": {"ok"}, "name": {"c"}, "username": {"other"}, "password": {"Long-pw-x"}}); errOf(d) != "exists/db.users" {
		t.Errorf("takeover: %s", errOf(d))
	}
	_, _ = e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error { a.Limits["limit_db"] = "2"; return nil })
	if d := e.call(t, u, "db.edit", url.Values{"sok": {"ok"}, "name": {"d"}, "password": {"Long-pw-x"}}); errOf(d) != "limit/limit_db" {
		t.Errorf("limit: %s", errOf(d)) // uxs1_wp (fixture) and uxs1_a
	}
	_, _ = e.st.UpdateAccount(ctx, "uxs2", func(a *store.Account) error { a.Active = true; return nil })
	if d := e.call(t, "uxs2:uxs2 pw", "db.delete", url.Values{"elid": {"uxs1_a->MySQL"}}); errOf(d) != "missed/elid" {
		t.Errorf("another account: %s", errOf(d))
	}
	// the node refusing leaves no record
	_, _ = e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error { a.Limits["limit_db"] = ""; return nil })
	e.agent.failNext = "db.user.set:failed"
	if d := e.call(t, u, "db.edit", url.Values{"sok": {"ok"}, "name": {"e"}, "password": {"Long-pw-x"}}); d.Error == nil {
		t.Fatal("agent failure ignored")
	}
	if _, err := e.st.DatabaseOwner(ctx, "MySQL", "uxs1_e"); err == nil {
		t.Error("record left")
	}
	if _, ok := e.agent.dbs["uxs1_e"]; ok {
		t.Error("database left on the node")
	}
}

func TestDatabasesFollowTheAccount(t *testing.T) {
	e := newWriteEnv(t)
	u := "uxs1:uxs1 pw"
	e.call(t, u, "db.edit", url.Values{"sok": {"ok"}, "name": {"a"}, "password": {"Long-pw-x"}})
	e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	if e.agent.dbHosts["uxs1_a"] != "dsbl_localhost" {
		t.Error("not suspended")
	}
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if e.agent.dbHosts["uxs1_a"] != "localhost" {
		t.Error("not resumed")
	}
	_, _ = e.st.DB().Exec(`DELETE FROM dns_domains WHERE account = 'uxs1'`)
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if !e.agent.called("db.release uxs1") || len(e.agent.dbs) != 0 || len(e.agent.dbHosts) != 0 {
		t.Errorf("left: %v %v", e.agent.dbs, e.agent.dbHosts)
	}
}
