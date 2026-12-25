package ispfuncs

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// A reseller (level 24) exists only in the panel: no system user, no home, no sites of
// its own. It creates its own clients (hosting accounts it owns), and its preset caps
// what those clients are given together. Suspending, resuming or deleting a reseller
// does the same to all of its clients.

// resellerTotals: the reseller limits that cap the sum of the clients' limits
// (limit_users caps how many clients there are).
var resellerTotals = []string{"limit_users", "limit_quota", "limit_webdomains", "limit_emails", "limit_db"}

// resellerCaps are per client, not summed: the reseller's own value is the most it may give
// one client (CPU %, memory, processes, I/O, entry processes).
var resellerCaps = []string{"limit_cl_cpu", "limit_cl_pmem", "limit_cl_nproc", "limit_cl_io", "limit_cl_maxentryprocs"}

func (f *Funcs) registerResellers(srv *ispmgr.Server) {
	srv.Handle("reseller", f.resellerList)
	srv.Handle("reseller.edit", f.resellerEdit)
	srv.Handle("reseller.suspend", f.resellerActive(false))
	srv.Handle("reseller.resume", f.resellerActive(true))
	srv.Handle("reseller.delete", f.resellerDelete)
}

func (f *Funcs) resellerList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if !isAdmin(c.Acting) {
		return nil, ispmgr.ErrAccess("reseller")
	}
	all, err := f.Store.Accounts(ctx, store.AccountFilter{MaxLevel: ispmgr.LevelAdmin})
	if err != nil {
		return nil, err
	}
	rows := []ispmgr.Elem{}
	for _, r := range all {
		if r.Level != ispmgr.LevelReseller {
			continue
		}
		clients, used := 0, map[string]float64{}
		var diskUsed float64
		for _, a := range all {
			if a.Owner != r.Name || a.Level != ispmgr.LevelUser {
				continue
			}
			clients++
			diskUsed += a.QuotaUsedMB
			for _, k := range resellerTotals[1:] {
				used[k] += limitValue(a.Limits[k])
			}
		}
		row := ispmgr.Elem{
			{Key: "name", Val: s(r.Name)}, {Key: "active", Val: onOff(r.Active)},
			{Key: "fullname", Val: s(r.Fullname)}, {Key: "preset", Val: s(r.Preset)},
			{Key: "clients", Val: s(strconv.Itoa(clients))}, {Key: "quota_used", Val: num(math.Floor(diskUsed))},
		}
		for _, k := range resellerTotals {
			row = append(row, ispmgr.Field{Key: k, Val: s(r.Limits[k])})
		}
		for _, k := range resellerTotals[1:] {
			row = append(row, ispmgr.Field{Key: "given_" + strings.TrimPrefix(k, "limit_"), Val: num(used[k])})
		}
		rows = append(rows, row)
	}
	return ispmgr.List("reseller", rows), nil
}

// limitValue: a client's limit as a number; "" (unlimited) is +Inf.
func limitValue(v string) float64 {
	v = strings.TrimSpace(v)
	if v == "" {
		return math.Inf(1)
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return math.Inf(1)
	}
	return n
}

// resellerRoom checks that the reseller's clients, with client given limits (a new
// client when it has no account yet), stay within the reseller's totals.
func (f *Funcs) resellerRoom(ctx context.Context, reseller, client string, limits store.Limits) error {
	r, err := f.Store.Account(ctx, reseller)
	if err != nil {
		return err
	}
	owner := reseller
	clients, err := f.Store.Accounts(ctx, store.AccountFilter{Owner: &owner, MaxLevel: ispmgr.LevelReseller})
	if err != nil {
		return err
	}
	count, sum := 1, map[string]float64{}
	for _, k := range resellerTotals[1:] {
		sum[k] = limitValue(limits[k])
	}
	for _, a := range clients {
		if a.Name == client {
			continue
		}
		count++
		for _, k := range resellerTotals[1:] {
			sum[k] += limitValue(a.Limits[k])
		}
	}
	sum["limit_users"] = float64(count)
	for _, k := range resellerTotals {
		total := strings.TrimSpace(r.Limits[k])
		if total == "" {
			continue // unlimited
		}
		max, _ := strconv.ParseFloat(total, 64)
		if sum[k] > max {
			given := "unlimited"
			if !math.IsInf(sum[k], 1) {
				given = strconv.FormatFloat(sum[k], 'f', -1, 64)
			}
			return ispmgr.ErrLimitAs(k, fmt.Sprintf(
				"Limit exceeded: the reseller %s may give its clients %s in all (%s), this would make it %s", reseller, total, k, given))
		}
	}
	return nil
}

