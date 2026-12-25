package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/ispfuncs"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func TestListenMustBeLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:1600":    true,
		"[::1]:1600":        true,
		"0.0.0.0:1600":      false,
		"203.0.113.10:1600": false, // TEST-NET-3 (RFC 5737)
		":1600":             false,
		"localhost:1600":    false, // names are not trusted to resolve to loopback
	} {
		t.Setenv("ANVIS_LISTEN", addr)
		t.Setenv("ANVIS_ALLOW_PUBLIC_LISTEN", "")
		_, err := loadConfig()
		if (err == nil) != ok {
			t.Errorf("%s: err=%v, want ok=%v", addr, err, ok)
		}
	}
	t.Setenv("ANVIS_LISTEN", "0.0.0.0:1600")
	t.Setenv("ANVIS_ALLOW_PUBLIC_LISTEN", "1")
	if _, err := loadConfig(); err != nil {
		t.Fatalf("explicit opt-in refused: %v", err)
	}
}

func TestBadLogLevel(t *testing.T) {
	t.Setenv("ANVIS_LISTEN", "127.0.0.1:1600")
	t.Setenv("ANVIS_LOG_LEVEL", "loud")
	if _, err := loadConfig(); err == nil {
		t.Fatal("accepted a bad log level")
	}
}

func TestMySQLQueryLimit(t *testing.T) {
	t.Setenv("ANVIS_LISTEN", "127.0.0.1:1600")
	for v, want := range map[string]int{"": 0, "off": 0, "0": 0, "300": 300, "10": 10} {
		t.Setenv("ANVIS_MYSQL_QUERY_LIMIT", v)
		c, err := loadConfig()
		if err != nil || c.mysqlQueryLimit != want {
			t.Errorf("%q: %d %v", v, c.mysqlQueryLimit, err)
		}
	}
	for _, v := range []string{"5", "99999", "5m", "-1"} {
		t.Setenv("ANVIS_MYSQL_QUERY_LIMIT", v)
		if _, err := loadConfig(); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}

func testMux() http.Handler {
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		panic(err)
	}
	return newMux(slog.New(slog.NewTextHandler(io.Discard, nil)), st, ispfuncs.NewPHPInventory())
}

