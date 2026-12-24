package xosting

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/ispfuncs"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

type quotaAgent struct {
	ispfuncs.NodeAgent // only the quota calls are used
	q                  map[string]agent.Quota
	sets               int
}

func (a *quotaAgent) ReleaseDBs(_ context.Context, account string) (agent.DBRelease, error) {
	return agent.DBRelease{Users: []string{account + "_a", account + "_b"}, Killed: 4, Governor: true}, nil
}

func (a *quotaAgent) GetQuota(_ context.Context, name, _ string) (agent.Quota, error) {
	return a.q[name], nil
}

func (a *quotaAgent) SetQuota(_ context.Context, name, _ string, block, inodes uint64) error {
	a.sets++
	a.q[name] = agent.Quota{BlockHardKB: block, InodeHard: inodes}
	return nil
}

const plans = `# preset   sites mail dbs ftp cron cpu ram  io    nproc ep  backup disk inodes
nano       1     1    1   1   2    50   512  1024  30    8   off    2    100000
pro        -     -    -   -   -    200  2048 4096  100   30  on     20   -
`

const pw = "staff password 123"

func setup(t *testing.T) (*ispmgr.Server, *quotaAgent) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	err = st.ReplaceSnapshot(ctx, &store.Snapshot{
		Presets: []store.Preset{{Name: "nano", Level: 16}, {Name: "pro", Level: 16}, {Name: "reseller-s", Level: 24}},
		Accounts: []store.Account{
			{Name: "uxs1", Level: 16, Preset: "nano", Active: true, Limits: store.Limits{}},
			{Name: "uxs2", Level: 16, Preset: "pro", Active: true, Limits: store.Limits{}},
			{Name: "uxs3", Level: 16, Preset: "#custom", Active: true, Limits: store.Limits{}},
			{Name: "res1", Level: 24, Preset: "reseller-s", Active: true, Limits: store.Limits{}},
			{Name: "rc1", Level: 16, Owner: "res1", Preset: "#custom", Active: true, Limits: store.Limits{"limit_quota": "5120"}},
			{Name: "rc2", Level: 16, Owner: "res1", Preset: "#custom", Active: true, Limits: store.Limits{"limit_quota": "100"}},
			{Name: "uxs4", Level: 16, Preset: "nano", Active: true, Limits: store.Limits{"limit_inodes": "7"}},
		},
		Sites: []store.Site{{Name: "xs5.xosting.net", Account: "uxs1", Active: true, Aliases: []string{"www.xs5.xosting.net"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = st.SetStaff(ctx, "billing", ispmgr.LevelAdmin, pw)
	p, err := LoadTSV(strings.NewReader(plans))
	if err != nil {
		t.Fatal(err)
	}
	per, _ := LoadTSV(strings.NewReader("reseller-s 1 2 3 50000\n"))
	qa := &quotaAgent{q: map[string]agent.Quota{
		"uxs1": {BlockHardKB: 2097152}, "uxs2": {InodeHard: 5}, "uxs3": {InodeHard: 9},
		"rc1": {}, "rc2": {}, "uxs4": {},
	}}
	srv := ispmgr.NewServer(&ispfuncs.Auth{Store: st}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	// the core's function, which the zone guard wraps
	srv.Handle("webdomain.edit", func(_ context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return ispmgr.Form("webdomain.edit", ispmgr.Field{Key: "done", Val: ispmgr.S(c.Req.Get("name"))}), nil
	})
	srv.Handle("webdomain.delete", func(_ context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return ispmgr.Form("webdomain.delete", ispmgr.Field{Key: "deleted", Val: ispmgr.S(c.Req.ElID)}), nil
	})
	(&Ext{Store: st, Agent: qa, Inodes: p, PerGB: per}).Register(srv)
	return srv, qa
}

func apply(t *testing.T, srv *ispmgr.Server, form url.Values) map[string]json.RawMessage {
	t.Helper()
	form.Set("out", "json")
	form.Set("authinfo", "billing:"+pw)
	if form.Get("func") == "" {
		form.Set("func", "xosting.apply_limits")
	}
	r := httptest.NewRequest(http.MethodPost, "/ispmgr", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	var env struct{ Doc map[string]json.RawMessage }
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	return env.Doc
}

func val(d map[string]json.RawMessage, k string) string {
	var v struct {
		V string `json:"$"`
	}
	_ = json.Unmarshal(d[k], &v)
	return v.V
}

func TestLoadTSV(t *testing.T) {
	m, err := LoadTSV(strings.NewReader(plans))
	if err != nil || m["nano"] != 100000 || m["pro"] != 0 || len(m) != 2 {
		t.Fatalf("%v %v", m, err)
	}
	if _, err := LoadTSV(strings.NewReader("nano 1 x\n")); err == nil {
		t.Fatal("bad number accepted")
	}
}

func TestApplyLimits(t *testing.T) {
	srv, qa := setup(t)
	for _, tc := range []struct {
		acct string
		want string
	}{
		{"uxs1", "100000"}, // plan
		{"uxs2", "0"},      // plan says unlimited: the old limit goes
		{"uxs3", "9"},      // custom preset: left alone
		{"rc1", "250000"},  // reseller client: 5 GB × 50000/GB
		{"rc2", "30000"},   // the floor
		{"uxs4", "7"},      // the account's own limit_inodes wins
	} {
		d := apply(t, srv, url.Values{"elid": {tc.acct}})
		if _, ok := d["error"]; ok {
			t.Fatalf("%s: %s", tc.acct, d["error"])
		}
		if got := val(d, "inodes"); got != tc.want {
			t.Errorf("%s: inodes %s want %s", tc.acct, got, tc.want)
		}
	}
	if qa.q["uxs1"].BlockHardKB != 2097152 {
		t.Error("the disk limit was changed")
	}
	before := qa.sets
	apply(t, srv, url.Values{"elid": {"uxs1"}})
	if qa.sets != before {
		t.Error("an unchanged limit was written again")
	}
	d := apply(t, srv, url.Values{"elid": {"uxs1"}, "clear": {"yes"}})
	if val(d, "inodes") != "0" || qa.q["uxs1"].InodeHard != 0 {
		t.Errorf("clear: %v", qa.q["uxs1"])
	}
	if d := apply(t, srv, url.Values{"elid": {"ghost"}}); !strings.Contains(string(d["error"]), `"missed"`) {
		t.Errorf("unknown account: %s", d["error"])
	}
	// the fields hosting-service reads (app/ispmanager.py release_mysql)
	d = apply(t, srv, url.Values{"func": {"xosting.release_mysql"}, "elid": {"uxs1"}})
	if val(d, "mysql_users") != "uxs1_a uxs1_b" || val(d, "killed") != "4" || val(d, "restricted") != "yes" {
		t.Errorf("release_mysql: %v", d)
	}
	if d := apply(t, srv, url.Values{"func": {"xosting.release_mysql"}, "elid": {"ghost"}}); !strings.Contains(string(d["error"]), `"missed"`) {
		t.Errorf("release_mysql unknown account: %s", d["error"])
	}
}