// resellerCapsHold checks the per-client limits a reseller asks for (asked: what the request
// sets) against the reseller's own: none may be larger, nor unlimited when the reseller's is not.
func (f *Funcs) resellerCapsHold(ctx context.Context, reseller string, asked store.Limits) error {
	r, err := f.Store.Account(ctx, reseller)
	if err != nil {
		return err
	}
	for _, k := range resellerCaps {
		v, set := asked[k]
		top := strings.TrimSpace(r.Limits[k])
		if !set || top == "" {
			continue
		}
		max, err := strconv.ParseFloat(top, 64)
		if err != nil {
			continue
		}
		if limitValue(v) > max {
			return ispmgr.ErrValue(k, v, fmt.Sprintf(
				"The value is too large: the reseller %s may give a client at most %s", reseller, top))
		}
	}
	return nil
}

func (f *Funcs) resellerEdit(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if !isAdmin(c.Acting) {
		return nil, ispmgr.ErrAccess("reseller")
	}
	if c.Req.ElID == "" {
		if !c.Req.Submit {
			return ispmgr.Form("reseller.edit", ispmgr.Field{Key: "name"}, ispmgr.Field{Key: "passwd"},
				ispmgr.Field{Key: "confirm"}, ispmgr.Field{Key: "preset"}), nil
		}
		return f.resellerCreate(ctx, c)
	}
	r, err := f.reseller(ctx, c.Req.ElID)
	if err != nil {
		return nil, err
	}
	if !c.Req.Submit {
		d := ispmgr.Form("reseller.edit",
			ispmgr.Field{Key: "elid", Val: s(r.Name)}, ispmgr.Field{Key: "name", Val: s(r.Name)},
			ispmgr.Field{Key: "active", Val: onOff(r.Active)}, ispmgr.Field{Key: "level", Val: s("24")},
			ispmgr.Field{Key: "preset", Val: s(r.Preset)}, ispmgr.Field{Key: "fullname", Val: s(r.Fullname)},
			ispmgr.Field{Key: "passwd"}, ispmgr.Field{Key: "confirm"})
		for _, k := range sortedKeys(r.Limits) {
			d.Set(k, s(r.Limits[k]))
		}
		return d, nil
	}
	return f.resellerUpdate(ctx, c, r)
}

func (f *Funcs) reseller(ctx context.Context, name string) (store.Account, error) {
	r, err := f.Store.Account(ctx, name)
	if err != nil || r.Level != ispmgr.LevelReseller {
		return r, ispmgr.ErrBadElid(name)
	}
	return r, nil
}

// resellerPreset: the limits of a reseller preset (level 24).
func (f *Funcs) resellerPreset(ctx context.Context, name string) (store.Limits, error) {
	pr, err := f.Store.Preset(ctx, name)
	if errors.Is(err, store.ErrNotFound) || (err == nil && pr.Level != ispmgr.LevelReseller) {
		return nil, ispmgr.ErrMissedAs("preset", "Template", name)
	}
	if err != nil {
		return nil, err
	}
	out := store.Limits{}
	for k, v := range pr.Limits {
		out[k] = v
	}
	return out, nil
}

func (f *Funcs) resellerCreate(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	name := strings.TrimSpace(p.Get("name"))
	defer func() { f.audit(ctx, c, "reseller.create", name, map[string]string{"preset": p.Get("preset")}, err) }()
	if !newAccountName.MatchString(name) {
		return nil, ispmgr.ErrValue("name", name, "")
	}
	password := p.Get("passwd")
	if password == "" {
		return nil, ispmgr.ErrValue("passwd", "", "A password is required")
	}
	if err := weakPassword("passwd", password, name); err != nil {
		return nil, err
	}
	if _, _, err := f.Store.StaffRecord(ctx, name); err == nil {
		return nil, ispmgr.ErrExistsAs("user", "User", name)
	}
	limits := store.Limits{}
	presetName := strings.TrimSpace(p.Get("preset"))
	if presetName != "" && presetName != customPreset {
		if limits, err = f.resellerPreset(ctx, presetName); err != nil {
			return nil, err
		}
	} else {
		presetName = customPreset
	}
	for k, v := range requestLimits(c) {
		limits[k] = v
	}
	err = f.Store.CreateAccount(ctx, store.Account{Name: name, Level: ispmgr.LevelReseller, Preset: presetName,
		Active: true, Limits: limits})
	if errors.Is(err, store.ErrExists) {
		return nil, ispmgr.ErrExistsAs("user", "User", name)
	}
	if err != nil {
		return nil, err
	}
	if err = f.Store.SetPanelPassword(ctx, name, password); err != nil {
		_, _ = f.Store.DeleteAccount(ctx, name) // no reseller without a password
		return nil, err
	}
	return ispmgr.Done("reseller.edit").Set("elid", s(name)), nil
}

