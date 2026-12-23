package ispfuncs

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

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

const staffPW = "staff password 123"

type fakePasswords map[string]string

func (f fakePasswords) Verify(_ context.Context, account, password string) bool {
	pw, ok := f[account]
	return ok && pw == password
}

func snapshot() *store.Snapshot {
	return &store.Snapshot{
		Presets: []store.Preset{
			{Name: "nano", Level: 16, Limits: store.Limits{"limit_quota": "2048"}},
			{Name: "empty", Level: 16, Limits: store.Limits{}},
		},
		Accounts: []store.Account{
			{Name: "uxs1", Level: 16, Preset: "nano", UID: 1001, Active: true, Home: "/var/www/uxs1/data",
				QuotaUsedMB: 3.9, Limits: store.Limits{"limit_quota": "2048", "limit_webdomains": "1",
					"limit_cl_cpu": "50", "limit_phpcomposer": "on", "limit_db": ""}},
			{Name: "uxs2", Level: 16, Owner: "res1", Preset: "nano", UID: 1002, Active: false, Home: "/var/www/uxs2/data",
				Limits: store.Limits{}},
			{Name: "custom", Level: 16, Preset: "#custom", UID: 1003, Active: true, Limits: store.Limits{}},
			{Name: "res1", Level: 24, Active: true, Limits: store.Limits{}},
		},
		Sites: []store.Site{
			{Name: "a.uz", Account: "uxs1", Docroot: "/var/www/uxs1/data/www/a.uz", IPAddr: "203.0.113.7",
				PHP: true, PHPMode: "php_mode_lsapi", PHPVersion: "7.4", Secure: true, SSLCert: "a.uz_le2",
				Active: true, Options: map[string]string{"id": "10"}},
			{Name: "b.uz", Account: "uxs1", Docroot: "/var/www/uxs1/data/www/b.uz", Secure: true, SSLCert: "b.uz_le1",
				Active: false, Options: map[string]string{}},
			{Name: "c.uz", Account: "uxs1", Docroot: "/var/www/uxs1/data/www/c.uz", Active: true, Options: map[string]string{}},
		},
		Certificates: []store.Certificate{
			{Account: "uxs1", Name: "a.uz_le1", Kind: "ssl_selfsigned", Names: "a.uz", NotAfter: "2026-01-01", LetsEncrypt: true, LEState: "failed"},
			{Account: "uxs1", Name: "a.uz_le2", Kind: "ssl_existing", Names: "a.uz www.a.uz", NotAfter: "2027-03-01", LetsEncrypt: true, LEState: "issued"},
			{Account: "uxs1", Name: "b.uz_le1", Kind: "ssl_selfsigned", Names: "b.uz", NotAfter: "2026-01-01", LetsEncrypt: true, LEState: "failed"},
			{Account: "uxs1", Name: "c.uz", Kind: "ssl_selfsigned", Names: "c.uz", NotAfter: "2036-01-01"},
		},
		Databases:  []store.Database{{Server: "MySQL", Name: "uxs1_wp", Account: "uxs1"}},
		DNSDomains: []store.DNSDomain{{Name: "a.uz", Account: "uxs1", DType: "master"}},
	}
}