func TestHealthz(t *testing.T) {
	w := httptest.NewRecorder()
	testMux().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestIspmgrDeniesUnknownLogins(t *testing.T) {
	form := url.Values{"func": {"user"}, "out": {"json"}, "authinfo": {"root:anything"}}
	r := httptest.NewRequest(http.MethodPost, "/ispmgr", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	testMux().ServeHTTP(w, r)
	// refused as "auth" — not "missed": the function list is not revealed anonymously
	if !strings.Contains(w.Body.String(), `"$type":"auth"`) {
		t.Fatalf("expected an auth refusal, got %s", w.Body)
	}
}

func TestSiteSettings(t *testing.T) {
	t.Setenv("ANVIS_LISTEN", "127.0.0.1:1600")
	for _, tc := range []struct {
		ip, home string
		ok       bool
	}{
		{"", "", true}, {"203.0.113.7", "/var/www/", true}, {"2001:db8::1", "/home", true},
		{"not-an-ip", "", false}, {"", "relative", false}, {"", "/var/../etc", false},
	} {
		t.Setenv("ANVIS_SITE_IP", tc.ip)
		t.Setenv("ANVIS_HOME_BASE", tc.home)
		if tc.home == "" {
			os.Unsetenv("ANVIS_HOME_BASE")
		}
		c, err := loadConfig()
		if (err == nil) != tc.ok {
			t.Errorf("%q %q: %v", tc.ip, tc.home, err)
		}
		if err == nil && (c.homeBase == "" || strings.HasSuffix(c.homeBase, "/")) {
			t.Errorf("home base %q", c.homeBase)
		}
	}
}

func TestACMESettings(t *testing.T) {
	t.Setenv("ANVIS_LISTEN", "127.0.0.1:1600")
	for _, tc := range []struct {
		dir, webroot string
		ok           bool
	}{
		{"", "", true}, {"off", "", true}, {"https://pebble:14000/dir", "/srv/acme", true},
		{"http://ca.example/dir", "", false}, {"", "relative/dir", false},
	} {
		t.Setenv("ANVIS_ACME_DIRECTORY", tc.dir)
		t.Setenv("ANVIS_ACME_WEBROOT", tc.webroot)
		c, err := loadConfig()
		if (err == nil) != tc.ok {
			t.Errorf("%q %q: %v", tc.dir, tc.webroot, err)
		}
		if err == nil && tc.dir == "" && c.acmeDir != "https://acme-v02.api.letsencrypt.org/directory" {
			t.Errorf("default directory %q", c.acmeDir)
		}
	}
	// the worker refuses a webroot that does not exist, at start-up rather than at the
	// first order
	c := config{acmeDir: "https://pebble:14000/dir", acmeWebroot: "/nonexistent/acme", acmeKey: "/tmp/k"}
	if _, err := c.certWorker(nil); err == nil {
		t.Error("missing webroot accepted")
	}
	c.acmeWebroot = t.TempDir()
	if w, err := c.certWorker(nil); err != nil || w.Probe == nil || w.Issuer == nil {
		t.Errorf("%v %v", w, err)
	}
	c.acmeNoProbe = true
	if w, _ := c.certWorker(nil); w.Probe != nil {
		t.Error("ANVIS_ACME_PROBE=off ignored")
	}
}

func TestDBAdminIsServedAndClosedWithoutASession(t *testing.T) {
	w := httptest.NewRecorder()
	testMux().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/mancgi/dbadmin?elid=a_b-%3EMySQL", nil))
	if w.Code != http.StatusForbidden || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestSpool(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spool")
	if err := prepareSpool(dir); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(dir); st.Mode().Perm() != 0o700 {
		t.Errorf("mode %v", st.Mode())
	}
	old, fresh := filepath.Join(dir, "dlold0123456789abcdef"), filepath.Join(dir, "dlnew0123456789abcdef")
	_ = os.WriteFile(old, []byte("x"), 0o600)
	_ = os.WriteFile(fresh, []byte("x"), 0o600)
	_ = os.Chtimes(old, time.Now().Add(-2*SpoolMaxAge), time.Now().Add(-2*SpoolMaxAge))
	if n := cleanSpool(dir, time.Now().Add(-SpoolMaxAge)); n != 1 {
		t.Errorf("removed %d", n)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a file in use was removed")
	}
	file := filepath.Join(t.TempDir(), "f")
	_ = os.WriteFile(file, nil, 0o600)
	if err := prepareSpool(file); err == nil {
		t.Error("a file taken for the spool")
	}
	t.Setenv("ANVIS_SPOOL", "relative/dir")
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "ANVIS_SPOOL") {
		t.Errorf("relative spool: %v", err)
	}
	t.Setenv("ANVIS_SPOOL", "off")
	if c, err := loadConfig(); err != nil || c.spool != "off" {
		t.Errorf("off: %v %q", err, c.spool)
	}
}

func TestTrustedProxies(t *testing.T) {
	t.Setenv("ANVIS_TRUSTED_PROXIES", "172.17.0.1, 10.0.0.0/8")
	c, err := loadConfig()
	if err != nil || len(c.proxies) != 2 || !c.proxies[1].Contains(netip.MustParseAddr("10.9.9.9")) {
		t.Fatal(c.proxies, err)
	}
	t.Setenv("ANVIS_TRUSTED_PROXIES", "not an address")
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "ANVIS_TRUSTED_PROXIES") {
		t.Fatal(err)
	}
	t.Setenv("ANVIS_TRUSTED_PROXIES", "")
	if c, _ := loadConfig(); len(c.proxies) != 2 || !c.proxies[0].Contains(netip.MustParseAddr("127.0.0.1")) {
		t.Fatal("default", c.proxies)
	}
}

func TestProxySocket(t *testing.T) {
	t.Setenv("ANVIS_TRUSTED_PROXIES", "")
	t.Setenv("ANVIS_PROXY_SOCKET", "/run/anvisd/http.sock")
	t.Setenv("ANVIS_PROXY_USER", "4242")
	c, err := loadConfig()
	if err != nil || c.proxySocket != "/run/anvisd/http.sock" || c.proxyUID != 4242 {
		t.Fatal(c.proxySocket, c.proxyUID, err)
	}
	if c.proxies == nil || len(c.proxies) != 0 {
		t.Fatal("with the proxy's socket, TCP believes no one's X-Real-IP:", c.proxies)
	}
	t.Setenv("ANVIS_TRUSTED_PROXIES", "10.0.0.0/8")
	if c, _ := loadConfig(); len(c.proxies) != 1 {
		t.Fatal("an explicit list stays", c.proxies)
	}
	t.Setenv("ANVIS_PROXY_USER", "no-such-user-here")
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "ANVIS_PROXY_USER") {
		t.Fatal(err)
	}
	t.Setenv("ANVIS_PROXY_USER", "4242")
	t.Setenv("ANVIS_PROXY_SOCKET", "run/http.sock")
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "ANVIS_PROXY_SOCKET") {
		t.Fatal(err)
	}
}

func TestNameServers(t *testing.T) {
	t.Setenv("ANVIS_DNS_NS", "NS1.example.net., ns2.example.net")
	c, err := loadConfig()
	if err != nil || len(c.nameServers) != 2 || c.nameServers[0] != "ns1.example.net" || c.nameServers[1] != "ns2.example.net" {
		t.Fatal(c.nameServers, err)
	}
	t.Setenv("ANVIS_DNS_NS", "ns1.example.net,bad_name")
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "ANVIS_DNS_NS") {
		t.Fatal(err)
	}
	t.Setenv("ANVIS_DNS_NS", "")
	if c, _ := loadConfig(); c.nameServers != nil {
		t.Fatal("default", c.nameServers)
	}
}
