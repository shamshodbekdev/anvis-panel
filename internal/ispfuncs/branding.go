package ispfuncs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// The panel's look: the server's own brand and each reseller's (white label: its name,
// colour, logo and the domain its clients open the panel at).

// MaxLogoBytes caps a logo.
const MaxLogoBytes = 256 << 10

var brandColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func (f *Funcs) registerBranding(srv *ispmgr.Server) {
	srv.Handle("branding", f.brandingGet)
	srv.Handle("branding.edit", f.brandingEdit)
}

// logoType: PNG, JPEG or WebP by their first bytes; anything else (SVG included: it can
// carry scripts) is refused.
func logoType(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		return "image/jpeg"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

// effectiveBrand: what the caller's panel looks like — a reseller's own brand, a
// reseller's client's that reseller's, else the server's.
func (f *Funcs) effectiveBrand(ctx context.Context, p ispmgr.Principal) store.Brand {
	owner := ""
	switch {
	case isReseller(p):
		owner = p.Name
	case !isAdmin(p) && p.Owner != "":
		owner = p.Owner
	}
	if owner != "" {
		if b, err := f.Store.BrandOf(ctx, owner); err == nil {
			return b
		}
	}
	b, _ := f.Store.BrandOf(ctx, "")
	return b
}

func logoURL(b store.Brand) string {
	if len(b.Logo) == 0 {
		return ""
	}
	return "/brand/logo?o=" + url.QueryEscape(b.Owner) + "&v=" + strconv.FormatInt(b.Updated, 10)
}

// brandingGet: the caller's look (elid: staff reading a reseller's own record, "" the server's).
func (f *Funcs) brandingGet(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	b := f.effectiveBrand(ctx, c.Acting)
	editable := ""
	switch {
	case isAdmin(c.Acting):
		editable = "server"
		if _, ok := c.Req.Params["elid"]; ok {
			r, err := f.reseller(ctx, c.Req.ElID)
			if c.Req.ElID != "" && err != nil {
				return nil, err
			}
			b, _ = f.Store.BrandOf(ctx, r.Name)
			b.Owner, editable = r.Name, r.Name
		}
	case isReseller(c.Acting):
		editable = c.Acting.Name
	}
	return ispmgr.Form("branding",
		ispmgr.Field{Key: "owner", Val: s(b.Owner)}, ispmgr.Field{Key: "name", Val: s(b.Name)},
		ispmgr.Field{Key: "color", Val: s(b.Color)}, ispmgr.Field{Key: "domain", Val: s(b.Domain)},
		ispmgr.Field{Key: "logo", Val: s(logoURL(b))}, ispmgr.Field{Key: "editable", Val: s(editable)},
	), nil
}

func (f *Funcs) brandingEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	owner := ""
	switch {
	case isAdmin(c.Acting):
		if c.Req.ElID != "" {
			r, err := f.reseller(ctx, c.Req.ElID)
			if err != nil {
				return nil, err
			}
			owner = r.Name
		}
	case isReseller(c.Acting):
		owner = c.Acting.Name
	default:
		return nil, ispmgr.ErrAccess("branding")
	}
	if !c.Req.Submit {
		return f.brandingGet(ctx, c)
	}
	defer func() { f.audit(ctx, c, "branding.edit", owner, nil, err) }()
	p := c.Req.Params
	b, _ := f.Store.BrandOf(ctx, owner)
	b.Owner = owner
	if _, ok := p["name"]; ok {
		b.Name = strings.TrimSpace(p.Get("name"))
		if utf8.RuneCountInString(b.Name) > 40 || strings.ContainsFunc(b.Name, func(r rune) bool { return r < ' ' }) {
			return nil, ispmgr.ErrValueAs("name", "Name", b.Name, "One line of up to 40 characters")
		}
	}
	if _, ok := p["color"]; ok {
		b.Color = strings.ToLower(strings.TrimSpace(p.Get("color")))
		if b.Color != "" && !brandColor.MatchString(b.Color) {
			return nil, ispmgr.ErrValueAs("color", "Colour", b.Color, "#rrggbb")
		}
	}
	if _, ok := p["domain"]; ok {
		if owner == "" && strings.TrimSpace(p.Get("domain")) != "" {
			return nil, ispmgr.ErrValueAs("domain", "Domain", p.Get("domain"), "The server's panel answers at every name")
		}
		b.Domain = ""
		if raw := strings.TrimSpace(p.Get("domain")); raw != "" {
			d, _, ok := siteName(raw, false)
			if !ok {
				return nil, ispmgr.ErrValueAs("domain", "Domain", raw, "")
			}
			b.Domain = d
		}
	}
	if p.Get("logo_delete") == "on" {
		b.Logo, b.LogoType = nil, ""
	}
	if up := c.Req.Upload; up != nil {
		data, err := io.ReadAll(io.LimitReader(up.Body, MaxLogoBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > MaxLogoBytes {
			return nil, ispmgr.ErrValueAs("logo", "Logo", up.Name, "At most 256 KiB")
		}
		t := logoType(data)
		if t == "" {
			return nil, ispmgr.ErrValueAs("logo", "Logo", up.Name, "A PNG, JPEG or WebP picture")
		}
		b.Logo, b.LogoType = data, t
	}
	b.Updated = f.now().Unix()
	if err := f.Store.SetBrand(ctx, b); err != nil {
		if errors.Is(err, store.ErrExists) {
			return nil, ispmgr.ErrExistsAs("domain", "Domain", b.Domain)
		}
		return nil, err
	}
	return ispmgr.Done("branding.edit"), nil
}

// BrandHTTP serves the look before sign-in: /brand.json (by the name the panel was
// opened at: a reseller's domain, else the server's brand) and /brand/logo.
type BrandHTTP struct {
	Store *store.Store
}

func (h *BrandHTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	ctx := r.Context()
	if r.URL.Path == "/brand/logo" {
		b, err := h.Store.BrandOf(ctx, r.URL.Query().Get("o"))
		if err != nil || len(b.Logo) == 0 || logoType(b.Logo) == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", logoType(b.Logo))
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(b.Logo)
		return
	}
	host := strings.ToLower(r.Host)
	if h2, _, err := net.SplitHostPort(host); err == nil {
		host = h2
	}
	b, err := h.Store.BrandByDomain(ctx, strings.TrimSuffix(host, "."))
	if err != nil {
		b, _ = h.Store.BrandOf(ctx, "")
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	_ = json.NewEncoder(w).Encode(map[string]string{"name": b.Name, "color": b.Color, "logo": logoURL(b)})
}
