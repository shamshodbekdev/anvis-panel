package web

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func phpSite() store.Site {
	return store.Site{
		Name: "a.uz", Account: "u1", Docroot: "/var/www/u1/data/www/a.uz", Email: "x@a.uz",
		IPAddr: "203.0.113.7", PHP: true, PHPMode: "php_mode_lsapi", PHPVersion: "7.4",
		Secure: true, SSLCert: "a.uz_le2", RedirectHTTP: true, Active: true,
		Aliases: []string{"www.a.uz", "a.uz"},
		Options: map[string]string{"srv_gzip": "on", "gzip_level": "5", "srv_cache": "on",
			"expire_period": "7", "expire_times": "expire_times_d", "redirect_www": "off_www", "hsts": "off",
			"nginx_static_ext": "jpg,jpe?g,css"},
	}
}

func TestSpecForAPHPSite(t *testing.T) {
	le := &store.Certificate{Name: "a.uz_le2", LetsEncrypt: true}
	sp, err := SpecFor(phpSite(), le, Node{})
	if err != nil {
		t.Fatal(err)
	}
	five := 5
	want := Site{Account: "u1", Name: "a.uz", Aliases: []string{"www.a.uz"}, Docroot: "www/a.uz",
		IPs: []string{"203.0.113.7"}, Email: "x@a.uz", Active: true,
		Backend: Backend{Kind: "php", Version: "74", Handler: "lsapi"},
		TLS:     &TLS{Cert: "a.uz_le2", Chain: true}, HTTPSRedirect: true, WWWRedirect: "none",
		GzipLevel: &five, Expires: "7d", StaticExt: []string{"jpg", "jpe?g", "css"}}
	if !reflect.DeepEqual(sp, want) {
		t.Fatalf("\n got %+v\nwant %+v", sp, want)
	}
	// the JSON is what the agent's deny_unknown_fields structure accepts
	b, _ := json.Marshal(sp)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"account", "name", "aliases", "docroot", "ips", "email", "active", "backend",
		"tls", "https_redirect", "hsts", "www_redirect", "gzip_level", "expires", "static_ext"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %s in %s", k, b)
		}
	}
	if _, ok := m["rate_limit"]; ok {
		t.Error("rate_limit sent without a limit")
	}
}

func TestSpecForVariants(t *testing.T) {
	s := phpSite()
	s.Secure, s.SSLCert, s.Email, s.IPAddr = false, "", "", ""
	s.Options = map[string]string{"redirect_www": "from_www", "hsts": "on", "python": "on",
		"srv_cache": "on", "expire_period": "24", "expire_times": "expire_times_h",
		"ddosshield": "on", "nginx_limitrequest": "20"}
	sp, err := SpecFor(s, nil, Node{})
	if err != nil {
		t.Fatal(err)
	}
	if sp.TLS != nil || sp.HTTPSRedirect || sp.HSTS {
		t.Error("TLS options without a certificate")
	}
	if sp.Email != "webmaster@a.uz" || len(sp.IPs) != 0 || sp.WWWRedirect != "from_www" {
		t.Errorf("%+v", sp)
	}
	if sp.Backend.Kind != "app" || *sp.Backend.Socket != 0 || sp.GzipLevel != nil || sp.Expires != "24h" {
		t.Errorf("%+v", sp)
	}
	if sp.RateLimit == nil || *sp.RateLimit != 25 || !reflect.DeepEqual(sp.StaticExt, DefaultStaticExt) {
		t.Errorf("rate %v ext %v", sp.RateLimit, sp.StaticExt)
	}

	s = phpSite()
	s.PHP = false
	if sp, _ := SpecFor(s, nil, Node{}); sp.Backend.Kind != "static" {
		t.Error("a site without PHP is static")
	}
	s = phpSite()
	s.PHPVersion = ""
	if sp, _ := SpecFor(s, nil, Node{}); sp.Backend.Version != "native" {
		t.Error("no version is the native PHP")
	}
	if sp, _ := SpecFor(phpSite(), &store.Certificate{Name: "a.uz_le2"}, Node{}); sp.TLS.Chain {
		t.Error("an uploaded certificate has no separate chain file")
	}
}

func TestSpecForRefusesWhatItCannotServe(t *testing.T) {
	for name, edit := range map[string]func(*store.Site){
		"docroot elsewhere": func(s *store.Site) { s.Docroot = "/srv/www/a.uz" },
		"other account":     func(s *store.Site) { s.Docroot = "/var/www/u2/data/www/a.uz" },
		"nodejs":            func(s *store.Site) { s.Options["nodejs"] = "on" },
		"cgi php":           func(s *store.Site) { s.PHPMode = "php_mode_cgi" },
	} {
		s := phpSite()
		edit(&s)
		if _, err := SpecFor(s, nil, Node{}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExpiresAndTiers(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"7", "expire_times_d"}: "7d", {"24", "expire_times_h"}: "24h", {"", "expire_times_max"}: "max",
		{"0", "expire_times_d"}: "", {"x", "expire_times_d"}: "", {"3", "expire_times_q"}: "",
	} {
		if got := expires(in[0], in[1]); got != want {
			t.Errorf("%v: %q want %q", in, got, want)
		}
	}
	for in, want := range map[int]int{1: 5, 5: 5, 6: 10, 25: 25, 26: 50, 9999: 250} {
		if got := tier(in); got != want {
			t.Errorf("tier(%d)=%d want %d", in, got, want)
		}
	}
}

// An account in its container: PHP of the site's version from the container's FPM, whatever
// the old panel's mode; a site served by an app of the container goes to the app.
func TestSpecForAnAccountInItsContainer(t *testing.T) {
	s := phpSite()
	for _, mode := range []string{"php_mode_lsapi", "php_mode_fpm", "php_mode_cgi"} {
		s.PHPMode = mode
		sp, err := SpecFor(s, nil, Node{InContainer: true})
		if err != nil || sp.Backend != (Backend{Kind: "php", Version: "74", Handler: "container"}) {
			t.Fatalf("%s: %+v %v", mode, sp.Backend, err)
		}
	}
	sp, err := SpecFor(s, nil, Node{InContainer: true, App: "api"})
	if err != nil || sp.Backend != (Backend{Kind: "container_app", App: "api"}) {
		t.Fatalf("%+v %v", sp.Backend, err)
	}
	// an app named for a site of an account not moved is not used
	s.PHPMode = "php_mode_lsapi"
	if sp, _ := SpecFor(s, nil, Node{App: "api"}); sp.Backend.Handler != "lsapi" {
		t.Fatalf("%+v", sp.Backend)
	}
	b, _ := json.Marshal(Backend{Kind: "container_app", App: "api"})
	if string(b) != `{"kind":"container_app","app":"api"}` {
		t.Fatal(string(b))
	}
}
