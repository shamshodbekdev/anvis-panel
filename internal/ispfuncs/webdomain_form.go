package ispfuncs

import (
	"context"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// errNotYet: the function exists, the action does not yet (it lands in a later milestone).
func errNotYet(what string) *ispmgr.Error {
	return &ispmgr.Error{Type: ispmgr.TypeError, Object: "not_implemented", Value: what,
		Msg: "This action is not available yet"}
}

// siteDefaults are the form values of a new site (and of options a site never set).
var siteDefaults = map[string]string{
	"analyzer": "off", "analyzer_period": "rotate", "autosubdomain": "off", "cgi": "off", "charset": "off",
	"ddosshield": "off", "expire_period": "7", "expire_times": "expire_times_d", "gzip_level": "5",
	"hsts": "off", "log_access": "on", "log_error": "on", "redirect_www": "off_www", "rotation_count": "10",
	"rotation_period": "every_day", "semantic_url": "off", "srv_cache": "on", "srv_gzip": "on", "ssi": "off",
	"ssl_port": "443", "suspend_by_admin": "off",
	"nginx_static_ext": "jpg,jpeg,gif,png,svg,js,css,mp3,ogg,mpe,mpeg,mpg,webm,mp4,flv,avi,doc,docx,xls,xlsx,ppt,pptx,pdf,rtf,txt,zip,gz,tar,tgz,bz2,rar,7z,exe,svg,woff,woff2,ttf,eot,otf,ico",
}

// unsetSiteOptions: how the form shows options the old panel stored as NULL.
var unsetSiteOptions = map[string]string{"gzip_level": "1", "expire_times": "expire_times_s", "expire_period": ""}

func (f *Funcs) webdomainEdit(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if c.Req.Submit {
		return nil, errNotYet("webdomain.edit") // saving sites: milestone 4
	}
	account := c.Acting.Name
	if c.Req.ElID == "" {
		return f.newSiteForm(ctx, account), nil
	}
	owner, err := f.Store.SiteOwner(ctx, c.Req.ElID)
	if err == store.ErrNotFound || (err == nil && owner != account && !isAdmin(c.Acting)) {
		return nil, ispmgr.ErrBadElid(c.Req.ElID)
	}
	if err != nil {
		return nil, err
	}
	sites, err := f.Store.Sites(ctx, owner)
	if err != nil {
		return nil, err
	}
	var st store.Site
	for _, x := range sites {
		if x.Name == c.Req.ElID {
			st = x
		}
	}
	if st.Name == "" { // the elid was an alias: the panel addresses sites by name only
		return nil, ispmgr.ErrBadElid(c.Req.ElID)
	}
	acc, _ := f.Store.Account(ctx, owner)

	opt := func(k string) string {
		if v, ok := st.Options[k]; ok && v != "" {
			return v
		}
		if v, ok := unsetSiteOptions[k]; ok {
			return v // a column the old panel left NULL renders like this
		}
		return siteDefaults[k]
	}
	aliases := make([]string, 0, len(st.Aliases))
	for _, a := range st.Aliases {
		if a != st.Name { // a site listed as its own alias is not shown as one
			aliases = append(aliases, a)
		}
	}
	sslCert := st.SSLCert
	if sslCert == "" {
		sslCert = "selfsigned"
	}
	docroot := st.Docroot
	if home := strings.TrimRight(acc.Home, "/"); home != "" && strings.HasPrefix(docroot, home+"/") {
		docroot = strings.TrimPrefix(docroot, home)
	}
	nameIDN := st.NameIDN
	if nameIDN == "" {
		nameIDN = st.Name
	}

	d := ispmgr.Form("webdomain.edit",
		ispmgr.Field{Key: "elid", Val: s(st.Name)},
		ispmgr.Field{Key: "name", Val: s(st.Name)},
		ispmgr.Field{Key: "name_idn", Val: s(nameIDN)},
		ispmgr.Field{Key: "currname", Val: s(st.Name)},
		ispmgr.Field{Key: "aliases", Val: s(strings.Join(aliases, " "))},
		ispmgr.Field{Key: "docroot", Val: s(docroot)},
		ispmgr.Field{Key: "webdomain_docroot", Val: s(st.Docroot)},
		ispmgr.Field{Key: "owner", Val: s(owner)},
		ispmgr.Field{Key: "email", Val: s(st.Email)},
		ispmgr.Field{Key: "ipaddrs", Val: s(st.IPAddr)},
		ispmgr.Field{Key: "ipsrc", Val: s("manual")},
		ispmgr.Field{Key: "active", Val: onOff(st.Active)},
		ispmgr.Field{Key: "secure", Val: onOff(st.Secure)},
		ispmgr.Field{Key: "ssl_cert", Val: s(sslCert)},
		ispmgr.Field{Key: "redirect_http", Val: onOff(st.RedirectHTTP)},
	)
	if id := st.Options["id"]; id != "" {
		d.Set("id", s(id))
	}
	for _, k := range []string{"ssl_port", "hsts", "redirect_www", "srv_gzip", "gzip_level", "srv_cache",
		"expire_times", "expire_period", "charset", "autosubdomain", "cgi", "ssi", "analyzer", "analyzer_period",
		"log_access", "log_error", "rotation_period", "rotation_count", "ddosshield", "nginx_static_ext",
		"semantic_url", "suspend_by_admin"} {
		d.Set(k, s(opt(k)))
	}
	for _, k := range []string{"dirindex", "nginx_limitrequest", "nginx_burstrequest", "public_docroot", "cgi_ext"} {
		d.Set(k, s(st.Options[k]))
	}

	d.Set("php", onOff(st.PHP)).Set("php_enable", s("on"))
	mode := st.PHPMode
	if mode == "" {
		mode = "php_mode_lsapi"
	}
	d.Set("php_mode", s(mode))
	version := st.PHPVersion
	if version == "" || version == "native" {
		if l := f.PHP.List(); len(l) > 0 {
			version = l[0].Short // the first choice of the list
		}
	}
	d.Set("php_lsapi_version", s(version)).Set("php_cgi_version", s(st.PHPVersion)).
		Set("php_fpm_version", s(st.PHPVersion))
	if p, ok := f.PHP.Get(st.PHPVersion); ok && st.PHP {
		d.Set("php_bin_path_info", s(p.Binary))
	}

	certs, _ := f.Store.Certificates(ctx, owner)
	d.SLists = append(f.phpSLists(), siteSLists(st.Name, st.IPAddr)...)
	d.SLists = append(d.SLists, certSList(certs, st.Name))
	return d, nil
}

// newSiteForm is the empty form for creating a site: defaults and choices.
func (f *Funcs) newSiteForm(ctx context.Context, account string) *ispmgr.Doc {
	d := ispmgr.Form("webdomain.edit",
		ispmgr.Field{Key: "elid"}, ispmgr.Field{Key: "name"}, ispmgr.Field{Key: "aliases"},
		ispmgr.Field{Key: "owner", Val: s(account)}, ispmgr.Field{Key: "secure", Val: s("on")},
		ispmgr.Field{Key: "redirect_http", Val: s("on")}, ispmgr.Field{Key: "php", Val: s("on")},
		ispmgr.Field{Key: "php_mode", Val: s("php_mode_lsapi")}, ispmgr.Field{Key: "ipsrc", Val: s("auto")},
	)
	for _, k := range sortedKeys(siteDefaults) {
		d.Set(k, s(siteDefaults[k]))
	}
	if l := f.PHP.List(); len(l) > 0 {
		d.Set("php_lsapi_version", s(l[len(l)-1].Short))
	}
	certs, _ := f.Store.Certificates(ctx, account)
	d.SLists = append(f.phpSLists(), siteSLists("", "")...)
	d.SLists = append(d.SLists, certSList(certs, ""))
	return d
}

func (f *Funcs) phpSLists() []ispmgr.SList {
	versions := ispmgr.SList{Name: "php_lsapi_version"}
	for _, p := range f.PHP.List() {
		versions.Options = append(versions.Options, ispmgr.Option{Key: p.Short, Label: p.Label()})
	}
	return []ispmgr.SList{
		versions,
		{Name: "php_mode", Options: []ispmgr.Option{
			{Key: "php_mode_lsapi", Label: "LSAPI"},
			{Key: "php_mode_fcgi_nginxfpm", Label: "FastCGI (Nginx + PHP-FPM)"},
		}},
	}
}

func siteSLists(site, ip string) []ispmgr.SList {
	www := ispmgr.SList{Name: "redirect_www", Options: []ispmgr.Option{{Key: "off_www", Label: "Redirect is not enabled"}}}
	if site != "" {
		www.Options = append(www.Options,
			ispmgr.Option{Key: "to_www", Label: "From " + site + " to www." + site},
			ispmgr.Option{Key: "from_www", Label: "From www." + site + " to " + site})
	}
	lists := []ispmgr.SList{
		www,
		{Name: "expire_times", Options: []ispmgr.Option{
			{Key: "expire_times_s", Label: "sec"}, {Key: "expire_times_m", Label: "min"},
			{Key: "expire_times_h", Label: "hour"}, {Key: "expire_times_d", Label: "day"},
			{Key: "expire_times_max", Label: "unlimited"},
		}},
	}
	if ip != "" {
		lists = append(lists, ispmgr.SList{Name: "ipaddrs", Options: []ispmgr.Option{{Key: ip, Label: ip}}})
	}
	return lists
}

// certSList offers the certificates that cover the site, a new self-signed one unless
// the name it would take (the site's own) is in use, no certificate, or a new order.
func certSList(certs []store.Certificate, site string) ispmgr.SList {
	l := ispmgr.SList{Name: "ssl_cert"}
	taken := false
	for _, c := range certs {
		if site != "" && !covers(c.Names, site) {
			continue
		}
		if c.Name == site {
			taken = true
		}
		l.Options = append(l.Options, ispmgr.Option{Key: c.Name, Label: c.Name + " (" + c.Names + ")"})
	}
	if !taken {
		l.Options = append(l.Options, ispmgr.Option{Key: "selfsigned", Label: "New self-signed"})
	}
	l.Options = append(l.Options,
		ispmgr.Option{Key: "ssl_not_used", Label: "ssl_not_used"},
		ispmgr.Option{Key: "letsencrypt", Label: "Let’s Encrypt certificate"})
	return l
}
