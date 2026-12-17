package ispfuncs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

var pngLogo = []byte("\x89PNG\r\n\x1a\n" + strings.Repeat("x", 100))

func brandJSON(t *testing.T, st *store.Store, host string) map[string]string {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/brand.json", nil)
	r.Host = host
	w := httptest.NewRecorder()
	(&BrandHTTP{Store: st}).ServeHTTP(w, r)
	var out map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err, w.Body.String())
	}
	return out
}

func TestBranding(t *testing.T) {
	ctx := context.Background()
	e := newWriteEnv(t)
	// the server's look, by staff
	if d := e.call(t, admin(), "branding.edit", url.Values{"sok": {"ok"}, "name": {"Host Panel"}, "color": {"#0EA5E9"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if b := brandJSON(t, e.st, "anything.example:1600"); b["name"] != "Host Panel" || b["color"] != "#0ea5e9" || b["logo"] != "" {
		t.Fatal(b)
	}
	if d := e.call(t, admin(), "branding.edit", url.Values{"sok": {"ok"}, "domain": {"panel.uz"}}); errOf(d) != "value/domain" {
		t.Error("a domain for the server's look", errOf(d))
	}

	// a reseller's own: name, colour, a logo and its domain
	r := "res1:res1 pw"
	if d := uploadTo(t, e, r, "branding.edit", url.Values{"sok": {"ok"}, "name": {"Res Host"}, "color": {"#16a34a"},
		"domain": {"Panel.ResHost.UZ"}}, "logo.png", pngLogo); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	b := brandJSON(t, e.st, "panel.reshost.uz")
	if b["name"] != "Res Host" || !strings.HasPrefix(b["logo"], "/brand/logo?o=res1&v=") {
		t.Fatal("by the reseller's domain", b)
	}
	if b := brandJSON(t, e.st, "other.uz"); b["name"] != "Host Panel" {
		t.Fatal("another name gets the server's look", b)
	}
	// the logo, as it was sent, never sniffed
	w := httptest.NewRecorder()
	(&BrandHTTP{Store: e.st}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, b["logo"], nil))
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
		w.Body.String() != string(pngLogo) {
		t.Fatal(w.Code, w.Header())
	}
	// its clients see it after signing in; staff see the server's
	get := func(auth string) string {
		return formValue(e.call(t, auth, "branding", nil), "name")
	}
	if got := get("uxs1:uxs1 pw"); got != "Host Panel" {
		t.Error("the provider's client:", got)
	}
	if _, err := e.st.UpdateAccount(ctx, "custom", func(a *store.Account) error { a.Owner = "res1"; return nil }); err != nil {
		t.Fatal(err)
	}
	if got := get("custom:custom pw"); got != "Res Host" {
		t.Error("the reseller's client:", got)
	}
	if got := get(r); got != "Res Host" {
		t.Error("the reseller:", got)
	}

	// refused: SVG (scripts), a domain another reseller has, a bad colour, a hosting account
	if d := uploadTo(t, e, r, "branding.edit", url.Values{"sok": {"ok"}}, "x.svg", []byte("<svg onload=alert(1)>")); errOf(d) != "value/logo" {
		t.Error("an SVG logo", errOf(d))
	}
	if d := uploadTo(t, e, r, "branding.edit", url.Values{"sok": {"ok"}}, "big.png", append(pngLogo, make([]byte, MaxLogoBytes)...)); errOf(d) != "value/logo" {
		t.Error("a logo over 256 KiB", errOf(d))
	}
	if err := e.st.CreateAccount(ctx, store.Account{Name: "res2", Level: ispmgr.LevelReseller, Active: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetPanelPassword(ctx, "res2", "res2 password"); err != nil {
		t.Fatal(err)
	}
	if d := e.call(t, "res2:res2 password", "branding.edit", url.Values{"sok": {"ok"}, "domain": {"panel.reshost.uz"}}); errOf(d) != "exists/domain" {
		t.Error("a domain taken", errOf(d))
	}
	if d := e.call(t, r, "branding.edit", url.Values{"sok": {"ok"}, "color": {"red"}}); errOf(d) != "value/color" {
		t.Error(errOf(d))
	}
	if d := e.call(t, "uxs1:uxs1 pw", "branding.edit", url.Values{"sok": {"ok"}, "name": {"x"}}); errOf(d) != "access/branding" {
		t.Error("a hosting account edits a look", errOf(d))
	}
	// staff may edit a reseller's
	if d := e.call(t, admin(), "branding.edit", url.Values{"sok": {"ok"}, "elid": {"res1"}, "logo_delete": {"on"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if b := brandJSON(t, e.st, "panel.reshost.uz"); b["logo"] != "" || b["name"] != "Res Host" {
		t.Error("logo removed, the rest kept", b)
	}
}
