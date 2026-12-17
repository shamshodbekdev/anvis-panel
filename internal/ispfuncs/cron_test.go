package ispfuncs

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func text(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var v struct {
		T string `json:"$"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return v.T
}

// The mobile panel's calls (internal/panel/services.go): cronCreate sends the expert
// schedule's five inputs, then finds the new job in the list by command and schedule;
// cronUpdate and cronDelete send the list's key back as elid. All with su=<account>.
func TestCronAsTheMobilePanelCallsIt(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	su := func(fn string, v url.Values) doc {
		t.Helper()
		v.Set("su", "uxs1")
		return e.call(t, admin(), fn, v)
	}
	create := func(cmd, sched string, f ...string) doc {
		return su("scheduler.edit", url.Values{"sok": {"ok"}, "command": {cmd}, "schedule_type": {"type_expert"},
			"active": {"on"}, "description": {"site " + cmd}, "input_min": {f[0]}, "input_hour": {f[1]},
			"input_dmonth": {f[2]}, "input_month": {f[3]}, "input_dweek": {f[4]}})
	}
	if d := create("php -f /var/www/uxs1/data/www/a.uz/cron.php", "", "*/5", "*", "*", "*", "*"); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := create("true", "", "0", "3", "*", "*", "mon-fri"); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	tab := e.agent.crontabs["uxs1"]
	want := []agent.CronJob{
		{Schedule: "*/5 * * * *", Command: "php -f /var/www/uxs1/data/www/a.uz/cron.php", Description: "site php -f /var/www/uxs1/data/www/a.uz/cron.php", Active: true},
		{Schedule: "0 3 * * mon-fri", Command: "true", Description: "site true", Active: true},
	}
	if len(tab.jobs) != 2 || tab.jobs[0] != want[0] || tab.jobs[1] != want[1] || tab.suspended {
		t.Fatalf("%+v", tab)
	}
	list := su("scheduler", url.Values{})
	if len(list.Elem) != 2 {
		t.Fatalf("%+v", list.Elem)
	}
	row := list.Elem[1]
	if text(t, row["command"]) != "true" || text(t, row["interval"]) != "0 3 * * mon-fri" ||
		text(t, row["active"]) != "on" || text(t, row["description"]) != "site true" {
		t.Fatalf("%v", row)
	}
	key := text(t, row["key"])

	// cronUpdate: active false / true
	if d := su("scheduler.suspend", url.Values{"elid": {key}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if e.agent.crontabs["uxs1"].jobs[1].Active {
		t.Error("not switched off on the node")
	}
	if j, _ := e.st.CronJobs(ctx, "uxs1"); j[1].Active {
		t.Error("not switched off in the store")
	}
	if d := su("scheduler.resume", url.Values{"elid": {key}}); d.Error != nil || !e.agent.crontabs["uxs1"].jobs[1].Active {
		t.Fatalf("resume: %+v", d.Error)
	}

	// the account's suspension reaches its crontab, and its resumption brings it back
	e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	if tab := e.agent.crontabs["uxs1"]; !tab.suspended || len(tab.jobs) != 2 {
		t.Errorf("suspend: %+v", tab)
	}
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if e.agent.crontabs["uxs1"].suspended {
		t.Error("still suspended after the account's resumption")
	}

	// cronDelete
	if d := su("scheduler.delete", url.Values{"elid": {key}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if tab := e.agent.crontabs["uxs1"]; len(tab.jobs) != 1 || tab.jobs[0].Command != want[0].Command {
		t.Errorf("%+v", tab)
	}
	if n, _ := e.st.CountCronJobs(ctx, "uxs1"); n != 1 {
		t.Error(n)
	}
	if d := su("scheduler.delete", url.Values{"elid": {key}}); errOf(d) != "missed/elid" {
		t.Errorf("twice: %s", errOf(d))
	}
}

func TestCronForm(t *testing.T) {
	e := newWriteEnv(t)
	u := "uxs1:uxs1 pw"
	d := e.call(t, u, "scheduler.edit", url.Values{})
	if d.Error != nil || text(t, d.raw["input_min"]) != "*" || text(t, d.raw["schedule_type"]) != "type_expert" ||
		text(t, d.raw["active"]) != "on" {
		t.Fatalf("%+v %v", d.Error, d.raw)
	}
	e.call(t, u, "scheduler.edit", url.Values{"sok": {"ok"}, "command": {"true"}, "description": {"d"},
		"input_min": {"15"}, "input_hour": {"2"}, "input_dmonth": {"*"}, "input_month": {"jan"}, "input_dweek": {"*"}})
	jobs, _ := e.st.CronJobs(context.Background(), "uxs1")
	key := jobs[0].ID
	d = e.call(t, u, "scheduler.edit", url.Values{"elid": {itoa64(key)}})
	if text(t, d.raw["input_min"]) != "15" || text(t, d.raw["input_month"]) != "jan" || text(t, d.raw["command"]) != "true" {
		t.Fatalf("%v", d.raw)
	}
	// an edit changes only what it sends
	if d := e.call(t, u, "scheduler.edit", url.Values{"sok": {"ok"}, "elid": {itoa64(key)}, "command": {"false"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if j, _ := e.st.CronJob(context.Background(), key); j.Command != "false" || j.Schedule != "15 2 * jan *" || j.Description != "d" {
		t.Errorf("%+v", j)
	}
	// a special schedule fits in the first input
	if d := e.call(t, u, "scheduler.edit", url.Values{"sok": {"ok"}, "elid": {itoa64(key)}, "input_min": {"@daily"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if j, _ := e.st.CronJob(context.Background(), key); j.Schedule != "@daily" {
		t.Errorf("%+v", j)
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

func TestCronChecks(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	u, other := "uxs1:uxs1 pw", "custom:custom pw"
	job := func(cmd string, f ...string) url.Values {
		v := url.Values{"sok": {"ok"}, "command": {cmd}, "schedule_type": {"type_expert"}}
		for i, k := range cronInputs {
			if i < len(f) {
				v.Set(k, f[i])
			}
		}
		return v
	}
	if d := e.call(t, u, "scheduler.edit", job("true", "*", "*", "*", "*", "*")); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	jobs, _ := e.st.CronJobs(ctx, "uxs1")
	key := itoa64(jobs[0].ID)
	for name, v := range map[string]url.Values{
		"minute 60":         job("true", "60", "*", "*", "*", "*"),
		"four fields":       job("true", "*", "*", "*", "*"),
		"step on a value":   job("true", "5/10", "*", "*", "*", "*"),
		"empty command":     job("  ", "*", "*", "*", "*", "*"),
		"two lines":         job("a\n* * * * * b", "*", "*", "*", "*", "*"),
		"a field injection": job("true", "* * * * *", "x", "*", "*", "*"),
		"long command":      job(string(make([]byte, 4097)), "*", "*", "*", "*", "*"),
		"basic schedule":    {"sok": {"ok"}, "command": {"true"}, "schedule_type": {"every_day"}},
		"description lines": {"sok": {"ok"}, "command": {"true"}, "input_min": {"*"}, "input_hour": {"*"},
			"input_dmonth": {"*"}, "input_month": {"*"}, "input_dweek": {"*"}, "description": {"a\nMAILTO=x"}},
	} {
		if d := e.call(t, u, "scheduler.edit", v); errOf(d) == "" || d.Error.Type != "value" {
			t.Errorf("%s: %s", name, errOf(d))
		}
	}
	if n, _ := e.st.CountCronJobs(ctx, "uxs1"); n != 1 {
		t.Errorf("refused jobs stored: %d", n)
	}
	// another account sees, changes and removes nothing
	if l := e.call(t, other, "scheduler", url.Values{}); len(l.Elem) != 0 {
		t.Errorf("%+v", l.Elem)
	}
	for _, fn := range []string{"scheduler.delete", "scheduler.suspend", "scheduler.resume"} {
		if d := e.call(t, other, fn, url.Values{"elid": {key}}); errOf(d) != "missed/elid" {
			t.Errorf("%s: %s", fn, errOf(d))
		}
	}
	if d := e.call(t, other, "scheduler.edit", url.Values{"sok": {"ok"}, "elid": {key}, "command": {"id"}}); errOf(d) != "missed/elid" {
		t.Errorf("edit: %s", errOf(d))
	}
	if d := e.call(t, other, "scheduler.edit", url.Values{"elid": {key}}); errOf(d) != "value/elid" {
		t.Errorf("form: %s", errOf(d))
	}
	for _, bad := range []string{"x", "0", "-1", "1 OR 1"} {
		if d := e.call(t, u, "scheduler.delete", url.Values{"elid": {bad}}); errOf(d) != "missed/elid" {
			t.Errorf("%q: %s", bad, errOf(d))
		}
	}
	// the plan's limit
	_, _ = e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error { a.Limits["limit_scheduler"] = "1"; return nil })
	if d := e.call(t, u, "scheduler.edit", job("true", "*", "*", "*", "*", "*")); errOf(d) != "limit/limit_scheduler" {
		t.Errorf("limit: %s", errOf(d))
	}
	stat := e.call(t, u, "userstat", url.Values{})
	for _, r := range stat.Elem {
		if text(t, r["name"]) == "Cron jobs" && (text(t, r["usages_used"]) != "1" || text(t, r["usages_total"]) != "1") {
			t.Errorf("usage %v", r)
		}
	}
	_, _ = e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error { a.Limits["limit_scheduler"] = ""; return nil })

	// the node refuses: nothing is stored, the crontab stays as the list shows it
	e.agent.failNext = "cron.set:failed"
	if d := e.call(t, u, "scheduler.edit", job("echo new", "*", "*", "*", "*", "*")); d.Error == nil {
		t.Fatal("a failed write was reported as done")
	}
	if n, _ := e.st.CountCronJobs(ctx, "uxs1"); n != 1 {
		t.Errorf("stored without the node: %d", n)
	}
	e.agent.failNext = "cron.set:failed"
	if d := e.call(t, u, "scheduler.delete", url.Values{"elid": {key}}); d.Error == nil {
		t.Fatal("a failed delete was reported as done")
	}
	if n, _ := e.st.CountCronJobs(ctx, "uxs1"); n != 1 {
		t.Errorf("deleted without the node: %d", n)
	}
}

func TestCronGoesWithTheAccount(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	// uxs2 has nothing that keeps it from being deleted
	if d := e.call(t, admin(), "scheduler.edit", url.Values{"su": {"uxs2"}, "sok": {"ok"}, "command": {"true"},
		"input_min": {"@hourly"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if tab, ok := e.agent.crontabs["uxs2"]; !ok || !tab.suspended {
		t.Fatalf("a suspended account's crontab: %+v %v", tab, ok)
	}
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs2"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if _, ok := e.agent.crontabs["uxs2"]; ok {
		t.Error("crontab outlived its account")
	}
	if n, _ := e.st.CountCronJobs(ctx, "uxs2"); n != 0 {
		t.Error(n)
	}
	if !e.agent.called("cron.remove uxs2") {
		t.Error("cron.remove not called")
	}
}

// The agent's schedule rule (agent/src/cron.rs, tested against cronie): the panel
// accepts exactly what the node accepts.
func TestCronScheduleMatchesTheAgent(t *testing.T) {
	for _, ok := range []string{"* * * * *", "0 0 1 1 0", "59 23 31 12 7", "*/15 0-6,22-23 */2 jan-mar SUN",
		"1-5/2 * * * *", "1,2,3 4 5 6 sat", "@reboot", "@hourly", " 1  2 3 4 5 "} {
		if _, good := cronSchedule(ok); !good {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *",
		"* * 32 * *", "* * * 13 *", "* * * * 8", "5-1 * * * *", "*/0 * * * *", "*/ * * * *", "a * * * *",
		"* * * * mon,", "-1 * * * *", "* * * jan- *", "@every", "@daily extra", "* * * * * ;rm", "1;2 * * * *",
		"*/100 * * * *", "001 * * * *", "5/10 * * * *", "* * * * */0", "1-5/0 * * * *"} {
		if _, good := cronSchedule(bad); good {
			t.Errorf("accepted %q", bad)
		}
	}
	if s, _ := cronSchedule(" 1  2 3 4 5 "); s != "1 2 3 4 5" {
		t.Error(s)
	}
}
