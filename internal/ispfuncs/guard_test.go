package ispfuncs

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func TestGuardReports(t *testing.T) {
	ctx := context.Background()
	e := newWriteEnv(t)
	now := time.Unix(1_800_000_000, 0)
	e.funcs.Now = func() time.Time { return now }
	if _, err := e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error {
		a.Limits["limit_cl_pmem"], a.Limits["limit_cl_nproc"] = "512", "30"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AddGuardSamples(ctx, []store.GuardSample{
		{Account: "uxs1", At: now.Add(-2 * time.Hour).Unix(), CPU: 75.25, MemMB: 700, Procs: 9, Over: "cpu,pmem"},
		{Account: "uxs1", At: now.Add(-time.Minute).Unix(), CPU: 12.34, MemMB: 210.6, Procs: 4, IOKBs: 3},
		{Account: "uxs2", At: now.Add(-48 * time.Hour).Unix(), CPU: 99}, // older than a day
	}); err != nil {
		t.Fatal(err)
	}

	d := e.call(t, admin(), "anvisguard", nil)
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	rows := map[string]map[string]string{}
	for _, el := range d.Elem {
		n, _, _ := field(el, "name")
		rows[n] = map[string]string{}
		for _, k := range []string{"cpu", "mem_mb", "procs", "cpu_max", "mem_max", "minutes", "over_minutes", "limit_cl_cpu", "enforce"} {
			rows[n][k], _, _ = field(el, k)
		}
	}
	u1 := rows["uxs1"]
	if u1["cpu"] != "12.3" || u1["mem_mb"] != "210.6" || u1["procs"] != "4" || u1["cpu_max"] != "75.3" || u1["mem_max"] != "700" ||
		u1["minutes"] != "2" || u1["over_minutes"] != "1" || u1["limit_cl_cpu"] != "50" {
		t.Errorf("uxs1 %v", u1)
	}
	if !strings.Contains(u1["enforce"], "CPUQuota=50%") || !strings.Contains(u1["enforce"], "MemoryMax=512M") || !strings.Contains(u1["enforce"], "TasksMax=30") {
		t.Errorf("enforce %q", u1["enforce"])
	}
	if rows["uxs2"]["minutes"] != "0" {
		t.Error("a sample older than a day counted", rows["uxs2"])
	}
	if _, ok := rows["res1"]; ok {
		t.Error("a reseller listed among hosting accounts")
	}
	if d := e.call(t, "uxs1:uxs1 pw", "anvisguard", nil); errOf(d) != "access/anvisguard" {
		t.Error("an account sees everyone's use", errOf(d))
	}
	// a reseller: its own clients only
	d = e.call(t, "res1:res1 pw", "anvisguard", nil)
	if len(d.Elem) != 1 {
		t.Errorf("reseller sees %d accounts", len(d.Elem))
	}

	// history: the account's own minutes, or its manager's look at them
	d = e.call(t, "uxs1:uxs1 pw", "anvisguard.history", nil)
	if len(d.Elem) != 2 {
		t.Fatalf("history %d rows", len(d.Elem))
	}
	if v, _, _ := field(d.Elem[0], "over"); v != "cpu,pmem" {
		t.Error("over", v)
	}
	if d := e.call(t, "uxs1:uxs1 pw", "anvisguard.history", url.Values{"hours": {"1"}}); len(d.Elem) != 1 {
		t.Error("the last hour", len(d.Elem))
	}
	if d := e.call(t, admin(), "anvisguard.history", url.Values{"elid": {"uxs1"}}); len(d.Elem) != 2 {
		t.Error("admin looking at an account", errOf(d))
	}
	if d := e.call(t, "custom:custom pw", "anvisguard.history", url.Values{"elid": {"uxs1"}}); errOf(d) != "missed/elid" {
		t.Error("another account's history", errOf(d))
	}

	// userstat: the live counters, while the sample is fresh
	used := func() map[string]string {
		out := map[string]string{}
		for _, el := range e.call(t, "uxs1:uxs1 pw", "userstat", nil).Elem {
			_, k, _ := field(el, "name")
			if k == "" {
				k, _, _ = field(el, "name")
			}
			out[k], _, _ = field(el, "usages_used")
		}
		return out
	}()
	if used["limit_cl_pmem"] != "211" || used["limit_process"] != "4" || used["limit_cl_cpu"] != "12.3" || used["limit_memory"] != "211" {
		t.Errorf("userstat %v", used)
	}
	now = now.Add(10 * time.Minute)
	for _, el := range e.call(t, "uxs1:uxs1 pw", "userstat", nil).Elem {
		if _, k, _ := field(el, "name"); k == "limit_cl_pmem" {
			if v, _, _ := field(el, "usages_used"); v != "0" {
				t.Error("a stale sample reported", v)
			}
		}
	}
}
