package ispfuncs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/idna"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
	"github.com/shamshodbekdev/anvis-panel/internal/web"
)

// SiteAgent is what the site functions need from the node agent.
type SiteAgent interface {
	WebApply(ctx context.Context, site web.Site) (bool, error)
	WebRemove(ctx context.Context, account, name string) (bool, error)
	SelfSignedCert(ctx context.Context, account, name string, names []string) (bool, error)
}

// the panel's wording of an invalid site name
const badDomainDesc = "Invalid domain name  '%s'. Enter a second-level domain or higher. It must contain no more " +
	"than 63 characters on each level and be no more than 255 characters long"

var domainProfile = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.StrictDomainName(true))

// siteName turns what a customer typed into the stored ASCII name and its Unicode form.
// wildcard allows a leading "*." (aliases only).
func siteName(raw string, wildcard bool) (ascii, unicode string, ok bool) {
	n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	prefix := ""
	if wildcard && strings.HasPrefix(n, "*.") {
		prefix, n = "*.", n[2:]
	}
	a, err := domainProfile.ToASCII(n)
	if err != nil || len(a) > 253 || !strings.Contains(a, ".") {
		return "", "", false
	}
	for _, l := range strings.Split(a, ".") {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return "", "", false
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "", "", false
			}
		}
	}
	u, err := idna.ToUnicode(a)
	if err != nil {
		u = a
	}
	return prefix + a, prefix + u, true
}

// validHome: a path below the account's data directory, plain segments only (the agent
// applies the same rule).
func validHome(p string) bool {
	if p == "" || len(p) > 512 || strings.HasPrefix(p, "/") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for _, r := range seg {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_') {
				return false
			}
		}
	}
	return true
}

// siteOptionRules: the site options a form may set, and the values each accepts
// ("" = any digits).
var siteOptionRules = map[string][]string{
	"srv_gzip": {"on", "off"}, "srv_cache": {"on", "off"}, "hsts": {"on", "off"}, "ddosshield": {"on", "off"},
	"charset": {"off"}, "ssi": {"on", "off"}, "cgi": {"on", "off"}, "autosubdomain": {"off"},
	"log_access": {"on", "off"}, "log_error": {"on", "off"}, "analyzer": {"off"}, "basedir": {"on", "off"},
	"semantic_url":  {"off"},
	"redirect_www":  {"off_www", "to_www", "from_www"},
	"expire_times":  {"expire_times_s", "expire_times_m", "expire_times_h", "expire_times_d", "expire_times_max"},
	"gzip_level":    {"1", "2", "3", "4", "5", "6", "7", "8", "9"},
	"expire_period": {""},
}

func (f *Funcs) sites() (SiteAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	sa, ok := f.Agent.(SiteAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot manage sites"}
	}
	return sa, nil
}

func (f *Funcs) webdomainSave(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	sa, err := f.sites()
	if err != nil {
		return nil, err
	}
	if c.Req.ElID == "" {
		return f.webdomainCreate(ctx, c, sa)
	}
	return f.webdomainUpdate(ctx, c, sa)
}

// siteOwner resolves who a new site belongs to: the acting account, or for an admin (or
// a reseller for its clients) the owner field.
func (f *Funcs) siteOwner(ctx context.Context, c *ispmgr.Call) (store.Account, error) {
	name := c.Acting.Name
	if isAdmin(c.Acting) || isReseller(c.Acting) {
		name = strings.TrimSpace(c.Req.Params.Get("owner"))
	}
	acc, err := f.Store.Account(ctx, name)
	if errors.Is(err, store.ErrNotFound) || (err == nil && acc.Level != ispmgr.LevelUser) ||
		(err == nil && name != c.Acting.Name && !mayManage(c.Acting, acc)) {
		return acc, ispmgr.ErrValueAs("owner", "Owner", name, "")
	}
	return acc, err
}