func newServer(t *testing.T) *ispmgr.Server {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.ReplaceSnapshot(ctx, snapshot()); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStaff(ctx, "billing", ispmgr.LevelAdmin, staffPW); err != nil {
		t.Fatal(err)
	}
	srv := ispmgr.NewServer(&Auth{Store: st, Accounts: fakePasswords{"uxs1": "u1 secret", "uxs2": "u2 secret", "res1": "r secret"}},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	php := NewPHPInventory(PHP{Short: "7.4", Full: "7.4.33", Flavor: "alt", Binary: "/opt/alt/php74/usr/bin/php"})
	(&Funcs{Store: st, PHP: php}).Register(srv)
	return srv
}

type doc struct {
	Elem  []map[string]json.RawMessage `json:"elem"`
	Error *struct {
		Type   string `json:"$type"`
		Object string `json:"$object"`
	} `json:"error"`
	raw map[string]json.RawMessage
}

func call(t *testing.T, srv *ispmgr.Server, authinfo, fn string, extra url.Values) doc {
	t.Helper()
	form := url.Values{"func": {fn}, "out": {"json"}, "authinfo": {authinfo}}
	for k, v := range extra {
		form[k] = v
	}
	r := httptest.NewRequest(http.MethodPost, "/ispmgr", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, r)
	var env struct {
		Doc json.RawMessage `json:"doc"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	var d doc
	_ = json.Unmarshal(env.Doc, &d)
	_ = json.Unmarshal(env.Doc, &d.raw)
	return d
}

func admin() string { return "billing:" + staffPW }

// field returns ("value", true), ("", true) for {}, ("", false) when absent; orig separately.
func field(row map[string]json.RawMessage, k string) (string, string, bool) {
	raw, ok := row[k]
	if !ok {
		return "", "", false
	}
	var v struct {
		V string `json:"$"`
		O string `json:"$orig"`
	}
	_ = json.Unmarshal(raw, &v)
	return v.V, v.O, true
}

func byName(rows []map[string]json.RawMessage, key string) map[string]map[string]json.RawMessage {
	out := map[string]map[string]json.RawMessage{}
	for _, r := range rows {
		v, _, _ := field(r, key)
		out[v] = r
	}
	return out
}

func TestUserList(t *testing.T) {
	d := call(t, newServer(t), admin(), "user", nil)
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	rows := byName(d.Elem, "name")
	if len(rows) != 3 { // res1 is a reseller: listed, admins are not
		if _, ok := rows["res1"]; !ok || len(rows) != 4 {
			t.Fatalf("rows %v", len(rows))
		}
	}
	u1 := rows["uxs1"]
	if v, o, _ := field(u1, "owner"); v != "Administrators" || o != "owner*admins" {
		t.Errorf("provider owner = %q/%q", v, o)
	}
	if v, _, _ := field(u1, "active"); v != "on" {
		t.Errorf("active %q", v)
	}
	if v, _, _ := field(u1, "quota_total"); v != "2048" {
		t.Errorf("quota_total %q", v)
	}
	if v, _, _ := field(u1, "quota_used"); v != "3" { // floor of 3.9 MB
		t.Errorf("quota_used %q", v)
	}
	if _, _, ok := field(u1, "limit_php"); !ok {
		t.Error("limit_php must always be sent (empty)")
	}
	if _, _, ok := field(u1, "limit_phpcomposer"); ok {
		t.Error("limit_phpcomposer is not a column of the list")
	}
	if _, _, ok := field(u1, "limit_quota"); ok {
		t.Error("limit_quota travels as quota_total")
	}
	if v, _, ok := field(u1, "limit_db"); !ok || v != "" {
		t.Errorf("present-but-empty limit must be sent empty, got %q %v", v, ok)
	}
	if v, _, _ := field(rows["uxs2"], "owner"); v != "res1" {
		t.Errorf("reseller client owner %q", v)
	}
	if v, _, _ := field(rows["uxs2"], "active"); v != "off" {
		t.Errorf("suspended account active=%q", v)
	}
	if v, _, _ := field(rows["uxs2"], "quota_total"); v != "2048" { // from its preset
		t.Errorf("preset quota %q", v)
	}
	c := rows["custom"]
	if v, o, _ := field(c, "preset"); v != "without template" || o != "#custom" {
		t.Errorf("custom preset %q/%q", v, o)
	}
	if _, _, ok := field(c, "quota_total"); ok {
		t.Error("an account without any disk size has no quota columns")
	}
}

func TestUserListVisibility(t *testing.T) {
	srv := newServer(t)
	d := call(t, srv, "res1:r secret", "user", nil)
	if d.Error != nil || len(d.Elem) != 1 {
		t.Fatalf("reseller sees %d rows (%+v)", len(d.Elem), d.Error)
	}
	if v, _, _ := field(d.Elem[0], "name"); v != "uxs2" {
		t.Fatalf("reseller sees %q", v)
	}
	if d := call(t, srv, "uxs1:u1 secret", "user", nil); d.Error == nil || d.Error.Type != "access" {
		t.Fatalf("a hosting account listed accounts: %+v", d.Error)
	}
}

func TestAccountLogin(t *testing.T) {
	srv := newServer(t)
	if d := call(t, srv, "uxs1:wrong", "webdomain", nil); d.Error == nil || d.Error.Type != "auth" {
		t.Errorf("wrong password: %+v", d.Error)
	}
	// suspended accounts cannot sign in
	if d := call(t, srv, "uxs2:u2 secret", "webdomain", nil); d.Error == nil || d.Error.Type != "auth" {
		t.Errorf("suspended account signed in: %+v", d.Error)
	}
	if d := call(t, srv, "uxs1:u1 secret", "webdomain", nil); d.Error != nil || len(d.Elem) != 3 {
		t.Errorf("own sites: %+v %d", d.Error, len(d.Elem))
	}
}

func TestWebdomainAdminAndAccountViews(t *testing.T) {
	srv := newServer(t)
	adm := byName(call(t, srv, admin(), "webdomain", nil).Elem, "name")
	su := byName(call(t, srv, admin(), "webdomain", url.Values{"su": {"uxs1"}}).Elem, "name")

	a := adm["a.uz"]
	if v, _, _ := field(a, "owner"); v != "uxs1" {
		t.Errorf("admin view owner %q", v)
	}
	if v, _, _ := field(a, "docroot"); v != "/var/www/uxs1/data/www/a.uz" {
		t.Errorf("admin docroot %q", v)
	}
	if _, _, ok := field(su["a.uz"], "owner"); ok {
		t.Error("account view must not carry owner")
	}
	if _, _, ok := field(su["a.uz"], "git"); ok {
		t.Error("account view must not carry git")
	}
	if v, _, _ := field(su["a.uz"], "docroot"); v != "/www/a.uz" {
		t.Errorf("account docroot %q", v)
	}
	for k, want := range map[string]string{
		"php": "Path to PHP: /opt/alt/php74/usr/bin/php.", "php_version": "7.4.33 (alt)",
		"handler": "PHP LSAPI 7.4.33 (alt)", "php_mode": "php_mode_lsapi", "id": "10", "secure": "on",
		"ssl_issued_success": "a.uz_le2 is valid until 2027-03-01",
	} {
		if v, _, _ := field(su["a.uz"], k); v != want {
			t.Errorf("a.uz %s = %q want %q", k, v, want)
		}
	}
	// a.uz failed once, then succeeded: no error
	if _, _, ok := field(su["a.uz"], "ssl_status_le_issued_error"); ok {
		t.Error("an old failure followed by a success is not an error")
	}
	// b.uz: newest order failed, and it is the certificate in use
	if v, _, _ := field(su["b.uz"], "ssl_status_le_issued_error"); v != "b.uz_le1" {
		t.Errorf("b.uz error %q", v)
	}
	if _, _, ok := field(su["b.uz"], "ssl_issued_success"); ok {
		t.Error("a failed order is not 'valid until'")
	}
	if v, _, _ := field(su["b.uz"], "active"); v != "off" {
		t.Errorf("suspended site active %q", v)
	}
	// c.uz: HTTPS off
	if _, _, ok := field(su["c.uz"], "ssl_not_used"); !ok {
		t.Error("ssl_not_used missing")
	}
	if _, _, ok := field(su["c.uz"], "php"); ok {
		t.Error("PHP fields for a site without PHP")
	}
}

func TestSslcertFlags(t *testing.T) {
	rows := byName(call(t, newServer(t), admin(), "sslcert", url.Values{"su": {"uxs1"}}).Elem, "key")
	if v, o, _ := field(rows["a.uz_le2"], "type"); o != "ssl_existing" || v != "Existing " {
		t.Errorf("issued type %q/%q", v, o)
	}
	for k, want := range map[string]string{"active": "on", "is_letsencrypt": "on", "letsencrypt": "on", "webdomains": "a.uz"} {
		if v, _, _ := field(rows["a.uz_le2"], k); v != want {
			t.Errorf("a.uz_le2 %s = %q", k, v)
		}
	}
	if v, _, _ := field(rows["a.uz_le1"], "letsencrypt_failed"); v != "on" {
		t.Errorf("failed flag %q", v)
	}
	if v, _, _ := field(rows["a.uz_le1"], "active"); v != "off" {
		t.Errorf("unused cert active %q", v)
	}
	if v, _, _ := field(rows["c.uz"], "cert_type"); v != "ssl_selfsigned" {
		t.Errorf("self-signed cert_type %q", v)
	}
	if _, _, ok := field(rows["a.uz_le1"], "cert_type"); ok {
		t.Error("cert_type is only for plain self-signed certificates")
	}
}

func TestUserstat(t *testing.T) {
	d := call(t, newServer(t), admin(), "userstat", url.Values{"su": {"uxs1"}})
	rows := map[string]map[string]json.RawMessage{}
	for _, r := range d.Elem {
		v, o, _ := field(r, "name")
		if o == "" {
			o = v
		}
		rows[o] = r
	}
	if len(rows) != len(usageRows) {
		t.Fatalf("%d rows", len(rows))
	}
	if v, o, _ := field(rows["limit_quota"], "name"); v != "Disk" || o != "limit_quota" {
		t.Errorf("disk label %q/%q", v, o)
	}
	if _, o, _ := field(rows["limit_cl_cpu"], "name"); o != "" {
		t.Error("an untranslated row has no $orig")
	}
	if v, _, _ := field(rows["limit_quota"], "usages_used"); v != "3" {
		t.Errorf("disk used %q", v)
	}
	if v, _, _ := field(rows["limit_webdomains"], "usages_used"); v != "3" {
		t.Errorf("sites used %q", v)
	}
	if v, _, _ := field(rows["limit_webdomains"], "usages_total"); v != "1" {
		t.Errorf("sites total %q", v)
	}
	if v, _, _ := field(rows["limit_traff"], "usages_total"); v != "0" {
		t.Errorf("unlimited must be 0, got %q", v)
	}
	if v, o, _ := field(rows["limit_quota"], "units"); v != "MiB" || o != "mib" {
		t.Errorf("units %q/%q", v, o)
	}
}

func TestPresetEdit(t *testing.T) {
	srv := newServer(t)
	d := call(t, srv, admin(), "preset.edit", url.Values{"elid": {"nano"}})
	var lq struct {
		V string `json:"$"`
	}
	_ = json.Unmarshal(d.raw["limit_quota"], &lq)
	if d.Error != nil || lq.V != "2048" {
		t.Fatalf("%+v %q", d.Error, lq.V)
	}
	if d := call(t, srv, admin(), "preset.edit", url.Values{"elid": {"ghost"}}); d.Error == nil || d.Error.Type != "value" || d.Error.Object != "elid" {
		t.Fatalf("unknown preset: %+v", d.Error)
	}
	if d := call(t, srv, "uxs1:u1 secret", "preset.edit", url.Values{"elid": {"nano"}}); d.Error == nil || d.Error.Type != "access" {
		t.Fatalf("account read a preset: %+v", d.Error)
	}
}

func TestDomainAndDB(t *testing.T) {
	srv := newServer(t)
	z := call(t, srv, admin(), "domain", url.Values{"su": {"uxs1"}}).Elem
	if v, _, _ := field(z[0], "dtype"); len(z) != 1 || v != "master" {
		t.Fatalf("zones %v", z)
	}
	db := call(t, srv, admin(), "db", url.Values{"su": {"uxs1"}}).Elem
	if v, _, _ := field(db[0], "pair"); v != "uxs1_wp->MySQL" {
		t.Fatalf("pair %q", v)
	}
	// the administrator, without su, sees every account's databases with their owner
	all := call(t, srv, admin(), "db", url.Values{}).Elem
	found := false
	for _, e := range all {
		n, _, _ := field(e, "name")
		o, _, _ := field(e, "owner")
		sv, _, _ := field(e, "server")
		found = found || (n == "uxs1_wp" && o == "uxs1" && sv == "MySQL")
	}
	if !found {
		t.Fatalf("admin db list %v", all)
	}
	// an account still sees only its own
	if mine := call(t, srv, admin(), "db", url.Values{"su": {"uxs1"}}).Elem; len(mine) != len(db) {
		t.Fatalf("own list %d vs %d", len(mine), len(db))
	}
}

func TestVersionOrder(t *testing.T) {
	inv := NewPHPInventory(PHP{Short: "8.10"}, PHP{Short: "5.6"}, PHP{Short: "8.2"})
	var got []string
	for _, p := range inv.List() {
		got = append(got, p.Short)
	}
	if strings.Join(got, ",") != "5.6,8.2,8.10" {
		t.Fatalf("order %v", got)
	}
}

func slistKeys(t *testing.T, d doc, name string) []string {
	t.Helper()
	var lists []struct {
		Name string `json:"$name"`
		Val  []struct {
			Key string `json:"$key"`
		} `json:"val"`
	}
	_ = json.Unmarshal(d.raw["slist"], &lists)
	for _, l := range lists {
		if l.Name == name {
			var out []string
			for _, v := range l.Val {
				out = append(out, v.Key)
			}
			return out
		}
	}
	return nil
}

func formValue(d doc, k string) string {
	var v struct {
		V string `json:"$"`
	}
	_ = json.Unmarshal(d.raw[k], &v)
	return v.V
}

func TestWebdomainEditForm(t *testing.T) {
	srv := newServer(t)
	d := call(t, srv, admin(), "webdomain.edit", url.Values{"su": {"uxs1"}, "elid": {"a.uz"}})
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	for k, want := range map[string]string{
		"name": "a.uz", "docroot": "/www/a.uz", "secure": "on", "ssl_cert": "a.uz_le2", "php_mode": "php_mode_lsapi",
		"php_lsapi_version": "7.4", "redirect_www": "off_www", "gzip_level": "1", "expire_times": "expire_times_s",
		"owner": "uxs1", "id": "10",
	} {
		if got := formValue(d, k); got != want {
			t.Errorf("%s = %q want %q", k, got, want)
		}
	}
	// the certificates covering a.uz (failed orders included), a new self-signed one, none, a new order
	if got := strings.Join(slistKeys(t, d, "ssl_cert"), ","); got != "a.uz_le1,a.uz_le2,selfsigned,ssl_not_used,letsencrypt" {
		t.Errorf("ssl_cert choices %s", got)
	}
	if got := strings.Join(slistKeys(t, d, "php_lsapi_version"), ","); got != "7.4" {
		t.Errorf("php choices %s", got)
	}
	// c.uz has a certificate with its own name: no new self-signed; HTTPS off -> "selfsigned" shown
	c := call(t, srv, admin(), "webdomain.edit", url.Values{"su": {"uxs1"}, "elid": {"c.uz"}})
	if got := strings.Join(slistKeys(t, c, "ssl_cert"), ","); got != "c.uz,ssl_not_used,letsencrypt" {
		t.Errorf("c.uz choices %s", got)
	}
	if formValue(c, "ssl_cert") != "selfsigned" || formValue(c, "secure") != "off" {
		t.Errorf("c.uz ssl %q/%q", formValue(c, "ssl_cert"), formValue(c, "secure"))
	}
}

func TestWebdomainEditAliasesHideTheSiteItself(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	sn := snapshot()
	sn.Sites[0].Aliases = []string{"a.uz", "www.a.uz"}
	if err := st.ReplaceSnapshot(ctx, sn); err != nil {
		t.Fatal(err)
	}
	_ = st.SetStaff(ctx, "billing", ispmgr.LevelAdmin, staffPW)
	srv := ispmgr.NewServer(&Auth{Store: st}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	(&Funcs{Store: st, PHP: NewPHPInventory()}).Register(srv)
	d := call(t, srv, admin(), "webdomain.edit", url.Values{"su": {"uxs1"}, "elid": {"a.uz"}})
	if got := formValue(d, "aliases"); got != "www.a.uz" {
		t.Fatalf("aliases %q", got)
	}
}

func TestWebdomainEditErrors(t *testing.T) {
	srv := newServer(t)
	for _, tc := range []struct{ auth, su, elid string }{
		{admin(), "uxs1", "ghost.uz"},     // no such site
		{"uxs2:u2 secret", "", "a.uz"},    // suspended account
		{"res1:r secret", "uxs2", "a.uz"}, // another account's site
	} {
		form := url.Values{"elid": {tc.elid}}
		if tc.su != "" {
			form.Set("su", tc.su)
		}
		d := call(t, srv, tc.auth, "webdomain.edit", form)
		if d.Error == nil {
			t.Errorf("%s/%s opened %s", tc.auth[:4], tc.su, tc.elid)
		}
	}
	d := call(t, srv, admin(), "webdomain.edit", url.Values{"su": {"uxs1"}, "elid": {"ghost.uz"}})
	if d.Error.Type != "value" || d.Error.Object != "elid" {
		t.Errorf("unknown site: %+v", d.Error)
	}
	if d := call(t, srv, admin(), "webdomain.edit", url.Values{"su": {"uxs1"}, "elid": {"a.uz"}, "sok": {"ok"}}); d.Error == nil {
		t.Error("saving a site is not implemented yet and must say so")
	}
}

func TestNewSiteForm(t *testing.T) {
	d := call(t, newServer(t), admin(), "webdomain.edit", url.Values{"su": {"uxs1"}})
	if d.Error != nil || formValue(d, "owner") != "uxs1" || formValue(d, "php_lsapi_version") != "7.4" {
		t.Fatalf("%+v owner=%q", d.Error, formValue(d, "owner"))
	}
}

func TestPresetSaveAndDelete(t *testing.T) {
	srv := newServer(t)
	get := func(name, key string) string {
		v, _, _ := field(call(t, srv, admin(), "preset.edit", url.Values{"elid": {name}}).raw, key)
		return v
	}
	errOf := func(d doc) string {
		if d.Error == nil {
			return ""
		}
		return d.Error.Type + "/" + d.Error.Object
	}
	// a new preset
	if d := call(t, srv, admin(), "preset.edit", url.Values{"sok": {"ok"}, "name": {"mini"}, "limit_quota": {"1024"},
		"limit_webdomains": {"3"}, "limit_shell": {"off"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if get("mini", "limit_quota") != "1024" || get("mini", "limit_shell") != "off" {
		t.Fatalf("saved: %q %q", get("mini", "limit_quota"), get("mini", "limit_shell"))
	}
	if d := call(t, srv, admin(), "preset.edit", url.Values{"sok": {"ok"}, "name": {"mini"}}); errOf(d) != "exists/preset" {
		t.Errorf("twice: %s", errOf(d))
	}
	if d := call(t, srv, admin(), "preset.edit", url.Values{"sok": {"ok"}, "name": {"bad name"}}); errOf(d) != "value/name" {
		t.Errorf("name: %s", errOf(d))
	}
	if d := call(t, srv, admin(), "preset.edit", url.Values{"sok": {"ok"}, "name": {"r2"}, "level": {"30"}}); errOf(d) != "value/level" {
		t.Errorf("level: %s", errOf(d))
	}
	// a change: one limit changed, one cleared (unlimited), the rest kept
	if d := call(t, srv, admin(), "preset.edit", url.Values{"sok": {"ok"}, "elid": {"mini"}, "limit_quota": {"4096"},
		"limit_webdomains": {""}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if get("mini", "limit_quota") != "4096" || get("mini", "limit_webdomains") != "" || get("mini", "limit_shell") != "off" {
		t.Errorf("changed: %q %q %q", get("mini", "limit_quota"), get("mini", "limit_webdomains"), get("mini", "limit_shell"))
	}
	for k, v := range map[string]string{"limit_quota": "-1", "limit_shell": "yes", "limit_BAD": "1", "limit_cl_cpu": "1.5"} {
		if d := call(t, srv, admin(), "preset.edit", url.Values{"sok": {"ok"}, "elid": {"mini"}, k: {v}}); errOf(d) != "value/"+k {
			t.Errorf("%s=%s: %s", k, v, errOf(d))
		}
	}
	if d := call(t, srv, admin(), "preset.edit", url.Values{"sok": {"ok"}, "elid": {"ghost"}}); errOf(d) != "value/elid" {
		t.Errorf("unknown: %s", errOf(d))
	}
	if d := call(t, srv, "uxs1:u1 secret", "preset.edit", url.Values{"sok": {"ok"}, "name": {"mine"}}); errOf(d) != "access/preset" {
		t.Errorf("account: %s", errOf(d))
	}
	// deleting: refused while accounts use it
	if d := call(t, srv, admin(), "preset.delete", url.Values{"elid": {"nano"}}); errOf(d) != "value/elid" {
		t.Errorf("in use: %s", errOf(d))
	}
	if d := call(t, srv, admin(), "preset.delete", url.Values{"elid": {"mini"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := call(t, srv, admin(), "preset.delete", url.Values{"elid": {"mini"}}); errOf(d) != "value/elid" {
		t.Errorf("gone: %s", errOf(d))
	}
}

// A site the previous panel runs on the system's own PHP through PHP-FPM ("native"): listed
// as the live panel lists it, and the system's PHP is not offered as a version for sites.
func TestNativePHPSite(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	sn := snapshot()
	sn.Sites = append(sn.Sites, store.Site{Name: "fpm.uz", Account: "uxs1", Docroot: "/var/www/uxs1/data/www/fpm.uz",
		PHP: true, PHPMode: "php_mode_fcgi_nginxfpm", PHPVersion: "native", Active: true, Options: map[string]string{}})
	if err := st.ReplaceSnapshot(ctx, sn); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStaff(ctx, "billing", ispmgr.LevelAdmin, staffPW); err != nil {
		t.Fatal(err)
	}
	srv := ispmgr.NewServer(&Auth{Store: st}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	php := NewPHPInventory(PHP{Short: "7.4", Full: "7.4.33", Flavor: "alt", Binary: "/opt/alt/php74/usr/bin/php"},
		PHP{Short: "8.0", Full: "8.0.30", Flavor: "native", Binary: "/usr/bin/php"})
	(&Funcs{Store: st, PHP: php}).Register(srv)

	rows := byName(call(t, srv, admin(), "webdomain", url.Values{"su": {"uxs1"}}).Elem, "name")
	for k, want := range map[string]string{
		"php": "Path to PHP: /usr/bin/php.", "php_version": "8.0.30 (native)", "php_mode": "php_mode_fcgi_nginxfpm",
		"handler": "PHP FastCGI (Nginx + PHP-FPM) 8.0.30 (native)",
	} {
		if v, _, _ := field(rows["fpm.uz"], k); v != want {
			t.Errorf("fpm.uz %s = %q want %q", k, v, want)
		}
	}
	if l := php.List(); len(l) != 1 || l[0].Short != "7.4" {
		t.Errorf("versions offered: %+v", l)
	}
}
