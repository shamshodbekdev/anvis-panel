package xosting

import (
	"context"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
)

// The platform gives every hosting a free address under its zone (xsN.xosting.net). A
// customer who makes one of them a site or an alias takes another customer's address (the
// next order then has no site) and spends the zone's Let's Encrypt allowance. So for
// accounts acting below the administrator level (also through su=) a name under the zone
// is refused, unless the edited site already answers to it (its own free address, sent
// again on every edit). Administrators — the platform creating hosting — are not checked.

func (x *Ext) zone() string {
	if x.Zone != "" {
		return strings.ToLower(x.Zone)
	}
	return "xosting.net"
}

func (x *Ext) zoneGuard(next ispmgr.Handler) ispmgr.Handler {
	return func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		if c.Acting.Level >= ispmgr.LevelAdmin || !c.Req.Submit {
			return next(ctx, c)
		}
		zone := x.zone()
		names := strings.FieldsFunc(strings.ToLower(c.Req.Get("name")+" "+c.Req.Get("aliases")),
			func(r rune) bool { return r == ' ' || r == ',' || r == '\t' || r == '\n' })
		var current map[string]bool
		for _, n := range names {
			n = strings.TrimSuffix(n, ".")
			if n != zone && !strings.HasSuffix(n, "."+zone) {
				continue
			}
			if current == nil {
				current = x.namesOf(ctx, c)
			}
			if current[n] {
				continue
			}
			return nil, ispmgr.ErrValue("name", n, n+": addresses under "+zone+
				" are given by the platform with each hosting and may belong to another customer. Use your own domain.")
		}
		return next(ctx, c)
	}
}

// namesOf: the names the edited site (elid) answers to now, when it is the acting account's
func (x *Ext) namesOf(ctx context.Context, c *ispmgr.Call) map[string]bool {
	out := map[string]bool{}
	elid := c.Req.ElID
	if elid == "" {
		return out
	}
	st, err := x.Store.Site(ctx, strings.ToLower(elid))
	if err != nil || st.Account != c.Acting.Name {
		return out
	}
	out[strings.ToLower(st.Name)] = true
	for _, a := range st.Aliases {
		out[strings.ToLower(a)] = true
	}
	return out
}

// zoneDeleteGuard: the free address comes with the hosting and goes with it. A customer who
// deleted it could not add it back (zoneGuard refuses names under the zone), so below the
// administrator level a site under the zone is not deleted: it can be suspended, and the
// customer's own domain added next to it. The platform (an administrator) still deletes it,
// with the account when the hosting ends.
func (x *Ext) zoneDeleteGuard(next ispmgr.Handler) ispmgr.Handler {
	return func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		if c.Acting.Level >= ispmgr.LevelAdmin {
			return next(ctx, c)
		}
		zone := x.zone()
		for _, n := range strings.Split(c.Req.ElID, ",") {
			n = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(n)), ".")
			if n == zone || strings.HasSuffix(n, "."+zone) {
				return nil, ispmgr.ErrValue("elid", n, n+": the free address under "+zone+
					" comes with the hosting and cannot be deleted; suspend it if it should not answer, or add your own domain.")
			}
		}
		return next(ctx, c)
	}
}