// applySiteParams sets on st what the request asks for: on create every field (with
// defaults), on update only the fields sent.
func (f *Funcs) applySiteParams(c *ispmgr.Call, st *store.Site, create bool) error {
	p := c.Req.Params
	has := func(k string) bool { _, ok := p[k]; return ok }

	if create || has("aliases") {
		list := "www." + st.Name
		if has("aliases") {
			list = p.Get("aliases")
		}
		var aliases []string
		for _, raw := range strings.FieldsFunc(list, func(r rune) bool { return r == ' ' || r == ',' || r == '\n' }) {
			a, _, ok := siteName(raw, true)
			if !ok {
				return ispmgr.ErrValueAs("aliases", "Aliases ", raw, fmt.Sprintf(badDomainDesc, raw))
			}
			if a != st.Name && !slices.Contains(aliases, a) {
				aliases = append(aliases, a)
			}
		}
		st.Aliases = aliases
	}
	if create || has("email") {
		st.Email = strings.TrimSpace(p.Get("email"))
		if st.Email == "" {
			st.Email = "webmaster@" + st.Name
		}
		if local, dom, ok := strings.Cut(st.Email, "@"); !ok || local == "" || strings.ContainsAny(st.Email, " \"'<>;|") ||
			!strings.Contains(dom, ".") {
			return ispmgr.ErrValueAs("email", "Administrator email", st.Email, "")
		}
	}
	if create || has("home") {
		home := strings.Trim(strings.TrimSpace(p.Get("home")), "/")
		if home == "" {
			home = "www/" + st.Name
		}
		if !validHome(home) {
			return ispmgr.ErrValueAs("home", "Root directory", p.Get("home"), "")
		}
		st.Docroot = f.homeBase() + "/" + st.Account + "/data/" + home
	}
	if create || has("php") {
		st.PHP = p.Get("php") == "on" || (create && !has("php"))
	}
	if create || has("php_mode") {
		mode := p.Get("php_mode")
		if mode == "" {
			mode = "php_mode_lsapi"
		}
		if mode != "php_mode_lsapi" && mode != "php_mode_fcgi_nginxfpm" {
			return ispmgr.ErrValueAs("php_mode", "PHP mode", mode, "")
		}
		st.PHPMode = mode
	}
	if v := p.Get("php_lsapi_version") + p.Get("php_fpm_version"); v != "" || create {
		if v == "" {
			v = "native"
			if l := f.PHP.List(); len(l) > 0 {
				v = l[len(l)-1].Short
			}
		}
		if _, ok := f.PHP.Get(v); !ok && v != "native" {
			return ispmgr.ErrValueAs("php_lsapi_version", "PHP version", v, "")
		}
		st.PHPVersion = v
	}
	if st.Options == nil {
		st.Options = map[string]string{}
	}
	for k, allowed := range siteOptionRules {
		if !has(k) {
			if create {
				if d, ok := siteDefaults[k]; ok {
					st.Options[k] = d
				}
			}
			continue
		}
		v := p.Get(k)
		ok := slices.Contains(allowed, v)
		if allowed[0] == "" {
			n, err := strconv.Atoi(v)
			ok = err == nil && n > 0 && n < 100000
		}
		if !ok {
			return ispmgr.ErrValue(k, v, "")
		}
		st.Options[k] = v
	}
	return nil
}

// siteCert decides the certificate from secure/ssl_cert. selfsigned asks for a new
// certificate named after the site, which must not exist yet.
func (f *Funcs) siteCert(ctx context.Context, c *ispmgr.Call, st *store.Site, create bool) (newSelfSigned bool, err error) {
	p := c.Req.Params
	_, hasCert := p["ssl_cert"]
	_, hasSecure := p["secure"]
	if !create && !hasCert && !hasSecure {
		return false, nil
	}
	secure := p.Get("secure") == "on" || (!hasSecure && st.Secure)
	cert := p.Get("ssl_cert")
	if !hasCert {
		cert = st.SSLCert
	}
	if !secure || cert == "" || cert == "ssl_not_used" {
		st.Secure, st.SSLCert, st.RedirectHTTP = false, "", false
		return false, nil
	}
	certs, err := f.Store.Certificates(ctx, st.Account)
	if err != nil {
		return false, err
	}
	exists := func(n string) bool {
		return slices.ContainsFunc(certs, func(x store.Certificate) bool { return x.Name == n })
	}
	switch {
	case cert == "selfsigned":
		if exists(st.Name) {
			if create {
				return false, ispmgr.ErrValueAs("ssl_cert", "SSL certificate ", cert, "")
			}
			cert = st.Name // the site's own self-signed certificate is already there
		} else {
			newSelfSigned = true
			cert = st.Name
		}
	case cert == "letsencrypt":
		return false, errNotYet("letsencrypt") // ordering from the site form: with the ACME client
	case !exists(cert):
		return false, ispmgr.ErrValueAs("ssl_cert", "SSL certificate ", cert, "")
	}
	st.Secure, st.SSLCert = true, cert
	return newSelfSigned, nil
}

