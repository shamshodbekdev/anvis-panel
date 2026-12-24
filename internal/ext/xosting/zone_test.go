package xosting

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestZoneGuard(t *testing.T) {
	srv, _ := setup(t)
	edit := func(kv ...string) map[string]json.RawMessage {
		f := url.Values{"func": {"webdomain.edit"}}
		for i := 0; i+1 < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return apply(t, srv, f)
	}
	refused := func(d map[string]json.RawMessage) string {
		var e struct {
			Type   string `json:"$type"`
			Object string `json:"$object"`
			Msg    struct {
				V string `json:"$"`
			} `json:"msg"`
		}
		_ = json.Unmarshal(d["error"], &e)
		if e.Type == "" {
			return ""
		}
		return e.Type + "(" + e.Object + ") " + e.Msg.V
	}

	cases := []struct {
		what   string
		kv     []string
		refuse bool
	}{
		{"a customer's new site under the zone", []string{"su", "uxs1", "sok", "ok", "name", "xs9.xosting.net"}, true},
		{"  in capitals, with the root dot", []string{"su", "uxs1", "sok", "ok", "name", "XS9.Xosting.NET."}, true},
		{"  the zone itself", []string{"su", "uxs1", "sok", "ok", "name", "xosting.net"}, true},
		{"  as an alias of the customer's own domain", []string{"su", "uxs1", "sok", "ok", "name", "shop.uz", "aliases", "www.shop.uz, xs9.xosting.net"}, true},
		{"  as an alias added to its own free address", []string{"su", "uxs1", "sok", "ok", "elid", "xs5.xosting.net", "aliases", "www.xs5.xosting.net xs6.xosting.net"}, true},
		{"  another customer's site cannot lend its names", []string{"su", "uxs2", "sok", "ok", "elid", "xs5.xosting.net", "name", "xs5.xosting.net"}, true},
		{"a look-alike domain is not the zone", []string{"su", "uxs1", "sok", "ok", "name", "myxosting.net"}, false},
		{"the customer's own domain", []string{"su", "uxs1", "sok", "ok", "name", "shop.uz", "aliases", "www.shop.uz"}, false},
		{"its own free address, sent again on an edit", []string{"su", "uxs1", "sok", "ok", "elid", "xs5.xosting.net", "name", "xs5.xosting.net", "aliases", "www.xs5.xosting.net"}, false},
		{"opening the form is not saving it", []string{"su", "uxs1", "name", "xs9.xosting.net"}, false},
		{"the platform (an administrator) creates free addresses", []string{"sok", "ok", "name", "xs9.xosting.net", "owner", "uxs1"}, false},
	}
	for _, c := range cases {
		got := refused(edit(c.kv...))
		if c.refuse && !strings.HasPrefix(got, "value(name) ") {
			t.Errorf("%s: want refused as value(name), got %q", c.what, got)
		}
		if !c.refuse && got != "" {
			t.Errorf("%s: want passed through, got %q", c.what, got)
		}
	}
	if got := refused(edit("su", "uxs1", "sok", "ok", "name", "xs9.xosting.net")); !strings.Contains(got, "Use your own domain") {
		t.Errorf("the refusal says why: %q", got)
	}
}

func TestZoneDeleteGuard(t *testing.T) {
	srv, _ := setup(t)
	del := func(kv ...string) string {
		f := url.Values{"func": {"webdomain.delete"}}
		for i := 0; i+1 < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		d := apply(t, srv, f)
		var e struct {
			Type   string `json:"$type"`
			Object string `json:"$object"`
		}
		_ = json.Unmarshal(d["error"], &e)
		if e.Type == "" {
			return ""
		}
		return e.Type + "(" + e.Object + ")"
	}
	cases := []struct {
		what string
		kv   []string
		want string
	}{
		{"a customer deletes its free address", []string{"su", "uxs1", "elid", "xs5.xosting.net"}, "value(elid)"},
		{"  in capitals, with the root dot", []string{"su", "uxs1", "elid", "XS5.Xosting.NET."}, "value(elid)"},
		{"  among other sites (nothing is deleted)", []string{"su", "uxs1", "elid", "shop.uz, xs5.xosting.net"}, "value(elid)"},
		{"the customer's own domain", []string{"su", "uxs1", "elid", "shop.uz"}, ""},
		{"a look-alike domain is not the zone", []string{"su", "uxs1", "elid", "myxosting.net"}, ""},
		{"the platform (an administrator) deletes it", []string{"elid", "xs5.xosting.net"}, ""},
	}
	for _, c := range cases {
		if got := del(c.kv...); got != c.want {
			t.Errorf("%s: want %q, got %q", c.what, c.want, got)
		}
	}
}
