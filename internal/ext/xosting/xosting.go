// Package xosting holds the functions that only the xosting.net platform uses. They were a
// plugin of the previous panel; here they are an extension that a server enables with
// configuration, so the core of AnvisPanel stays free of company-specific behaviour.
//
//   - xosting.apply_limits (elid=<account> [clear=yes]) — the per-plan file-count limit.
//   - xosting.release_mysql (elid=<account>) — frees the account's MySQL connections before it is deleted.
//   - the zone guard around webdomain.edit: a customer may not make a name under the
//     platform's zone (free addresses, xsN.xosting.net) a site or an alias (zone.go).
package xosting

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/ispfuncs"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// Ext is the xosting.net extension.
type Ext struct {
	Store      *store.Store
	Agent      ispfuncs.NodeAgent
	QuotaMount string
	// Inodes: file-count limit per preset (plans.tsv, "-" = unlimited → 0).
	Inodes map[string]uint64
	// PerGB: for a reseller on one of these presets, its clients get this many files per
	// GB of their disk (resellers.tsv), at least MinClientInodes.
	PerGB map[string]uint64
	// Zone: names under it are handed out by the platform (default xosting.net).
	Zone string
}

// MinClientInodes is the floor for a reseller client's file count.
const MinClientInodes = 30000

// Register adds the extension's functions.
func (x *Ext) Register(srv *ispmgr.Server) {
	srv.Handle("xosting.apply_limits", x.applyLimits)
	srv.Handle("xosting.release_mysql", x.releaseMySQL)
	if !srv.Wrap("webdomain.edit", x.zoneGuard) {
		panic("xosting: webdomain.edit must be registered before the extension")
	}
	if !srv.Wrap("webdomain.delete", x.zoneDeleteGuard) {
		panic("xosting: webdomain.delete must be registered before the extension")
	}
}

// LoadTSV reads a plans/resellers table: name in the first column, the value in the last;
// comment lines start with "#", "-" means unlimited (0).
func LoadTSV(r io.Reader) (map[string]uint64, error) {
	out := map[string]uint64{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		last := f[len(f)-1]
		if last == "-" {
			out[f[0]] = 0
			continue
		}
		n, err := strconv.ParseUint(last, 10, 64)
		if err != nil {
			return nil, errors.New("bad value for " + f[0] + ": " + last)
		}
		out[f[0]] = n
	}
	return out, sc.Err()
}

// LoadTSVFile is LoadTSV of a file ("" = none).
func LoadTSVFile(path string) (map[string]uint64, error) {
	if path == "" {
		return map[string]uint64{}, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return LoadTSV(f)
}

func (x *Ext) mount() string {
	if x.QuotaMount != "" {
		return x.QuotaMount
	}
	return "/"
}

// inodesFor: the account's own limit_inodes, else its reseller's per-GB rule, else its plan.
func (x *Ext) inodesFor(ctx context.Context, a store.Account) (uint64, bool) {
	if v := strings.TrimSpace(a.Limits["limit_inodes"]); v != "" {
		n, err := strconv.ParseUint(v, 10, 64)
		return n, err == nil
	}
	if a.Owner != "" {
		if r, err := x.Store.Account(ctx, a.Owner); err == nil {
			if per, ok := x.PerGB[r.Preset]; ok {
				mb, _ := strconv.ParseFloat(a.Limits["limit_quota"], 64)
				if mb <= 0 {
					mb = 1024
				}
				return max(uint64(mb)*per/1024, MinClientInodes), true
			}
		}
	}
	n, ok := x.Inodes[a.Preset]
	return n, ok
}

func (x *Ext) applyLimits(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if c.Acting.Level < ispmgr.LevelAdmin {
		return nil, ispmgr.ErrAccess("xosting.apply_limits is for administrators only")
	}
	name := c.Req.ElID
	a, err := x.Store.Account(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ispmgr.ErrMissedAs("elid", "", name)
	}
	if err != nil {
		return nil, err
	}
	if x.Agent == nil {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent is not configured"}
	}
	q, err := x.Agent.GetQuota(ctx, name, x.mount())
	if err != nil {
		return nil, &ispmgr.Error{Type: ispmgr.TypeExists, Object: "quota", Msg: "inode limit not applied: " + err.Error()}
	}
	want := uint64(0)
	if c.Req.Params.Get("clear") != "yes" {
		n, ok := x.inodesFor(ctx, a)
		if !ok { // a custom preset: not this extension's to manage
			return done(name, q.InodeHard), nil
		}
		want = n
	}
	if q.InodeHard != want {
		if err := x.Agent.SetQuota(ctx, name, x.mount(), q.BlockHardKB, want); err != nil {
			return nil, &ispmgr.Error{Type: ispmgr.TypeExists, Object: "quota", Msg: "inode limit not applied: " + err.Error()}
		}
	}
	return done(name, want), nil
}

func done(name string, inodes uint64) *ispmgr.Doc {
	return ispmgr.Done("xosting.apply_limits").
		Set("account", ispmgr.S(name)).Set("inodes", ispmgr.S(strconv.FormatUint(inodes, 10)))
}

// releaser is the part of the node agent that frees an account's MySQL connections.
type releaser interface {
	ReleaseDBs(ctx context.Context, account string) (agent.DBRelease, error)
}

// releaseMySQL lifts MySQL Governor's hold on the account (where the node has Governor)
// and ends its MySQL connections, so deleting the account does not wait on its queries.
// The answer has the previous plugin's fields: account, mysql_users, restricted, killed.
func (x *Ext) releaseMySQL(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if c.Acting.Level < ispmgr.LevelAdmin {
		return nil, ispmgr.ErrAccess("xosting.release_mysql is for administrators only")
	}
	name := c.Req.ElID
	if _, err := x.Store.Account(ctx, name); errors.Is(err, store.ErrNotFound) {
		return nil, ispmgr.ErrMissedAs("elid", "", name)
	} else if err != nil {
		return nil, err
	}
	r, ok := x.Agent.(releaser)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot manage databases"}
	}
	res, err := r.ReleaseDBs(ctx, name)
	if err != nil {
		return nil, err
	}
	return ispmgr.Done("xosting.release_mysql").Set("account", ispmgr.S(name)).
		Set("mysql_users", ispmgr.S(strings.Join(res.Users, " "))).
		Set("restricted", ispmgr.S(map[bool]string{true: "yes", false: "no"}[res.Governor])).
		Set("killed", ispmgr.S(strconv.Itoa(res.Killed))), nil
}