func (f *Funcs) webdomainCreate(ctx context.Context, c *ispmgr.Call, sa SiteAgent) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	raw := p.Get("name")
	defer func() { f.audit(ctx, c, "webdomain.create", raw, map[string]string{"owner": p.Get("owner")}, err) }()
	acc, err := f.siteOwner(ctx, c)
	if err != nil {
		return nil, err
	}
	name, unicode, ok := siteName(raw, false)
	if !ok {
		return nil, ispmgr.ErrValueAs("name", "Name", raw, fmt.Sprintf(badDomainDesc, raw))
	}
	st := store.Site{Name: name, NameIDN: unicode, Account: acc.Name, Active: true, IPAddr: f.SiteIP}
	if err := f.applySiteParams(c, &st, true); err != nil {
		return nil, err
	}
	newCert, err := f.siteCert(ctx, c, &st, true)
	if err != nil {
		return nil, err
	}
	st.RedirectHTTP = st.Secure && p.Get("redirect_http") == "on"

	// limits after the checks that answer "already exists", so a retried create still
	// learns that its site is there
	if err := f.siteNamesFree(ctx, st, ""); err != nil {
		return nil, err
	}
	if lim, set := acc.Limits["limit_webdomains"]; set && lim != "" {
		max, _ := strconv.Atoi(lim)
		n, err := f.Store.CountSites(ctx, acc.Name)
		if err != nil {
			return nil, err
		}
		if n >= max {
			return nil, ispmgr.ErrLimitAs("limit_webdomains", fmt.Sprintf(
				"You have exceeded the limit for user %s on the maximum number of websites. (limit: %d)", acc.Name, max))
		}
	}

	if newCert {
		if err := f.makeSelfSigned(ctx, sa, st); err != nil {
			return nil, err
		}
	}
	// the record claims the name atomically; the configuration follows, and a failure
	// there takes the record back so a retry starts clean
	if err := f.Store.CreateSite(ctx, st); err != nil {
		return nil, siteStoreError(err)
	}
	if err := f.containerPHP(ctx, acc); err != nil {
		_, _ = f.Store.DeleteSite(ctx, st.Name)
		_ = f.containerPHP(ctx, acc)
		return nil, agentError(err, "php_version", st.PHPVersion)
	}
	if err := f.applySite(ctx, sa, st); err != nil {
		_, _ = f.Store.DeleteSite(ctx, st.Name)
		return nil, err
	}
	return ispmgr.Done("webdomain.edit").Set("elid", s(st.Name)).Set("id", s(st.Name)).Set("docroot", s(st.Docroot)), nil
}

func (f *Funcs) webdomainUpdate(ctx context.Context, c *ispmgr.Call, sa SiteAgent) (doc *ispmgr.Doc, err error) {
	name := c.Req.ElID
	changed := map[string]string{}
	for k := range c.Req.Params {
		if k != "func" && k != "authinfo" && k != "su" && k != "out" && k != "sok" && k != "elid" {
			changed[k] = c.Req.Params.Get(k)
		}
	}
	defer func() { f.audit(ctx, c, "webdomain.edit", name, changed, err) }()
	old, err := f.Store.Site(ctx, name)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !f.maySite(ctx, c, old)) {
		return nil, ispmgr.ErrBadElid(name)
	}
	if err != nil {
		return nil, err
	}
	st := old
	st.Options = map[string]string{}
	for k, v := range old.Options {
		st.Options[k] = v
	}
	st.Aliases = slices.Clone(old.Aliases)
	if err := f.applySiteParams(c, &st, false); err != nil {
		return nil, err
	}
	newCert, err := f.siteCert(ctx, c, &st, false)
	if err != nil {
		return nil, err
	}
	if v, ok := c.Req.Params["redirect_http"]; ok {
		st.RedirectHTTP = st.Secure && v[0] == "on" // without TLS the panel ignores it
	}
	if err := f.siteNamesFree(ctx, st, st.Name); err != nil {
		return nil, err
	}
	if newCert {
		if err := f.makeSelfSigned(ctx, sa, st); err != nil {
			return nil, err
		}
	}
	if _, err := f.Store.UpdateSite(ctx, name, func(x *store.Site) error { *x = st; return nil }); err != nil {
		return nil, siteStoreError(err)
	}
	if st.PHP != old.PHP || st.PHPVersion != old.PHPVersion {
		if acc, err := f.Store.Account(ctx, st.Account); err == nil {
			if err := f.containerPHP(ctx, acc); err != nil {
				_, _ = f.Store.UpdateSite(ctx, name, func(x *store.Site) error { *x = old; return nil })
				_ = f.containerPHP(ctx, acc)
				return nil, agentError(err, "php_version", st.PHPVersion)
			}
		}
	}
	if err := f.applySite(ctx, sa, st); err != nil {
		_, _ = f.Store.UpdateSite(ctx, name, func(x *store.Site) error { *x = old; return nil })
		return nil, err
	}
	return ispmgr.Done("webdomain.edit").Set("elid", s(st.Name)).Set("docroot", s(st.Docroot)), nil
}

