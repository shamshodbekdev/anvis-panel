package ispfuncs

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
)

// ---- PostgreSQL on the fake node: databases and roles, kept apart from MySQL's.

type fakePG struct {
	dbs   map[string]string   // database -> account
	roles map[string][]string // role -> granted databases
	off   map[string]bool     // role -> cannot log in
}

func (f *fakeAgent) pgState() *fakePG {
	if f.pg == nil {
		f.pg = &fakePG{dbs: map[string]string{}, roles: map[string][]string{}, off: map[string]bool{}}
	}
	return f.pg
}

func (f *fakeAgent) PGCreateDB(_ context.Context, account, name string) error {
	if err := f.note("pg.db.create", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	pg := f.pgState()
	if _, ok := pg.dbs[name]; ok {
		return &agent.Error{Op: "pg.db.create", Code: agent.CodeExists, Message: "exists"}
	}
	pg.dbs[name] = account
	return nil
}

func (f *fakeAgent) PGDropDB(_ context.Context, _, name string) error {
	if err := f.note("pg.db.drop", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	pg := f.pgState()
	delete(pg.dbs, name)
	for r, g := range pg.roles {
		pg.roles[r] = slices.DeleteFunc(g, func(d string) bool { return d == name })
	}
	return nil
}

func (f *fakeAgent) PGSetUser(_ context.Context, _, name, hash string, grant []string, conn int) error {
	if err := f.note("pg.user.set", name+" "+hash); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	pg := f.pgState()
	if _, ok := pg.roles[name]; !ok && hash == "" {
		return &agent.Error{Op: "pg.user.set", Code: "invalid", Message: "hash required"}
	}
	for _, d := range grant {
		if !slices.Contains(pg.roles[name], d) {
			pg.roles[name] = append(pg.roles[name], d)
		}
	}
	if _, ok := pg.roles[name]; !ok {
		pg.roles[name] = []string{}
	}
	f.calls = append(f.calls, "pg.conn "+name+" "+strings.Repeat("x", conn))
	return nil
}

func (f *fakeAgent) PGDropUser(_ context.Context, _, name string, dbs []string) error {
	if err := f.note("pg.user.drop", name+" "+strings.Join(dbs, ",")); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	pg := f.pgState()
	if _, ok := pg.roles[name]; !ok {
		return &agent.Error{Op: "pg.user.drop", Code: agent.CodeNotFound, Message: "no role"}
	}
	delete(pg.roles, name)
	return nil
}

func (f *fakeAgent) PGSuspend(_ context.Context, account string, suspended bool) error {
	if err := f.note("pg.suspend", account); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	pg := f.pgState()
	for r := range pg.roles {
		if strings.HasPrefix(r, account+"_") {
			pg.off[r] = suspended
		}
	}
	return nil
}

func (f *fakeAgent) PGSizes(_ context.Context, account string) (map[string]uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]uint64{}
	for d, a := range f.pgState().dbs {
		if a == account {
			out[d] = 3 << 20
		}
	}
	return out, nil
}

// PostgreSQL databases through the same functions as MySQL's (db.edit with server=PostgreSQL),
// with SCRAM verifiers, following the account's suspension and deletion.
func TestPostgresDatabasesOfAnAccount(t *testing.T) {
	e := newWriteEnv(t)
	su := func(fn string, v url.Values) doc {
		t.Helper()
		v.Set("su", "uxs1")
		return e.call(t, admin(), fn, v)
	}
	// the form offers both servers
	form := su("db.edit", url.Values{})
	if raw, _ := json.Marshal(form.raw); !strings.Contains(string(raw), `"PostgreSQL"`) {
		t.Fatalf("no PostgreSQL in the form: %s", raw)
	}
	if d := su("db.edit", url.Values{"sok": {"ok"}, "name": {"api"}, "username": {"api"},
		"password": {"Pg-secret-1"}, "confirm": {"Pg-secret-1"}, "server": {"PostgreSQL"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	pg := e.agent.pgState()
	if pg.dbs["uxs1_api"] != "uxs1" || !slices.Equal(pg.roles["uxs1_api"], []string{"uxs1_api"}) {
		t.Fatalf("%v %v", pg.dbs, pg.roles)
	}
	if _, ok := e.agent.dbs["uxs1_api"]; ok {
		t.Fatal("made on MySQL too")
	}
	var hash string
	for _, c := range e.agent.calls {
		if h, ok := strings.CutPrefix(c, "pg.user.set uxs1_api "); ok {
			hash = h
		}
	}
	if !strings.HasPrefix(hash, "SCRAM-SHA-256$4096:") || strings.Contains(hash, "Pg-secret-1") {
		t.Fatalf("verifier %q", hash)
	}
	// listed with its pair, port and size; the same name on MySQL is another database
	list := su("db", url.Values{})
	found := false
	for _, r := range list.Elem {
		if strings.Contains(string(r["pair"]), `uxs1_api-\u003ePostgreSQL`) {
			found = true
			if !strings.Contains(string(r["server_hostandport"]), "5432") || !strings.Contains(string(r["size"]), `"3"`) ||
				!strings.Contains(string(r["user_count"]), `"1"`) || r["version"] != nil {
				t.Errorf("%v", r)
			}
		}
	}
	if !found {
		t.Fatalf("not listed: %+v", list.Elem)
	}
	// users of it, a password change, a second user
	pair := "uxs1_api->PostgreSQL"
	if u := su("db.users", url.Values{"elid": {pair}}); len(u.Elem) != 1 {
		t.Fatalf("%+v", u.Elem)
	}
	if d := su("db.users.edit", url.Values{"sok": {"ok"}, "plid": {pair}, "elid": {"uxs1_api"},
		"password": {"Pg-secret-2"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := su("db.users.edit", url.Values{"sok": {"ok"}, "plid": {pair}, "name": {"ro"}, "password": {"Pg-secret-3"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if _, ok := pg.roles["uxs1_ro"]; !ok {
		t.Fatalf("%v", pg.roles)
	}
	// an unknown server is the field's error
	if d := su("db.edit", url.Values{"sok": {"ok"}, "name": {"x"}, "username": {"x"}, "password": {"p"}, "server": {"Oracle"}}); d.Error == nil ||
		d.Error.Type != "value" {
		t.Fatalf("%+v", d.Error)
	}
	// suspension reaches its roles
	if d := e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if !pg.off["uxs1_api"] || !e.agent.called("pg.suspend uxs1") {
		t.Fatalf("%v", pg.off)
	}
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if pg.off["uxs1_api"] {
		t.Fatal("still suspended")
	}
	// dropped: its users go with it, told which databases are left
	if d := su("db.delete", url.Values{"elid": {pair}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if len(pg.dbs) != 0 || len(pg.roles) != 0 {
		t.Fatalf("%v %v", pg.dbs, pg.roles)
	}
	// the account's deletion takes the rest
	su("db.edit", url.Values{"sok": {"ok"}, "name": {"two"}, "username": {"two"}, "password": {"Pg-secret-4"}, "server": {"PostgreSQL"}})
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if len(pg.dbs) != 0 || len(pg.roles) != 0 {
		t.Fatalf("left after the account: %v %v", pg.dbs, pg.roles)
	}
}