func (f *Funcs) resellerUpdate(ctx context.Context, c *ispmgr.Call, r store.Account) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	changed := map[string]string{}
	defer func() { f.audit(ctx, c, "reseller.edit", r.Name, changed, err) }()
	if pw := p.Get("passwd"); pw != "" {
		if err = weakPassword("passwd", pw, r.Name); err != nil {
			return nil, err
		}
		changed["passwd"] = "changed"
		if err = f.Store.SetPanelPassword(ctx, r.Name, pw); err != nil {
			return nil, err
		}
		f.Creds.Forget("account", r.Name)
		_ = f.Store.DeleteSessionsOf(ctx, r.Name)
	}
	limits, presetName := store.Limits{}, r.Preset
	for k, v := range r.Limits {
		limits[k] = v
	}
	if np := strings.TrimSpace(p.Get("preset")); np != "" && np != customPreset {
		if limits, err = f.resellerPreset(ctx, np); err != nil {
			return nil, err
		}
		presetName = np
		changed["preset"] = np
	}
	req := requestLimits(c)
	for k, v := range req {
		limits[k] = v
	}
	if len(req) > 0 {
		changed["limits"] = strconv.Itoa(len(req))
	}
	if fn := p.Get("fullname"); p.Has("fullname") {
		r.Fullname = strings.TrimSpace(fn)
	}
	_, err = f.Store.UpdateAccount(ctx, r.Name, func(x *store.Account) error {
		x.Preset, x.Limits, x.Fullname = presetName, limits, r.Fullname
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ispmgr.Done("reseller.edit").Set("elid", s(r.Name)), nil
}

// resellerActive suspends or resumes resellers and all of their clients.
func (f *Funcs) resellerActive(active bool) ispmgr.Handler {
	return func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		fn := map[bool]string{false: "reseller.suspend", true: "reseller.resume"}[active]
		if !isAdmin(c.Acting) {
			return nil, ispmgr.ErrAccess("reseller")
		}
		var list []store.Account
		for _, n := range elids(c) { // all or nothing: check every name first
			r, err := f.reseller(ctx, n)
			if err != nil {
				return nil, ispmgr.ErrMissedAs("elid", "", n)
			}
			list = append(list, r)
		}
		for _, r := range list {
			owner := r.Name
			clients, err := f.Store.Accounts(ctx, store.AccountFilter{Owner: &owner, MaxLevel: ispmgr.LevelReseller})
			if err != nil {
				return nil, err
			}
			if len(clients) > 0 {
				if err := f.needAgent(); err != nil {
					return nil, err
				}
			}
			for _, a := range clients {
				if a.Active != active {
					if err := f.setAccountActive(ctx, c, a, active); err != nil {
						return nil, err
					}
				}
			}
			_, err = f.Store.UpdateAccount(ctx, r.Name, func(x *store.Account) error { x.Active = active; return nil })
			if err == nil && !active {
				_ = f.Store.DeleteSessionsOf(ctx, r.Name)
			}
			f.audit(ctx, c, fn, r.Name, map[string]string{"clients": strconv.Itoa(len(clients))}, err)
			if err != nil {
				return nil, err
			}
		}
		return ispmgr.Done(fn), nil
	}
}

// resellerDelete removes resellers with all of their clients.
func (f *Funcs) resellerDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if !isAdmin(c.Acting) {
		return nil, ispmgr.ErrAccess("reseller")
	}
	for _, n := range elids(c) {
		r, err := f.Store.Account(ctx, n)
		if errors.Is(err, store.ErrNotFound) {
			continue // already gone: the panel answers ok
		}
		if err != nil {
			return nil, err
		}
		if r.Level != ispmgr.LevelReseller {
			return nil, ispmgr.ErrMissedAs("elid", "", n)
		}
		owner := r.Name
		clients, err := f.Store.Accounts(ctx, store.AccountFilter{Owner: &owner, MaxLevel: ispmgr.LevelReseller})
		if err != nil {
			return nil, err
		}
		if len(clients) > 0 {
			if err := f.needAgent(); err != nil {
				return nil, err
			}
		}
		for _, a := range clients {
			if err := f.deleteAccount(ctx, c, a); err != nil {
				return nil, err
			}
		}
		_, err = f.Store.DeleteAccount(ctx, n)
		if err == nil {
			err = f.Store.DeleteBrand(ctx, n)
		}
		f.Creds.Forget("account", n)
		_ = f.Store.DeleteSessionsOf(ctx, n)
		f.audit(ctx, c, "reseller.delete", n, map[string]string{"clients": strconv.Itoa(len(clients))}, err)
		if err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("reseller.delete"), nil
}
