package ispfuncs

import (
	"context"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/guard"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// AnvisGuard's observe mode: what the accounts use, and what enforcement would set.

func (f *Funcs) registerGuard(srv *ispmgr.Server) {
	srv.Handle("anvisguard", f.guardList)
	srv.Handle("anvisguard.history", f.guardHistory)
}

func (f *Funcs) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func round1(v float64) ispmgr.Scalar { return num(math.Round(v*10) / 10) }

// guardList: every hosting account (a reseller: its clients) with its use now and its
// peaks over the last day, its plan's limits, and the properties enforcement would set.
func (f *Funcs) guardList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	var filter store.AccountFilter
	switch {
	case isAdmin(c.Acting):
		filter.MaxLevel = ispmgr.LevelReseller
	case isReseller(c.Acting):
		owner := c.Acting.Name
		filter.Owner, filter.MaxLevel = &owner, ispmgr.LevelReseller
	default:
		return nil, ispmgr.ErrAccess("anvisguard")
	}
	accounts, err := f.Store.Accounts(ctx, filter)
	if err != nil {
		return nil, err
	}
	sums, err := f.Store.GuardSummaries(ctx, f.now().Add(-24*time.Hour).Unix())
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(accounts))
	for _, a := range accounts {
		l := guard.LimitsOf(a.Limits)
		g := sums[a.Name]
		rows = append(rows, ispmgr.Elem{
			{Key: "name", Val: s(a.Name)}, {Key: "owner", Val: s(a.Owner)}, {Key: "preset", Val: s(a.Preset)},
			{Key: "active", Val: onOff(a.Active)},
			{Key: "cpu", Val: round1(g.Latest.CPU)}, {Key: "mem_mb", Val: round1(g.Latest.MemMB)},
			{Key: "procs", Val: s(strconv.Itoa(g.Latest.Procs))}, {Key: "io_kbs", Val: round1(g.Latest.IOKBs)},
			{Key: "cpu_max", Val: round1(g.MaxCPU)}, {Key: "mem_max", Val: round1(g.MaxMemMB)},
			{Key: "procs_max", Val: s(strconv.Itoa(g.MaxProcs))}, {Key: "io_max", Val: round1(g.MaxIOKBs)},
			{Key: "minutes", Val: s(strconv.Itoa(g.Samples))}, {Key: "over_minutes", Val: s(strconv.Itoa(g.OverLimits))},
			{Key: "over_now", Val: s(g.Latest.Over)}, {Key: "sampled_at", Val: s(sampledAt(g.Latest.At))},
			{Key: "limit_cl_cpu", Val: num(l.CPU)}, {Key: "limit_cl_pmem", Val: num(l.MemMB)},
			{Key: "limit_cl_nproc", Val: s(strconv.Itoa(l.Procs))}, {Key: "limit_cl_io", Val: num(l.IOKBs)},
			{Key: "enforce", Val: s(strings.Join(l.Properties(f.homeBase()), "; "))},
		})
	}
	return ispmgr.List("anvisguard", rows).Set("mode", s("observe")), nil
}

func sampledAt(at int64) string {
	if at == 0 {
		return ""
	}
	return time.Unix(at, 0).UTC().Format(time.RFC3339)
}

// guardHistory: an account's minutes over the last hours (default 24, at most a week):
// the account itself, or staff and its reseller with elid=<account>.
func (f *Funcs) guardHistory(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	name := c.Acting.Name
	if e := strings.TrimSpace(c.Req.ElID); e != "" && e != name {
		a, err := f.Store.Account(ctx, e)
		if err != nil || !mayManage(c.Acting, a) {
			return nil, ispmgr.ErrMissedAs("elid", "", e)
		}
		name = e
	}
	a, err := f.Store.Account(ctx, name)
	if err != nil || a.Level != ispmgr.LevelUser {
		return nil, ispmgr.ErrAccess("anvisguard")
	}
	hours := atoi(c.Req.Params.Get("hours"))
	if hours <= 0 {
		hours = 24
	}
	if hours > int(guard.Keep/time.Hour) {
		hours = int(guard.Keep / time.Hour)
	}
	list, err := f.Store.GuardHistory(ctx, name, f.now().Add(-time.Duration(hours)*time.Hour).Unix())
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(list))
	for _, g := range list {
		rows = append(rows, ispmgr.Elem{
			{Key: "at", Val: s(strconv.FormatInt(g.At, 10))}, {Key: "cpu", Val: round1(g.CPU)},
			{Key: "mem_mb", Val: round1(g.MemMB)}, {Key: "procs", Val: s(strconv.Itoa(g.Procs))},
			{Key: "io_kbs", Val: round1(g.IOKBs)}, {Key: "over", Val: s(g.Over)},
		})
	}
	l := guard.LimitsOf(a.Limits)
	return ispmgr.List("anvisguard.history", rows).Set("elid", s(name)).
		Set("limit_cl_cpu", num(l.CPU)).Set("limit_cl_pmem", num(l.MemMB)).
		Set("limit_cl_nproc", s(strconv.Itoa(l.Procs))).Set("limit_cl_io", num(l.IOKBs)), nil
}

// guardUsed: the live counters userstat reports, from a sample of the last five minutes.
func (f *Funcs) guardUsed(ctx context.Context, account string, used map[string]float64) {
	g, err := f.Store.GuardLatest(ctx, account)
	if err != nil || f.now().Unix()-g.At > 300 {
		return
	}
	used["limit_cl_cpu"] = math.Round(g.CPU*10) / 10
	used["limit_cl_pmem"] = math.Round(g.MemMB)
	used["limit_memory"] = math.Round(g.MemMB)
	used["limit_cl_nproc"] = float64(g.Procs)
	used["limit_process"] = float64(g.Procs)
	used["limit_cl_io"] = math.Round(g.IOKBs)
}