// maySite: the caller acts for the site's owner, is an admin, or the owner's reseller.
func (f *Funcs) maySite(ctx context.Context, c *ispmgr.Call, st store.Site) bool {
	if st.Account == c.Acting.Name || isAdmin(c.Acting) {
		return true
	}
	acc, err := f.Store.Account(ctx, st.Account)
	return err == nil && mayManage(c.Acting, acc)
}

// siteNamesFree checks the site's name and aliases against every other site (self is
// the site being edited, "" for a new one).
func (f *Funcs) siteNamesFree(ctx context.Context, st store.Site, self string) error {
	for i, n := range append([]string{st.Name}, st.Aliases...) {
		site, err := f.Store.SiteFor(ctx, n)
		if errors.Is(err, store.ErrNotFound) || (err == nil && site == self) {
			continue
		}
		if err != nil {
			return err
		}
		if i == 0 {
			return ispmgr.ErrExistsAs("name", "Name", n)
		}
		return ispmgr.ErrExistsAs("aliases", "Aliases ", n)
	}
	return nil
}

func siteStoreError(err error) error {
	var taken *store.NameTakenError
	if errors.As(err, &taken) {
		if taken.Alias {
			return ispmgr.ErrExistsAs("aliases", "Aliases ", taken.Name)
		}
		return ispmgr.ErrExistsAs("name", "Name", taken.Name)
	}
	return err
}

func (f *Funcs) makeSelfSigned(ctx context.Context, sa SiteAgent, st store.Site) error {
	names := append([]string{st.Name}, st.Aliases...)
	names = slices.DeleteFunc(names, func(n string) bool { return strings.HasPrefix(n, "*.") && n != st.Name })
	if _, err := sa.SelfSignedCert(ctx, st.Account, st.Name, names); err != nil {
		return agentError(err, "ssl_cert", "selfsigned")
	}
	return f.Store.PutCertificate(ctx, store.Certificate{Account: st.Account, Name: st.Name, Kind: "ssl_selfsigned",
		Names: strings.Join(names, " "), NotAfter: time.Now().AddDate(1, 0, 0).Format("2006-01-02")})
}

// applySite renders the site's stored state on its node.
func (f *Funcs) applySite(ctx context.Context, sa SiteAgent, st store.Site) error {
	var cert *store.Certificate
	if st.SSLCert != "" {
		certs, err := f.Store.Certificates(ctx, st.Account)
		if err != nil {
			return err
		}
		for i := range certs {
			if certs[i].Name == st.SSLCert {
				cert = &certs[i]
			}
		}
	}
	node := web.Node{HomeBase: f.homeBase()}
	in, err := f.Store.InContainer(ctx, st.Account)
	if err != nil {
		return err
	}
	if in {
		node.InContainer = true
		if node.App, err = f.Store.AppOfSite(ctx, st.Account, st.Name); err != nil {
			return err
		}
	}
	spec, err := web.SpecFor(st, cert, node)
	if err != nil {
		return &ispmgr.Error{Type: ispmgr.TypeError, Object: "webdomain", Value: st.Name, Msg: err.Error()}
	}
	if _, err := sa.WebApply(ctx, spec); err != nil {
		return agentError(err, "name", st.Name)
	}
	return nil
}

