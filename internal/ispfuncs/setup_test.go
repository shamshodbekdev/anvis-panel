package ispfuncs

import (
	"net/url"
	"strings"
	"testing"
)

func TestSetup(t *testing.T) {
	e := newWriteEnv(t)
	get := func(k string) string {
		d := e.call(t, admin(), "setup", nil)
		if d.Error != nil {
			t.Fatalf("%+v", d.Error)
		}
		v, _, _ := field(d.raw, k)
		return v
	}
	errOf := func(d doc) string {
		if d.Error == nil {
			return ""
		}
		return d.Error.Type + "/" + d.Error.Object
	}
	// the start-up name servers until the setting is made
	if get("ns") != "ns1.example.net ns2.example.net" || get("step_ns") != "on" || get("done") != "off" {
		t.Fatalf("start: %q %q %q", get("ns"), get("step_ns"), get("done"))
	}
	if get("step_totp") != "off" {
		t.Errorf("totp step %q", get("step_totp"))
	}
	for _, bad := range []string{"ns1.only.example", "not_a host", "a.x b.x c.x d.x e.x f.x g.x"} {
		if d := e.call(t, admin(), "setup", url.Values{"sok": {"ok"}, "ns": {bad}}); errOf(d) != "value/ns" {
			t.Errorf("%q: %s", bad, errOf(d))
		}
	}
	if d := e.call(t, admin(), "setup", url.Values{"sok": {"ok"}, "ns": {"NS1.Host.UZ, ns2.host.uz"}, "done": {"on"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if get("ns") != "ns1.host.uz ns2.host.uz" || get("done") != "on" {
		t.Fatalf("saved: %q %q", get("ns"), get("done"))
	}
	// new zones take them
	if d := e.call(t, "uxs1:uxs1 pw", "domain.edit", url.Values{"sok": {"ok"}, "name": {"new.uz"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	ns := []string{}
	for _, r := range e.agent.zones["new.uz"] {
		if r.Type == "NS" {
			ns = append(ns, r.Content)
		}
	}
	if strings.Join(ns, " ") != "ns1.host.uz ns2.host.uz" {
		t.Errorf("zone NS %v", ns)
	}
	// administrators only, and not on another's behalf
	if d := e.call(t, "uxs1:uxs1 pw", "setup", nil); errOf(d) != "access/setup" {
		t.Errorf("account: %s", errOf(d))
	}
	if d := e.call(t, admin(), "setup", url.Values{"su": {"uxs1"}}); errOf(d) != "access/setup" {
		t.Errorf("su: %s", errOf(d))
	}
}
