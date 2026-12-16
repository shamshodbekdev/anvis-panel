package ispfuncs

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/acme"
	"github.com/shamshodbekdev/anvis-panel/internal/certs"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

type fakeIssuer struct{ names [][]string }

func (f *fakeIssuer) Issue(_ context.Context, names []string, _ int) (*acme.Certificate, error) {
	f.names = append(f.names, names)
	return &acme.Certificate{Cert: []byte("C"), Key: []byte("K"), NotAfter: time.Now().AddDate(0, 0, 90)}, nil
}

// What the hosting service's issue_certificate and certificate_state do.
func TestLetsEncryptAsTheHostingServiceDoes(t *testing.T) {
	e := newWriteEnv(t)
	su := func(kv ...string) url.Values {
		v := url.Values{"su": {"uxs1"}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	form := e.call(t, admin(), "letsencrypt.generate", su("domain_name", "a.uz"))
	if form.Error != nil {
		t.Fatal(errOf(form))
	}
	// a.uz_le1 and a.uz_le2 exist: the next free name
	if formValue(form, "crtname") != "a.uz_le3" || formValue(form, "domain") != "a.uz" || formValue(form, "enable_cert") != "on" {
		t.Errorf("form %v", form.raw)
	}
	d := e.call(t, admin(), "letsencrypt.generate", su("sok", "ok", "domain_name", "a.uz", "domain", "a.uz",
		"crtname", "a.uz_le3", "domain_type", "web", "enable_cert", "on", "email", "w@a.uz", "keylen", "2048"))
	if d.Error != nil {
		t.Fatal(errOf(d), errText(d))
	}
	state := func() map[string]string {
		l := e.call(t, admin(), "sslcert", su())
		for _, row := range l.Elem {
			if k, _, _ := field(row, "key"); k == "a.uz_le3" {
				out := map[string]string{}
				for _, f := range []string{"letsencrypt_processing", "letsencrypt_has_error", "type", "info"} {
					v, orig, _ := field(row, f)
					out[f] = v
					if orig != "" {
						out[f] = orig
					}
				}
				return out
			}
		}
		return nil
	}
	if st := state(); st == nil || st["letsencrypt_processing"] != "on" || st["type"] != "ssl_selfsigned" {
		t.Fatalf("while ordering: %v", st)
	}
	if st := state(); st["letsencrypt_has_error"] != "" {
		t.Error("has_error before any failure")
	}
	o, _ := e.st.CertOrder(context.Background(), "uxs1", "a.uz_le3")
	_ = e.st.RetryCertOrder(context.Background(), o, time.Now(), false, "not pointed here yet")
	if st := state(); st["letsencrypt_has_error"] != "on" || st["letsencrypt_processing"] != "on" {
		t.Errorf("retrying order: %v", st)
	}
	// the same order again while it runs
	if d := e.call(t, admin(), "letsencrypt.generate", su("sok", "ok", "domain_name", "a.uz", "domain", "a.uz",
		"crtname", "a.uz_le3")); errOf(d) != "exists/crtname" {
		t.Errorf("repeated order: %s", errOf(d))
	}

	// the worker issues it and puts it on the site
	iss := &fakeIssuer{}
	w := &certs.Worker{Store: e.st, Issuer: iss, Node: e.agent, UseOnSite: e.funcs.UseCertificate}
	w.Tick(context.Background())
	if len(iss.names) != 1 || len(iss.names[0]) != 1 || iss.names[0][0] != "a.uz" {
		t.Fatalf("ordered %v", iss.names)
	}
	if st := state(); st["type"] != "ssl_existing" || st["letsencrypt_processing"] != "" {
		t.Fatalf("after issue: %v", st)
	}
	if e.mustSite(t, "a.uz").Cert != "a.uz_le3" {
		t.Error("not put on the site")
	}
	site, _ := e.st.Site(context.Background(), "a.uz")
	if site.SSLCert != "a.uz_le3" || !site.Secure {
		t.Errorf("%+v", site)
	}
}

func TestLetsEncryptRefusals(t *testing.T) {
	e := newWriteEnv(t)
	for _, tc := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"su": {"uxs1"}, "sok": {"ok"}, "domain_name": {"nosuch.uz"}}, "value/domain_name"},
		{url.Values{"su": {"custom"}, "sok": {"ok"}, "domain_name": {"a.uz"}}, "value/domain_name"}, // not theirs
		{url.Values{"su": {"uxs1"}, "sok": {"ok"}, "domain_name": {"a.uz"}, "domain": {"a.uz other.uz"}}, "value/domain"},
		{url.Values{"su": {"uxs1"}, "sok": {"ok"}, "domain_name": {"a.uz"}, "domain": {"*.a.uz"}}, "value/domain"},
		{url.Values{"su": {"uxs1"}, "sok": {"ok"}, "domain_name": {"a.uz"}, "crtname": {"../x"}}, "value/crtname"},
		{url.Values{"su": {"uxs1"}, "sok": {"ok"}, "domain_name": {"c.uz"}, "crtname": {"c.uz"}}, "exists/crtname"}, // self-signed
		{url.Values{"su": {"uxs1"}, "sok": {"ok"}, "domain_name": {"a.uz"}, "keylen": {"1024"}}, "value/keylen"},
	} {
		if d := e.call(t, admin(), "letsencrypt.generate", tc.form); errOf(d) != tc.want {
			t.Errorf("%v: %s want %s", tc.form, errOf(d), tc.want)
		}
	}
	// a failed order (a.uz_le1) may be ordered again under its name
	d := e.call(t, admin(), "letsencrypt.generate", url.Values{"su": {"uxs1"}, "sok": {"ok"}, "domain_name": {"a.uz"},
		"crtname": {"a.uz_le1"}, "domain": {"a.uz, a.uz"}})
	if d.Error != nil {
		t.Fatal(errOf(d))
	}
	o, err := e.st.CertOrder(context.Background(), "uxs1", "a.uz_le1")
	if err != nil || o.Names != "a.uz" || o.Site != "" || o.KeyLen != 2048 {
		t.Fatalf("%+v %v", o, err)
	}
}

func storeOrder(account, name string) store.CertOrder {
	return store.CertOrder{Account: account, Name: name, Names: "a.uz", KeyLen: 2048}
}
