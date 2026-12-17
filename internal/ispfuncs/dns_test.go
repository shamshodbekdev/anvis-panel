package ispfuncs

import (
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func TestDNSZoneLifecycle(t *testing.T) {
	e := newWriteEnv(t)
	u1 := "uxs1:uxs1 pw"
	// a zone with the template: name servers, the site and mail on the address, SPF
	d := e.call(t, u1, "domain.edit", url.Values{"sok": {"ok"}, "name": {"Shop.UZ"}})
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	recs := e.agent.zones["shop.uz"]
	want := map[string]bool{"SOA shop.uz": false, "NS shop.uz ns1.example.net": false, "NS shop.uz ns2.example.net": false,
		"A shop.uz 203.0.113.7": false, "A www.shop.uz 203.0.113.7": false, "MX shop.uz mail.shop.uz": false,
		`TXT shop.uz "v=spf1 ip4:203.0.113.7 a mx ~all"`: false}
	for _, r := range recs {
		k := r.Type + " " + r.Name + " " + r.Content
		if r.Type == "SOA" {
			k = "SOA shop.uz"
			if !strings.HasPrefix(r.Content, "ns1.example.net hostmaster.shop.uz ") {
				t.Errorf("SOA %q", r.Content)
			}
		}
		if _, ok := want[k]; ok {
			want[k] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Errorf("template record missing: %s", k)
		}
	}
	if d := e.call(t, u1, "domain", nil); !strings.Contains(string(d.raw["elem"]), `"shop.uz"`) {
		t.Error("the new zone is not listed")
	}
	// one name, one owner
	if d := e.call(t, "custom:custom pw", "domain.edit", url.Values{"sok": {"ok"}, "name": {"shop.uz"}}); d.Error == nil {
		t.Error("a second owner for a zone")
	}

	// records: listed without the SOA, added in short forms
	d = e.call(t, u1, "domain.record", url.Values{"elid": {"shop.uz"}})
	if len(d.Elem) != len(recs)-1 {
		t.Fatalf("%d rows for %d records", len(d.Elem), len(recs))
	}
	for _, row := range d.Elem {
		if v, _, _ := field(row, "rtype"); v == "SOA" {
			t.Error("SOA listed")
		}
	}
	add := func(name, rtype, value string, extra ...string) doc {
		f := url.Values{"sok": {"ok"}, "plid": {"shop.uz"}, "name": {name}, "rtype": {rtype}, "value": {value}}
		for i := 0; i+1 < len(extra); i += 2 {
			f.Set(extra[i], extra[i+1])
		}
		return e.call(t, u1, "domain.record.edit", f)
	}
	if d := add("blog", "CNAME", "@"); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := add("@", "TXT", `google-site-verification=abc "quoted"`); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := add("@", "MX", "mx2", "prio", "20"); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := add("@", "MX", "mx3"); errOf(d) != "value/prio" {
		t.Error("an MX without a priority", errOf(d))
	}
	if d := add("x", "PTR", "a.uz"); errOf(d) != "value/rtype" {
		t.Error("a type that is not offered", errOf(d))
	}
	if d := add("x", "A", "203.0.113.9", "ttl", "5"); errOf(d) != "value/ttl" {
		t.Error("a TTL of 5", errOf(d))
	}
	got := map[string]bool{}
	for _, c := range e.agent.calls {
		got[c] = true
	}
	for _, c := range []string{
		"dns.record.set shop.uz CNAME blog.shop.uz shop.uz",
		`dns.record.set shop.uz TXT shop.uz "google-site-verification=abc \"quoted\""`,
		"dns.record.set shop.uz MX shop.uz mx2.shop.uz",
	} {
		if !got[c] {
			t.Errorf("not sent: %s", c)
		}
	}
	// change and delete by the record's key
	var key string
	for _, r := range e.agent.zones["shop.uz"] {
		if r.Type == "A" && r.Name == "shop.uz" {
			key = strconv.FormatUint(r.ID, 10)
		}
	}
	if d := e.call(t, u1, "domain.record.edit", url.Values{"plid": {"shop.uz"}, "elid": {key}}); formValue(d, "value") != "203.0.113.7" {
		t.Error("the edit form does not show the record", d.raw)
	}
	if d := e.call(t, u1, "domain.record.edit", url.Values{"sok": {"ok"}, "plid": {"shop.uz"}, "elid": {key}, "name": {"@"},
		"rtype": {"A"}, "value": {"203.0.113.8"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := e.call(t, u1, "domain.record.delete", url.Values{"plid": {"shop.uz"}, "elid": {key}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	for _, r := range e.agent.zones["shop.uz"] {
		if strconv.FormatUint(r.ID, 10) == key {
			t.Error("the record is still there")
		}
	}

	// another account sees nothing of it and changes nothing
	u2 := "custom:custom pw"
	for _, fn := range []string{"domain.record", "domain.record.edit", "domain.record.delete"} {
		if d := e.call(t, u2, fn, url.Values{"sok": {"ok"}, "elid": {"shop.uz"}, "plid": {"shop.uz"}, "rtype": {"A"}, "value": {"203.0.113.66"}}); errOf(d) != "missed/elid" {
			t.Errorf("%s by another account: %s", fn, errOf(d))
		}
	}
	if d := e.call(t, u2, "domain.delete", url.Values{"elid": {"shop.uz"}}); errOf(d) != "missed/elid" {
		t.Error("another account deleted the zone", errOf(d))
	}
	// the administrator acting for the owner may
	if d := e.call(t, admin(), "domain.record", url.Values{"elid": {"shop.uz"}, "su": {"uxs1"}}); d.Error != nil {
		t.Errorf("admin via su: %+v", d.Error)
	}

	if d := e.call(t, u1, "domain.delete", url.Values{"elid": {"shop.uz"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if _, ok := e.agent.zones["shop.uz"]; ok {
		t.Error("the zone is still served")
	}
	if d := e.call(t, u1, "domain", nil); strings.Contains(string(d.raw["elem"]), `"shop.uz"`) {
		t.Error("the zone is still listed")
	}
}

func TestDNSZoneLimitAndChecks(t *testing.T) {
	e := newWriteEnv(t)
	if _, err := e.st.UpdateAccount(t.Context(), "uxs1", func(a *store.Account) error { a.Limits["limit_domains"] = "1"; return nil }); err != nil {
		t.Fatal(err)
	}
	// uxs1 has a.uz already
	if d := e.call(t, "uxs1:uxs1 pw", "domain.edit", url.Values{"sok": {"ok"}, "name": {"two.uz"}}); errOf(d) != "limit/limit_domains" {
		t.Error("over the zone limit", errOf(d))
	}
	if d := e.call(t, "custom:custom pw", "domain.edit", url.Values{"sok": {"ok"}, "name": {"not a name"}}); errOf(d) != "value/name" {
		t.Error(errOf(d))
	}
	if d := e.call(t, "custom:custom pw", "domain.edit", url.Values{"sok": {"ok"}, "name": {"ok.uz"}, "ip": {"2001:db8::1"}}); errOf(d) != "value/ip" {
		t.Error(errOf(d))
	}
	// the node refuses: nothing is recorded
	e.agent.failNext = "dns.zone.create:failed"
	if d := e.call(t, "custom:custom pw", "domain.edit", url.Values{"sok": {"ok"}, "name": {"ok.uz"}}); d.Error == nil {
		t.Error("no error")
	}
	if _, err := e.st.DNSDomainByName(t.Context(), "ok.uz"); err == nil {
		t.Error("a zone recorded that the node did not make")
	}
	e.funcs.DNS.NameServers = nil
	if d := e.call(t, "custom:custom pw", "domain.edit", url.Values{"sok": {"ok"}, "name": {"ok.uz"}}); errOf(d) != "error/dns" {
		t.Error("a zone without name servers", errOf(d))
	}
}

func TestTXTValue(t *testing.T) {
	long := strings.Repeat("k", 300)
	for in, want := range map[string]string{
		`v=spf1 -all`:      `"v=spf1 -all"`,
		`"already quoted"`: `"already quoted"`,
		`a\b`:              `"a\\b"`,
		long:               `"` + long[:255] + `" "` + long[255:] + `"`,
	} {
		if got := txtValue(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	for in, want := range map[string]string{"": "a.uz", "@": "a.uz", "www": "www.a.uz", "WWW.A.UZ.": "www.a.uz", "x.b.uz": "x.b.uz.a.uz"} {
		if got := recordName("a.uz", in); got != want {
			t.Errorf("name %q: %q", in, got)
		}
	}
}
