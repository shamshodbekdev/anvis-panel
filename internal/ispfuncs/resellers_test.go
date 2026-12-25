package ispfuncs

import (
	"context"
	"net/url"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func resellerEnv(t *testing.T) *writeEnv {
	t.Helper()
	e := newWriteEnv(t)
	if err := e.st.SetPreset(context.Background(), store.Preset{Name: "rstart", Level: ispmgr.LevelReseller,
		Limits: store.Limits{"limit_users": "2", "limit_quota": "3072", "limit_webdomains": "3", "limit_cl_cpu": "100"}}); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestResellerLifecycle(t *testing.T) {
	ctx := context.Background()
	e := resellerEnv(t)
	// as the hosting service creates one
	d := e.call(t, admin(), "reseller.edit", url.Values{"sok": {"ok"}, "name": {"rab12"}, "passwd": {"Reseller pw 1"},
		"confirm": {"Reseller pw 1"}, "preset": {"rstart"}})
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	r, err := e.st.Account(ctx, "rab12")
	if err != nil || r.Level != ispmgr.LevelReseller || r.Preset != "rstart" || r.Limits["limit_users"] != "2" || !r.Active {
		t.Fatalf("%+v %v", r, err)
	}
	if e.agent.user("rab12") != nil {
		t.Fatal("a reseller got a system user")
	}
	// it signs in with its own password and is a reseller
	if d := e.call(t, "rab12:Reseller pw 1", "user", nil); d.Error != nil {
		t.Fatalf("reseller sign-in: %+v", d.Error)
	}
	if d := e.call(t, "rab12:wrong", "user", nil); errOf(d) != "auth/badpassword" && d.Error == nil {
		t.Fatal("a wrong password accepted")
	}
	// clients within its totals: two clients, 3072 MB, three sites
	mk := func(name, quota, sites string) doc {
		return e.call(t, "rab12:Reseller pw 1", "user.edit", url.Values{"sok": {"ok"}, "name": {name}, "passwd": {"Client pw 1"},
			"preset": {"nano"}, "limit_quota": {quota}, "limit_webdomains": {sites}, "limit_emails": {"5"}, "limit_db": {"1"}})
	}
	if d := mk("rc1", "2048", "2"); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := mk("rc2", "2048", "1"); errOf(d) != "limit/limit_quota" {
		t.Fatal("disk over the reseller's total", errOf(d))
	}
	if d := mk("rc2", "1024", "2"); errOf(d) != "limit/limit_webdomains" {
		t.Fatal("sites over the total", errOf(d))
	}
	if d := mk("rc2", "1024", "1"); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := mk("rc3", "1", "0"); errOf(d) != "limit/limit_users" {
		t.Fatal("a third client", errOf(d))
	}
	// raising one client's limit counts the others, not its own old value
	if d := e.call(t, "rab12:Reseller pw 1", "user.edit", url.Values{"sok": {"ok"}, "elid": {"rc2"},
		"limit_quota": {"1024"}, "limit_webdomains": {"1"}}); d.Error != nil {
		t.Fatalf("an edit within the totals: %+v", d.Error)
	}
	if d := e.call(t, "rab12:Reseller pw 1", "user.edit", url.Values{"sok": {"ok"}, "elid": {"rc2"},
		"limit_quota": {"1025"}}); errOf(d) != "limit/limit_quota" {
		t.Fatal("an edit over the totals", errOf(d))
	}

	// the list: what it may give and what it has given
	d = e.call(t, admin(), "reseller", nil)
	var row map[string]string
	for _, el := range d.Elem {
		if v, _, _ := field(el, "name"); v == "rab12" {
			row = map[string]string{}
			for _, k := range []string{"clients", "limit_users", "given_quota", "given_webdomains", "active"} {
				row[k], _, _ = field(el, k)
			}
		}
	}
	if row == nil || row["clients"] != "2" || row["limit_users"] != "2" || row["given_quota"] != "3072" ||
		row["given_webdomains"] != "3" || row["active"] != "on" {
		t.Fatalf("reseller row %v", row)
	}
	if d := e.call(t, "rab12:Reseller pw 1", "reseller", nil); errOf(d) != "access/reseller" {
		t.Fatal("a reseller lists resellers", errOf(d))
	}
	// user.* does not touch a reseller
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"rab12"}}); d.Error == nil {
		t.Fatal("user.delete removed a reseller")
	}

	// password (the old one stops working), preset change
	if d := e.call(t, admin(), "reseller.edit", url.Values{"sok": {"ok"}, "elid": {"rab12"}, "passwd": {"Reseller pw 2"},
		"confirm": {"Reseller pw 2"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := e.call(t, "rab12:Reseller pw 1", "user", nil); d.Error == nil {
		t.Fatal("the old password still works")
	}
	if d := e.call(t, admin(), "reseller.edit", url.Values{"sok": {"ok"}, "elid": {"rab12"}, "preset": {"nano"}}); errOf(d) != "missed/preset" {
		t.Fatal("a hosting preset for a reseller", errOf(d))
	}

	// suspend: the reseller and its clients
	if d := e.call(t, admin(), "reseller.suspend", url.Values{"elid": {"rab12"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	for _, n := range []string{"rab12", "rc1", "rc2"} {
		if a, _ := e.st.Account(ctx, n); a.Active {
			t.Errorf("%s still active", n)
		}
	}
	if !e.agent.user("rc1").locked {
		t.Error("a client's system user not locked")
	}
	if d := e.call(t, "rab12:Reseller pw 2", "user", nil); d.Error == nil {
		t.Fatal("a suspended reseller signs in")
	}
	if d := e.call(t, admin(), "reseller.resume", url.Values{"elid": {"rab12"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	for _, n := range []string{"rab12", "rc1", "rc2"} {
		if a, _ := e.st.Account(ctx, n); !a.Active {
			t.Errorf("%s not resumed", n)
		}
	}

	// delete: the reseller and its clients, from the store and the system
	if d := e.call(t, admin(), "reseller.delete", url.Values{"elid": {"rab12"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	for _, n := range []string{"rab12", "rc1", "rc2"} {
		if _, err := e.st.Account(ctx, n); err == nil {
			t.Errorf("%s still there", n)
		}
	}
	if e.agent.user("rc1") != nil {
		t.Error("a client's system user left behind")
	}
	if d := e.call(t, admin(), "reseller.delete", url.Values{"elid": {"rab12"}}); d.Error != nil {
		t.Fatal("deleting again is ok", errOf(d))
	}
}

func TestResellerOnlyByAdmin(t *testing.T) {
	e := resellerEnv(t)
	for _, fn := range []string{"reseller.edit", "reseller.suspend", "reseller.resume", "reseller.delete"} {
		if d := e.call(t, "uxs1:uxs1 pw", fn, url.Values{"sok": {"ok"}, "name": {"rx"}, "elid": {"res1"}}); errOf(d) != "access/reseller" {
			t.Errorf("%s by a hosting account: %s", fn, errOf(d))
		}
	}
	if d := e.call(t, admin(), "reseller.edit", url.Values{"sok": {"ok"}, "name": {"billing"}, "passwd": {"Long-pw-x"}}); errOf(d) != "exists/user" {
		t.Error("a reseller named as staff", errOf(d))
	}
	if d := e.call(t, admin(), "reseller.edit", url.Values{"sok": {"ok"}, "name": {"Bad Name"}, "passwd": {"Long-pw-x"}}); errOf(d) != "value/name" {
		t.Error(errOf(d))
	}
	if d := e.call(t, admin(), "reseller.suspend", url.Values{"elid": {"uxs1"}}); errOf(d) != "missed/elid" {
		t.Error("a hosting account suspended as a reseller", errOf(d))
	}
}

func TestResellerPerClientCaps(t *testing.T) {
	e := resellerEnv(t)
	if d := e.call(t, admin(), "reseller.edit", url.Values{"sok": {"ok"}, "name": {"rab13"}, "passwd": {"Reseller pw 1"},
		"confirm": {"Reseller pw 1"}, "preset": {"rstart"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	as := "rab13:Reseller pw 1"
	mk := func(cpu string) doc {
		v := url.Values{"sok": {"ok"}, "name": {"rcc1"}, "passwd": {"Client pw 1"}, "preset": {"nano"}, "limit_quota": {"1024"}, "limit_webdomains": {"1"}}
		if cpu != "-" {
			v.Set("limit_cl_cpu", cpu)
		}
		return e.call(t, as, "user.edit", v)
	}
	if d := mk("400"); errOf(d) != "value/limit_cl_cpu" {
		t.Fatalf("a client above the reseller's CPU: %s %+v", errOf(d), d.Error)
	}
	if d := mk(""); errOf(d) != "value/limit_cl_cpu" {
		t.Fatalf("an unlimited CPU when the reseller's is capped: %s", errOf(d))
	}
	if d := mk("100"); d.Error != nil {
		t.Fatalf("at the cap: %+v", d.Error)
	}
	if d := e.call(t, as, "user.edit", url.Values{"sok": {"ok"}, "elid": {"rcc1"}, "limit_cl_cpu": {"150"}}); errOf(d) != "value/limit_cl_cpu" {
		t.Fatalf("raised above the cap on an edit: %s", errOf(d))
	}
	if d := e.call(t, as, "user.edit", url.Values{"sok": {"ok"}, "elid": {"rcc1"}, "limit_cl_cpu": {"50"}}); d.Error != nil {
		t.Fatalf("lowered: %+v", d.Error)
	}
	// the administrator is not held by a reseller's caps
	if d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"rcc1"}, "limit_cl_cpu": {"200"}}); d.Error != nil {
		t.Fatalf("admin: %+v", d.Error)
	}
}
