package ispfuncs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// letsencryptGenerate: the form proposes a certificate name and the site's names; the
// submit records the order, which the certs worker runs. Like the previous panel it
// answers at once: the clients poll sslcert for the certificate's state.
func (f *Funcs) letsencryptGenerate(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	siteName := strings.TrimSpace(p.Get("domain_name"))
	st, err := f.Store.Site(ctx, siteName)
	if errors.Is(err, store.ErrNotFound) || (err == nil && st.Account != c.Acting.Name) {
		return nil, ispmgr.ErrValueAs("domain_name", "Domain name", siteName, "")
	}
	if err != nil {
		return nil, err
	}
	certs, err := f.Store.Certificates(ctx, st.Account)
	if err != nil {
		return nil, err
	}
	if !c.Req.Submit {
		return ispmgr.Form("letsencrypt.generate",
			ispmgr.Field{Key: "crtname", Val: s(nextCertName(st.Name, certs))},
			ispmgr.Field{Key: "domain_name", Val: s(st.Name)},
			ispmgr.Field{Key: "domain", Val: s(strings.Join(append([]string{st.Name}, st.Aliases...), " "))},
			ispmgr.Field{Key: "domain_type", Val: s("web")},
			ispmgr.Field{Key: "email", Val: s(st.Email)},
			ispmgr.Field{Key: "enable_cert", Val: s("on")},
			ispmgr.Field{Key: "keylen", Val: s("2048")}), nil
	}

	name := strings.TrimSpace(p.Get("crtname"))
	defer func() {
		f.audit(ctx, c, "letsencrypt.generate", name, map[string]string{"site": st.Name, "domain": p.Get("domain")}, err)
	}()
	if name == "" {
		name = nextCertName(st.Name, certs)
	}
	if !validCertName(name) {
		return nil, ispmgr.ErrValueAs("crtname", "Certificate name", name, "")
	}
	for _, x := range certs {
		if x.Name == name && !x.LetsEncrypt {
			return nil, ispmgr.ErrExistsAs("crtname", "SSL certificate", name)
		}
	}
	var names []string
	for _, raw := range strings.Fields(strings.ReplaceAll(p.Get("domain"), ",", " ")) {
		n, _, ok := siteName2(raw)
		// HTTP-01 proves only names this site answers to; a wildcard needs DNS-01
		if !ok || (n != st.Name && !slices.Contains(st.Aliases, n)) {
			return nil, ispmgr.ErrValueAs("domain", "Domain names", raw, "")
		}
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		names = []string{st.Name}
	}
	keylen := 2048
	if v := p.Get("keylen"); v != "" {
		keylen, _ = strconv.Atoi(v)
		if keylen != 2048 && keylen != 4096 {
			return nil, ispmgr.ErrValueAs("keylen", "Key length", v, "")
		}
	}
	email := strings.TrimSpace(p.Get("email"))
	if email == "" {
		email = st.Email
	}
	o := store.CertOrder{Account: st.Account, Name: name, Names: strings.Join(names, " "), Email: email, KeyLen: keylen}
	if p.Get("enable_cert") == "on" {
		o.Site = st.Name
	}
	if err := f.Store.StartCertOrder(ctx, o); errors.Is(err, store.ErrExists) {
		return nil, ispmgr.ErrExistsAs("crtname", "SSL certificate", name)
	} else if err != nil {
		return nil, err
	}
	if f.Certs != nil {
		f.Certs.Wake()
	}
	return ispmgr.Done("letsencrypt.generate").Set("crtname", s(name)), nil
}

// siteName2 is siteName without the wildcard form.
func siteName2(raw string) (string, string, bool) { return siteName(raw, false) }

// nextCertName: <site>_le<N> with the first N not taken, as the previous panel names them.
func nextCertName(site string, certs []store.Certificate) string {
	for n := 1; ; n++ {
		name := fmt.Sprintf("%s_le%d", site, n)
		if !slices.ContainsFunc(certs, func(c store.Certificate) bool { return c.Name == name }) {
			return name
		}
	}
}

func validCertName(n string) bool {
	if n == "" || len(n) > 128 || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "-") {
		return false
	}
	for _, r := range n {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

// UseCertificate puts a certificate on a site (the certs worker calls it when an order
// made with enable_cert is issued).
func (f *Funcs) UseCertificate(ctx context.Context, account, site, cert string) error {
	sa, err := f.sites()
	if err != nil {
		return err
	}
	old, err := f.Store.Site(ctx, site)
	if err != nil {
		return err
	}
	if old.Account != account {
		return fmt.Errorf("site %s is not %s's", site, account)
	}
	// the node first: whoever reads the site's certificate from the panel finds it served
	st := old
	st.Secure, st.SSLCert = true, cert
	if err := f.applySite(ctx, sa, st); err != nil {
		return err
	}
	_, err = f.Store.UpdateSite(ctx, site, func(x *store.Site) error { x.Secure, x.SSLCert = true, cert; return nil })
	return err
}
