package ispfuncs

import (
	"context"
	"net/url"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func errText(d doc) string {
	var m struct {
		Msg struct {
			V string `json:"$"`
		} `json:"msg"`
	}
	_ = jsonUnmarshal(d.raw["error"], &m)
	return m.Msg.V
}

// what the hosting service sends for a new site (app/ispmanager.py create_site)
func hostingServiceSite(name, owner string) url.Values {
	return url.Values{"sok": {"ok"}, "name": {name}, "aliases": {"www." + name}, "owner": {owner},
		"email": {"webmaster@" + name}, "secure": {"on"}, "ssl_cert": {"selfsigned"}, "srv_gzip": {"on"},
		"gzip_level": {"5"}, "srv_cache": {"on"}, "expire_times": {"expire_times_d"}, "expire_period": {"7"},
		"php": {"on"}, "php_mode": {"php_mode_lsapi"}, "php_lsapi_version": {"7.4"}}
}

func TestCreateSiteAsTheHostingServiceDoes(t *testing.T) {
	e := newWriteEnv(t)
	d := e.call(t, admin(), "webdomain.edit", hostingServiceSite("new.uz", "custom"))
	if d.Error != nil {
		t.Fatal(errOf(d), errText(d))
	}
	if formValue(d, "elid") != "new.uz" || formValue(d, "docroot") != "/var/www/custom/data/www/new.uz" {
		t.Errorf("answer %v", d.raw)
	}
	sp, ok := e.agent.site("new.uz")
	if !ok {
		t.Fatal("not applied")
	}
	if sp.Account != "custom" || sp.Docroot != "www/new.uz" || len(sp.Aliases) != 1 || sp.Aliases[0] != "www.new.uz" ||
		sp.Backend.Kind != "php" || sp.Backend.Version != "74" || sp.Backend.Handler != "lsapi" ||
		sp.TLS == nil || sp.TLS.Cert != "new.uz" || sp.TLS.Chain || sp.HTTPSRedirect ||
		*sp.GzipLevel != 5 || sp.Expires != "7d" || len(sp.IPs) != 1 || !sp.Active {
		t.Errorf("spec %+v", sp)
	}
	if names := e.agent.certs["custom/new.uz"]; len(names) != 2 || names[1] != "www.new.uz" {
		t.Errorf("self-signed certificate names %v", names)
	}
	ctx := context.Background()
	st, err := e.st.Site(ctx, "new.uz")
	if err != nil || !st.Secure || st.SSLCert != "new.uz" || st.PHPVersion != "7.4" || st.Options["srv_cache"] != "on" {
		t.Errorf("record %+v %v", st, err)
	}
	certs, _ := e.st.Certificates(ctx, "custom")
	if len(certs) != 1 || certs[0].Kind != "ssl_selfsigned" || certs[0].Names != "new.uz www.new.uz" {
		t.Errorf("certificate record %+v", certs)
	}
	// the new site appears in the lists the clients read
	l := e.call(t, admin(), "webdomain", url.Values{"su": {"custom"}})
	if len(l.Elem) != 1 {
		t.Errorf("site list %d", len(l.Elem))
	}

	// the hosting service then turns on the HTTPS redirect (redirect_to_https)
	d = e.call(t, admin(), "webdomain.edit", url.Values{"su": {"custom"}, "elid": {"new.uz"}, "sok": {"ok"}, "redirect_http": {"on"}})
	if d.Error != nil || !e.mustSite(t, "new.uz").HTTPSRedirect {
		t.Fatal(errOf(d))
	}
}

func (e *writeEnv) mustSite(t *testing.T, name string) (sp struct {
	HTTPSRedirect, Active bool
	Version, Cert         string
}) {
	t.Helper()
	s, ok := e.agent.site(name)
	if !ok {
		t.Fatalf("%s not applied", name)
	}
	sp.HTTPSRedirect, sp.Active, sp.Version = s.HTTPSRedirect, s.Active, s.Backend.Version
	if s.TLS != nil {
		sp.Cert = s.TLS.Cert
	}
	return sp
}

// Error types and texts as the live panel answers them (docs/ISPMGR-COMPAT.md).
func TestCreateSiteErrors(t *testing.T) {
	e := newWriteEnv(t)
	if d := e.call(t, admin(), "webdomain.edit", hostingServiceSite("new.uz", "custom")); d.Error != nil {
		t.Fatal(errOf(d))
	}
	plain := func(name, owner string) url.Values {
		v := hostingServiceSite(name, owner)
		v.Del("secure")
		v.Del("ssl_cert")
		return v
	}
	for _, tc := range []struct {
		name string
		form url.Values
		want string
		msg  string
	}{
		{"repeat of an HTTPS create: the certificate is checked first", hostingServiceSite("new.uz", "custom"),
			"value/ssl_cert", "The 'SSL certificate ' field has invalid value. "},
		{"name taken", plain("new.uz", "custom"), "exists/name", "Name with 'new.uz' already exists"},
		{"name taken by another account", plain("a.uz", "custom"), "exists/name", "Name with 'a.uz' already exists"},
		{"name is another site's alias", plain("www.new.uz", "custom"), "exists/name", "Name with 'www.new.uz' already exists"},
		{"alias taken", func() url.Values { v := plain("x.uz", "custom"); v.Set("aliases", "www.new.uz"); return v }(),
			"exists/aliases", "Aliases  with 'www.new.uz' already exists"},
		{"invalid name", plain("bad_name!.uz", "custom"), "value/name",
			"The 'Name' field has invalid value. Invalid domain name  'bad_name!.uz'. Enter a second-level domain or higher. It must contain no more than 63 characters on each level and be no more than 255 characters long"},
		{"single label", plain("localhost", "custom"), "value/name", ""},
		{"unknown owner", plain("y.uz", "nosuchuser9"), "value/owner", "The 'Owner' field has invalid value. "},
		{"no owner", func() url.Values { v := plain("y.uz", ""); v.Del("owner"); return v }(), "value/owner", ""},
		{"reseller as owner", plain("y.uz", "res1"), "value/owner", ""},
		{"unknown certificate", func() url.Values {
			v := plain("y.uz", "custom")
			v.Set("secure", "on")
			v.Set("ssl_cert", "nope")
			return v
		}(),
			"value/ssl_cert", "The 'SSL certificate ' field has invalid value. "},
		{"unknown PHP", func() url.Values { v := plain("y.uz", "custom"); v.Set("php_lsapi_version", "5.2"); return v }(), "value/php_lsapi_version", ""},
		{"document root outside", func() url.Values { v := plain("y.uz", "custom"); v.Set("home", "../../etc"); return v }(), "value/home", ""},
		{"bad option", func() url.Values { v := plain("y.uz", "custom"); v.Set("gzip_level", "11"); return v }(), "value/gzip_level", ""},
		{"site limit", plain("y.uz", "uxs1"), "limit/limit_webdomains",
			"You have exceeded the limit for user uxs1 on the maximum number of websites. (limit: 1)"},
	} {
		d := e.call(t, admin(), "webdomain.edit", tc.form)
		if errOf(d) != tc.want {
			t.Errorf("%s: got %s (%s) want %s", tc.name, errOf(d), errText(d), tc.want)
			continue
		}
		if tc.msg != "" && errText(d) != tc.msg {
			t.Errorf("%s: message %q\n want %q", tc.name, errText(d), tc.msg)
		}
	}
	if n := e.agent.callCount("web.apply"); n != 1 {
		t.Errorf("refused requests reached the node: %d applies", n)
	}
}

func TestCreateSiteAsTheAccountAndIDN(t *testing.T) {
	e := newWriteEnv(t)
	// the mobile panel: su=<account>, home relative to the data directory, newest PHP by default
	d := e.call(t, "custom:custom pw", "webdomain.edit", url.Values{"sok": {"ok"}, "name": {"Сайт.UZ"},
		"home": {"www/site"}, "php": {"on"}})
	if d.Error != nil {
		t.Fatal(errOf(d), errText(d))
	}
	st, err := e.st.Site(context.Background(), "xn--80aswg.uz")
	if err != nil || st.NameIDN != "сайт.uz" || st.Docroot != "/var/www/custom/data/www/site" || st.PHPVersion != "8.4" ||
		len(st.Aliases) != 1 || st.Aliases[0] != "www.xn--80aswg.uz" || st.Secure || st.Email != "webmaster@xn--80aswg.uz" {
		t.Fatalf("%+v %v", st, err)
	}
	// an account cannot place a site in another account
	d = e.call(t, "custom:custom pw", "webdomain.edit", url.Values{"sok": {"ok"}, "name": {"z.uz"}, "owner": {"uxs1"}})
	if d.Error != nil {
		t.Fatal(errOf(d))
	}
	if st, _ := e.st.Site(context.Background(), "z.uz"); st.Account != "custom" {
		t.Errorf("owner field honoured for an account: %s", st.Account)
	}
}

func TestCreateFailureOnTheNodeLeavesNoSite(t *testing.T) {
	e := newWriteEnv(t)
	e.agent.failNext = "web.apply:failed"
	d := e.call(t, admin(), "webdomain.edit", hostingServiceSite("new.uz", "custom"))
	if errOf(d) == "" {
		t.Fatal("no error")
	}
	if _, err := e.st.Site(context.Background(), "new.uz"); err != store.ErrNotFound {
		t.Fatal("record left behind", err)
	}
	// the retry finds the self-signed certificate made the first time and keeps it
	d = e.call(t, admin(), "webdomain.edit", hostingServiceSite("new.uz", "custom"))
	if errOf(d) != "value/ssl_cert" {
		t.Logf("retry: %s", errOf(d))
	}
	v := hostingServiceSite("new.uz", "custom")
	v.Set("ssl_cert", "new.uz")
	if d := e.call(t, admin(), "webdomain.edit", v); d.Error != nil {
		t.Fatal(errOf(d), errText(d))
	}
}

func TestUpdateSite(t *testing.T) {
	e := newWriteEnv(t)
	su := func(kv ...string) url.Values {
		v := url.Values{"su": {"uxs1"}, "sok": {"ok"}, "elid": {"a.uz"}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	if d := e.call(t, admin(), "webdomain.edit", su("redirect_http", "on", "php_lsapi_version", "8.4")); d.Error != nil {
		t.Fatal(errOf(d), errText(d))
	}
	sp := e.mustSite(t, "a.uz")
	if !sp.HTTPSRedirect || sp.Version != "84" || sp.Cert != "a.uz_le2" {
		t.Errorf("%+v", sp)
	}
	st, _ := e.st.Site(context.Background(), "a.uz")
	if st.PHPVersion != "8.4" || !st.RedirectHTTP || st.Options["id"] != "10" {
		t.Errorf("fields not sent must keep their values: %+v", st)
	}
	// without TLS the redirect is ignored, as in the panel
	if d := e.call(t, admin(), "webdomain.edit", su("elid", "c.uz", "redirect_http", "on")); d.Error != nil {
		t.Fatal(errOf(d))
	}
	if st, _ := e.st.Site(context.Background(), "c.uz"); st.RedirectHTTP {
		t.Error("redirect without TLS")
	}
	// the certificate the hosting service puts on after issuing
	if d := e.call(t, admin(), "webdomain.edit", su("elid", "c.uz", "secure", "on", "ssl_cert", "c.uz")); d.Error != nil {
		t.Fatal(errOf(d))
	}
	if e.mustSite(t, "c.uz").Cert != "c.uz" {
		t.Error("certificate not used")
	}
	for _, tc := range []struct {
		form url.Values
		want string
	}{
		{su("ssl_cert", "nope"), "value/ssl_cert"},
		{su("php_lsapi_version", "5.2"), "value/php_lsapi_version"},
		{su("elid", "nosuch.uz", "hsts", "on"), "value/elid"},
		{su("aliases", "www.a.uz b.uz"), "exists/aliases"},
		{url.Values{"su": {"custom"}, "sok": {"ok"}, "elid": {"a.uz"}, "hsts": {"on"}}, "value/elid"}, // not theirs
	} {
		if d := e.call(t, admin(), "webdomain.edit", tc.form); errOf(d) != tc.want {
			t.Errorf("%v: %s want %s", tc.form, errOf(d), tc.want)
		}
	}
	// a change the node refuses is taken back
	e.agent.failNext = "web.apply:failed"
	if d := e.call(t, admin(), "webdomain.edit", su("hsts", "on")); errOf(d) == "" {
		t.Fatal("no error")
	}
	if st, _ := e.st.Site(context.Background(), "a.uz"); st.Options["hsts"] == "on" {
		t.Error("record kept a change the node refused")
	}
}

func TestSuspendResumeDeleteSites(t *testing.T) {
	e := newWriteEnv(t)
	act := func(fn, elid string) doc {
		return e.call(t, admin(), fn, url.Values{"su": {"uxs1"}, "elid": {elid}})
	}
	if d := act("webdomain.suspend", "a.uz"); d.Error != nil {
		t.Fatal(errOf(d))
	}
	if e.mustSite(t, "a.uz").Active {
		t.Error("still active on the node")
	}
	if d := act("webdomain.suspend", "a.uz"); d.Error != nil {
		t.Error("repeated suspend:", errOf(d))
	}
	if d := act("webdomain.suspend", "nosuch.example"); errOf(d) != "missed/elid" || errText(d) != " with  'nosuch.example' does not exist " {
		t.Errorf("%s %q", errOf(d), errText(d))
	}
	if d := e.call(t, admin(), "webdomain.suspend", url.Values{"su": {"custom"}, "elid": {"a.uz"}}); errOf(d) != "missed/elid" {
		t.Error("suspended another account's site")
	}
	if d := act("webdomain.resume", "a.uz"); d.Error != nil || !e.mustSite(t, "a.uz").Active {
		t.Fatal(errOf(d))
	}
	if st, _ := e.st.Site(context.Background(), "a.uz"); !st.Active {
		t.Error("record not resumed")
	}

	if d := act("webdomain.delete", "c.uz"); d.Error != nil {
		t.Fatal(errOf(d))
	}
	if _, ok := e.agent.site("c.uz"); ok || e.agent.callCount("web.remove") != 1 {
		t.Error("configuration not removed")
	}
	if _, err := e.st.Site(context.Background(), "c.uz"); err != store.ErrNotFound {
		t.Error("record kept")
	}
	if certs, _ := e.st.Certificates(context.Background(), "uxs1"); len(certs) != 4 {
		t.Errorf("certificates must stay: %d", len(certs))
	}
	if d := act("webdomain.delete", "nosuch.example"); d.Error != nil {
		t.Error("deleting an unknown site is ok in the panel:", errOf(d))
	}
	if d := e.call(t, admin(), "webdomain.delete", url.Values{"su": {"custom"}, "elid": {"a.uz"}}); d.Error != nil {
		t.Error(errOf(d))
	}
	if _, err := e.st.Site(context.Background(), "a.uz"); err != nil {
		t.Error("another account deleted the site")
	}
}

func TestSiteWritesNeedTheAgent(t *testing.T) {
	srv := newServer(t)
	d := call(t, srv, admin(), "webdomain.edit", hostingServiceSite("new.uz", "custom"))
	if errOf(d) != "error/agent" {
		t.Fatal(errOf(d))
	}
}

// The limit allows exactly limit_webdomains sites: the last one fits, the next does not.
func TestSiteLimitBoundary(t *testing.T) {
	e := newWriteEnv(t)
	_, _ = e.st.UpdateAccount(context.Background(), "custom", func(a *store.Account) error {
		a.Limits["limit_webdomains"] = "2"
		return nil
	})
	for i, name := range []string{"one.uz", "two.uz", "three.uz"} {
		v := url.Values{"sok": {"ok"}, "name": {name}, "owner": {"custom"}}
		d := e.call(t, admin(), "webdomain.edit", v)
		if got, want := errOf(d), map[bool]string{true: "", false: "limit/limit_webdomains"}[i < 2]; got != want {
			t.Errorf("%s: %q want %q", name, got, want)
		}
	}
	// "unlimited" (empty) and absent limits never refuse
	_, _ = e.st.UpdateAccount(context.Background(), "custom", func(a *store.Account) error {
		a.Limits["limit_webdomains"] = ""
		return nil
	})
	if d := e.call(t, admin(), "webdomain.edit", url.Values{"sok": {"ok"}, "name": {"four.uz"}, "owner": {"custom"}}); d.Error != nil {
		t.Error(errOf(d))
	}
}
