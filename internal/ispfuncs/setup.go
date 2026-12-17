package ispfuncs

import (
	"context"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
)

// The first-run setup of a server (administrators): what is done and what is left —
// the panel's name, the name servers of hosted zones, a first plan, two-factor sign-in
// of the administrator. Name servers set here replace ANVIS_DNS_NS.

const (
	metaNameServers = "dns.ns"
	metaSetupDone   = "setup.done"
)

// nameServers: the server's name servers for new zones (the setting, else the start-up
// configuration).
func (f *Funcs) nameServers(ctx context.Context) []string {
	if f.Store != nil {
		if v := f.Store.Meta(ctx, metaNameServers); v != "" {
			return strings.Fields(v)
		}
	}
	return f.DNS.NameServers
}

func (f *Funcs) registerSetup(srv *ispmgr.Server) {
	srv.Handle("setup", f.setup)
}

func (f *Funcs) setup(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	if !isAdmin(c.Acting) || c.Acting.Name != c.Caller.Name {
		return nil, ispmgr.ErrAccess("setup")
	}
	if c.Req.Submit {
		defer func() { f.audit(ctx, c, "setup", "", nil, err) }()
		p := c.Req.Params
		if _, ok := p["ns"]; ok {
			var list []string
			for _, n := range strings.FieldsFunc(p.Get("ns"), func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
				a, _, ok := siteName(n, false)
				if !ok {
					return nil, ispmgr.ErrValueAs("ns", "Name servers", n, "A host name such as ns1.example.com")
				}
				list = append(list, a)
			}
			if len(list) == 1 || len(list) > 6 {
				return nil, ispmgr.ErrValueAs("ns", "Name servers", p.Get("ns"), "Two to six name servers")
			}
			if err := f.Store.SetMeta(ctx, metaNameServers, strings.Join(list, " ")); err != nil {
				return nil, err
			}
		}
		if v := p.Get("done"); v == "on" || v == "off" {
			if err := f.Store.SetMeta(ctx, metaSetupDone, map[string]string{"on": "on", "off": ""}[v]); err != nil {
				return nil, err
			}
		}
		return ispmgr.Done("setup"), nil
	}
	brand, _ := f.Store.BrandOf(ctx, "")
	presets, err := f.Store.Presets(ctx)
	if err != nil {
		return nil, err
	}
	plan := false
	for _, pr := range presets {
		plan = plan || pr.Level == ispmgr.LevelUser
	}
	totp, _ := f.Store.TOTPEnabled(ctx, c.Caller.Name)
	ns := f.nameServers(ctx)
	return ispmgr.Form("setup",
		ispmgr.Field{Key: "name", Val: s(brand.Name)},
		ispmgr.Field{Key: "ns", Val: s(strings.Join(ns, " "))},
		ispmgr.Field{Key: "site_ip", Val: s(f.SiteIP)},
		ispmgr.Field{Key: "step_name", Val: onOff(brand.Name != "")},
		ispmgr.Field{Key: "step_ns", Val: onOff(len(ns) > 0)},
		ispmgr.Field{Key: "step_plan", Val: onOff(plan)},
		ispmgr.Field{Key: "step_totp", Val: onOff(totp)},
		ispmgr.Field{Key: "done", Val: onOff(f.Store.Meta(ctx, metaSetupDone) == "on")},
	), nil
}
