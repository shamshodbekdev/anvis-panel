// Package web turns the panel's record of a site into the typed description the node
// agent renders web server configuration from (agent/src/web). The agent validates every
// value again; this side decides what the site should look like.
package web

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// Site mirrors the agent's web::Site.
type Site struct {
	Account       string   `json:"account"`
	Name          string   `json:"name"`
	Aliases       []string `json:"aliases"`
	Docroot       string   `json:"docroot"`
	IPs           []string `json:"ips"`
	Email         string   `json:"email"`
	Active        bool     `json:"active"`
	Backend       Backend  `json:"backend"`
	TLS           *TLS     `json:"tls,omitempty"`
	HTTPSRedirect bool     `json:"https_redirect"`
	HSTS          bool     `json:"hsts"`
	WWWRedirect   string   `json:"www_redirect"` // none | from_www | to_www
	GzipLevel     *int     `json:"gzip_level,omitempty"`
	Expires       string   `json:"expires,omitempty"`
	StaticExt     []string `json:"static_ext"`
	RateLimit     *int     `json:"rate_limit,omitempty"`
}

// Backend is what serves dynamic requests: kind static, php (version, handler) or app.
type Backend struct {
	Kind    string `json:"kind"`
	Version string `json:"version,omitempty"`
	Handler string `json:"handler,omitempty"` // lsapi | fpm | container
	Socket  *int   `json:"socket,omitempty"`
	App     string `json:"app,omitempty"` // container_app: the app's name
}

// TLS names the site's certificate files.
type TLS struct {
	Cert  string `json:"cert"`
	Chain bool   `json:"chain"`
}

// RateTiers are the request rates the agent has zones for (agent web::RATE_TIERS).
var RateTiers = []int{5, 10, 25, 50, 100, 250}

// DefaultStaticExt are the extensions nginx serves itself when a site names none.
var DefaultStaticExt = []string{"jpg", "jpeg", "gif", "png", "svg", "js", "css", "mp3", "ogg",
	"mpe?g", "avi", "zip", "gz", "bz2?", "rar", "swf", "webp", "woff", "woff2"}

// ErrUnsupported is returned for sites this panel cannot serve yet.
var ErrUnsupported = errors.New("unsupported site configuration")

// Node is what the spec needs to know about the node.
type Node struct {
	HomeBase string // /var/www
	// InContainer: the account's processes run in its own container (PHP-FPM there, on a
	// socket in the home); App, if set, is the app of the account's container that serves
	// this site.
	InContainer bool
	App         string
}

// SpecFor describes a stored site for the agent. cert is the site's certificate record,
// if it has one.
func SpecFor(s store.Site, cert *store.Certificate, n Node) (Site, error) {
	if n.HomeBase == "" {
		n.HomeBase = "/var/www"
	}
	o := s.Options
	sp := Site{
		Account:     s.Account,
		Name:        s.Name,
		Email:       s.Email,
		Active:      s.Active,
		Aliases:     []string{},
		IPs:         []string{},
		WWWRedirect: "none",
	}
	if sp.Email == "" {
		sp.Email = "webmaster@" + s.Name
	}
	for _, a := range s.Aliases {
		if a != s.Name && !slices.Contains(sp.Aliases, a) {
			sp.Aliases = append(sp.Aliases, a)
		}
	}
	for _, ip := range strings.FieldsFunc(s.IPAddr, func(r rune) bool { return r == ',' || r == ' ' }) {
		sp.IPs = append(sp.IPs, ip)
	}

	data := n.HomeBase + "/" + s.Account + "/data/"
	rel, ok := strings.CutPrefix(s.Docroot, data)
	if !ok || rel == "" {
		return Site{}, fmt.Errorf("%w: document root outside the account's data directory", ErrUnsupported)
	}
	sp.Docroot = strings.TrimSuffix(rel, "/")

	switch {
	case n.InContainer && n.App != "":
		sp.Backend = Backend{Kind: "container_app", App: n.App}
	case o["python"] == "on":
		zero := 0
		sp.Backend = Backend{Kind: "app", Socket: &zero}
	case o["nodejs"] == "on":
		return Site{}, fmt.Errorf("%w: Node.js sites", ErrUnsupported)
	case s.PHP:
		v := strings.ReplaceAll(s.PHPVersion, ".", "")
		if v == "" {
			v = "native"
		}
		switch {
		case n.InContainer:
			// whatever the old panel's mode, PHP runs in the account's container
			sp.Backend = Backend{Kind: "php", Version: v, Handler: "container"}
		case s.PHPMode == "php_mode_lsapi":
			sp.Backend = Backend{Kind: "php", Version: v, Handler: "lsapi"}
		case s.PHPMode == "php_mode_fcgi_nginxfpm" || s.PHPMode == "php_mode_fpm":
			sp.Backend = Backend{Kind: "php", Version: v, Handler: "fpm"}
		default:
			return Site{}, fmt.Errorf("%w: PHP mode %q", ErrUnsupported, s.PHPMode)
		}
	default:
		sp.Backend = Backend{Kind: "static"}
	}

	if s.Secure && s.SSLCert != "" {
		sp.TLS = &TLS{Cert: s.SSLCert, Chain: cert != nil && cert.LetsEncrypt}
		sp.HTTPSRedirect = s.RedirectHTTP
		sp.HSTS = o["hsts"] == "on"
	}
	switch o["redirect_www"] {
	case "from_www":
		sp.WWWRedirect = "from_www"
	case "to_www":
		sp.WWWRedirect = "to_www"
	}
	if o["srv_gzip"] == "on" {
		level := 5
		if l, err := strconv.Atoi(o["gzip_level"]); err == nil && l >= 1 && l <= 9 {
			level = l
		}
		sp.GzipLevel = &level
	}
	if o["srv_cache"] == "on" {
		sp.Expires = expires(o["expire_period"], o["expire_times"])
	}
	sp.StaticExt = DefaultStaticExt
	if e := o["nginx_static_ext"]; e != "" {
		sp.StaticExt = strings.Split(e, ",")
	}
	if o["ddosshield"] == "on" {
		if r, err := strconv.Atoi(o["nginx_limitrequest"]); err == nil && r > 0 {
			t := tier(r)
			sp.RateLimit = &t
		}
	}
	return sp, nil
}

// expires turns the previous panel's period and unit into an nginx time ("7d").
func expires(period, unit string) string {
	if unit == "expire_times_max" {
		return "max"
	}
	n, err := strconv.Atoi(period)
	if err != nil || n <= 0 {
		return ""
	}
	u, ok := map[string]string{"expire_times_s": "s", "expire_times_m": "m", "expire_times_h": "h",
		"expire_times_d": "d", "expire_times_w": "w", "expire_times_M": "M", "expire_times_y": "y"}[unit]
	if !ok {
		return ""
	}
	return strconv.Itoa(n) + u
}

// tier is the smallest rate tier that allows r requests per second (the largest above all).
func tier(r int) int {
	for _, t := range RateTiers {
		if r <= t {
			return t
		}
	}
	return RateTiers[len(RateTiers)-1]
}
