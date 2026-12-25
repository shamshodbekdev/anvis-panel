package ispfuncs

import (
	"context"
	"net/url"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
)

func (f *fakeAgent) SetDBLimits(_ context.Context, account string, l agent.DBLimits) error {
	if err := f.note("db.limits", account); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dbLimits == nil {
		f.dbLimits = map[string]agent.DBLimits{}
	}
	f.dbLimits[account] = l
	return nil
}

func (f *fakeAgent) DBWatchdog(_ context.Context, maxSeconds int) ([]agent.Stopped, error) {
	if err := f.note("db.watchdog", ""); err != nil {
		return nil, err
	}
	return []agent.Stopped{{Account: "uxs1", User: "uxs1_wp", Seconds: maxSeconds + 5}}, nil
}

// The plan's MySQL limits reach the account's users: with a new user, and when the plan changes
// (lifted too); the watchdog's stops go into the audit log.
func TestMySQLLimitsFollowThePlan(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	su := func(fn string, v url.Values) doc {
		t.Helper()
		v.Set("su", "uxs1")
		return e.call(t, admin(), fn, v)
	}
	// no limits in the plan: nothing set
	if d := su("db.edit", url.Values{"sok": {"ok"}, "name": {"a"}, "username": {"a"}, "password": {"Db-pw-001"}, "server": {"MySQL"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if e.agent.called("db.limits uxs1") {
		t.Fatal("limits set without a plan's limit")
	}
	// the plan gets limits: every user takes them
	if d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "limit_mysql_maxuserconn": {"15"},
		"limit_mysql_query": {"90000"}, "limit_mysql_update": {"bad"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	want := agent.DBLimits{MaxUserConnections: 15, MaxQueriesPerHour: 90000}
	if got := e.agent.dbLimits["uxs1"]; got != want {
		t.Fatalf("%+v", got)
	}
	// a new user too
	e.agent.dbLimits = nil
	if d := su("db.edit", url.Values{"sok": {"ok"}, "name": {"b"}, "username": {"b"}, "password": {"Db-pw-002"}, "server": {"MySQL"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if got := e.agent.dbLimits["uxs1"]; got != want {
		t.Fatalf("new user: %+v", got)
	}
	// limits lifted from the plan are lifted from the users
	if d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "limit_mysql_maxuserconn": {""},
		"limit_mysql_query": {""}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if got := e.agent.dbLimits["uxs1"]; got != (agent.DBLimits{}) {
		t.Fatalf("not lifted: %+v", got)
	}

	// the watchdog
	st, err := e.funcs.MySQLWatchdog(ctx, 300)
	if err != nil || len(st) != 1 {
		t.Fatal(st, err)
	}
	log, err := e.st.AuditLog(ctx, 20)
	found := false
	for _, x := range log {
		found = found || (x.Action == "db.watchdog" && x.Target == "uxs1/uxs1_wp" && x.Params["seconds"] == "305" && x.Actor == "system")
	}
	if err != nil || !found {
		t.Fatalf("%v %+v", err, log)
	}
	if st, _ := e.funcs.MySQLWatchdog(ctx, 0); st != nil {
		t.Fatal("off at 0")
	}
}