// containerPHP starts in a moved account's container the PHP-FPM versions its sites use now
// (before nginx sends a site to one); an account not moved is left alone.
func (f *Funcs) containerPHP(ctx context.Context, acc store.Account) error {
	if in, err := f.Store.InContainer(ctx, acc.Name); err != nil || !in {
		return err
	}
	return f.writeApps(ctx, acc, nil)
}

func (f *Funcs) homeBase() string {
	if f.HomeBase != "" {
		return f.HomeBase
	}
	return "/var/www"
}

// setSitesActive suspends or resumes sites: elid may list several ("a, b"); all must
// exist and be the caller's, or nothing changes.
func (f *Funcs) setSitesActive(active bool) ispmgr.Handler {
	return func(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
		action := map[bool]string{true: "webdomain.resume", false: "webdomain.suspend"}[active]
		defer func() { f.audit(ctx, c, action, c.Req.ElID, nil, err) }()
		sa, err := f.sites()
		if err != nil {
			return nil, err
		}
		var list []store.Site
		for _, n := range elids(c) {
			st, err := f.Store.Site(ctx, n)
			if errors.Is(err, store.ErrNotFound) || (err == nil && !f.maySite(ctx, c, st)) {
				return nil, ispmgr.ErrMissedAs("elid", "", n)
			}
			if err != nil {
				return nil, err
			}
			list = append(list, st)
		}
		for _, st := range list {
			if st.Active == active {
				continue
			}
			st.Active = active
			if _, err := f.Store.UpdateSite(ctx, st.Name, func(x *store.Site) error { x.Active = active; return nil }); err != nil {
				return nil, err
			}
			if err := f.applySite(ctx, sa, st); err != nil {
				_, _ = f.Store.UpdateSite(ctx, st.Name, func(x *store.Site) error { x.Active = !active; return nil })
				return nil, err
			}
		}
		return ispmgr.Done(action), nil
	}
}

// webdomainDelete removes sites' configuration and records; their files and certificates
// stay. Unknown sites are not an error, as in the panel.
func (f *Funcs) webdomainDelete(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	defer func() { f.audit(ctx, c, "webdomain.delete", c.Req.ElID, nil, err) }()
	sa, err := f.sites()
	if err != nil {
		return nil, err
	}
	for _, n := range elids(c) {
		st, err := f.Store.Site(ctx, n)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !f.maySite(ctx, c, st)) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := f.removeSite(ctx, sa, st); err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("webdomain.delete").Set("id", s(c.Req.ElID)), nil
}

func (f *Funcs) removeSite(ctx context.Context, sa SiteAgent, st store.Site) error {
	if _, err := sa.WebRemove(ctx, st.Account, st.Name); err != nil {
		return agentError(err, "elid", st.Name)
	}
	_, err := f.Store.DeleteSite(ctx, st.Name)
	return err
}

// removeSites takes every site of an account off its node (the account is being removed).
func (f *Funcs) removeSites(ctx context.Context, account string) error {
	sites, err := f.Store.Sites(ctx, account)
	if err != nil || len(sites) == 0 {
		return err
	}
	sa, err := f.sites()
	if err != nil {
		return err
	}
	for _, st := range sites {
		if err := f.removeSite(ctx, sa, st); err != nil {
			return err
		}
	}
	return nil
}

// setAccountSites turns every site of an account on or off with the account. A retry
// after a failure converges: sites already in the state are skipped.
func (f *Funcs) setAccountSites(ctx context.Context, account string, active bool) error {
	sites, err := f.Store.Sites(ctx, account)
	if err != nil || len(sites) == 0 {
		return err
	}
	sa, err := f.sites()
	if err != nil {
		return err
	}
	for _, st := range sites {
		if st.Active == active {
			continue
		}
		st.Active = active
		if err := f.applySite(ctx, sa, st); err != nil {
			return err
		}
		if _, err := f.Store.UpdateSite(ctx, st.Name, func(x *store.Site) error { x.Active = active; return nil }); err != nil {
			return err
		}
	}
	return nil
}
