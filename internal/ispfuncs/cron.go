package ispfuncs

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"unicode"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/crontab"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// CronAgent writes an account's crontab on the node.
type CronAgent interface {
	SetCron(ctx context.Context, account string, jobs []agent.CronJob, suspended, inContainer bool) error
	RemoveCron(ctx context.Context, account string) error
}

func (f *Funcs) cronAgent() (CronAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	ca, ok := f.Agent.(CronAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot manage cron jobs"}
	}
	return ca, nil
}

func (f *Funcs) registerCron(srv *ispmgr.Server) {
	srv.Handle("scheduler", f.cronList)
	srv.Handle("scheduler.edit", f.cronEdit)
	srv.Handle("scheduler.delete", f.cronDelete)
	srv.Handle("scheduler.suspend", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.cronActive(ctx, c, false)
	})
	srv.Handle("scheduler.resume", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.cronActive(ctx, c, true)
	})
}

func cronOneLine(v string, max int) bool {
	return len(v) <= max && !strings.ContainsFunc(v, unicode.IsControl)
}

func cronID(v string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	return n, err == nil && n > 0
}

// cronJobOf returns a job the caller may manage (its own, or one of an account it manages).
func (f *Funcs) cronJobOf(ctx context.Context, c *ispmgr.Call, elid string) (store.CronJob, store.Account, error) {
	id, ok := cronID(elid)
	if !ok {
		return store.CronJob{}, store.Account{}, ispmgr.ErrMissedAs("elid", "", elid)
	}
	j, err := f.Store.CronJob(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return j, store.Account{}, ispmgr.ErrMissedAs("elid", "", elid)
		}
		return j, store.Account{}, err
	}
	acc, err := f.Store.Account(ctx, j.Account)
	if err != nil || (j.Account != c.Acting.Name && !mayManage(c.Acting, acc)) {
		return j, acc, ispmgr.ErrMissedAs("elid", "", elid)
	}
	return j, acc, nil
}

// writeCron writes the account's crontab as jobs would make it: in its container, if it
// lives in one.
func (f *Funcs) writeCron(ctx context.Context, ca CronAgent, acc store.Account, jobs []store.CronJob) error {
	in, err := f.Store.InContainer(ctx, acc.Name)
	if err != nil {
		return err
	}
	out := make([]agent.CronJob, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, agent.CronJob{Schedule: j.Schedule, Command: j.Command, Description: j.Description, Active: j.Active})
	}
	return ca.SetCron(ctx, acc.Name, out, !acc.Active, in)
}

// changeCron writes the crontab with one job added, replaced (same id) or removed
// (remove), and only then stores the change: the node never runs what the panel does
// not show. A new job's id is 0 here.
func (f *Funcs) changeCron(ctx context.Context, acc store.Account, j store.CronJob, remove bool) (store.CronJob, error) {
	ca, err := f.cronAgent()
	if err != nil {
		return j, err
	}
	jobs, err := f.Store.CronJobs(ctx, acc.Name)
	if err != nil {
		return j, err
	}
	next := make([]store.CronJob, 0, len(jobs)+1)
	for _, x := range jobs {
		switch {
		case x.ID != j.ID || j.ID == 0:
			next = append(next, x)
		case !remove:
			next = append(next, j)
		}
	}
	if j.ID == 0 {
		next = append(next, j)
	}
	if err := f.writeCron(ctx, ca, acc, next); err != nil {
		return j, err
	}
	switch {
	case remove:
		err = f.Store.DeleteCronJob(ctx, j.ID)
	case j.ID == 0:
		j, err = f.Store.CreateCronJob(ctx, j)
	default:
		err = f.Store.UpdateCronJob(ctx, j)
	}
	if err != nil {
		// the store refused: put the node back to what it shows
		if back, e := f.Store.CronJobs(ctx, acc.Name); e == nil {
			_ = f.writeCron(ctx, ca, acc, back)
		}
	}
	return j, err
}

func cronRow(j store.CronJob) ispmgr.Elem {
	id := strconv.FormatInt(j.ID, 10)
	dkey := j.Description // the list's display name: the description, else the command (as the live panel)
	if dkey == "" {
		dkey = j.Command
	}
	return ispmgr.Elem{
		{Key: "active", Val: onOff(j.Active)}, {Key: "command", Val: s(j.Command)},
		{Key: "description", Val: s(j.Description)}, {Key: "dkey", Val: s(dkey)},
		{Key: "interval", Val: s(j.Schedule)}, {Key: "key", Val: s(id)},
		{Key: "schedule_type", Val: ispmgr.L("expert", "type_expert")},
	}
}

func (f *Funcs) cronList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	jobs, err := f.Store.CronJobs(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(jobs))
	for _, j := range jobs {
		rows = append(rows, cronRow(j))
	}
	return ispmgr.List("scheduler", rows), nil
}

// the form's five schedule inputs, in crontab order
var cronInputs = []string{"input_min", "input_hour", "input_dmonth", "input_month", "input_dweek"}

func (f *Funcs) cronForm(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	j := store.CronJob{Schedule: "* * * * *", Active: true}
	if c.Req.ElID != "" {
		var err error
		if j, _, err = f.cronJobOf(ctx, c, c.Req.ElID); err != nil {
			return nil, ispmgr.ErrBadElid(c.Req.ElID)
		}
	}
	fields := []ispmgr.Field{{Key: "elid", Val: s(c.Req.ElID)}, {Key: "command", Val: s(j.Command)},
		{Key: "description", Val: s(j.Description)}, {Key: "active", Val: onOff(j.Active)},
		{Key: "schedule_type", Val: s("type_expert")}}
	parts := strings.Fields(j.Schedule)
	for i, k := range cronInputs {
		v := ""
		if i < len(parts) {
			v = parts[i]
		}
		fields = append(fields, ispmgr.Field{Key: k, Val: s(v)})
	}
	return ispmgr.Form("scheduler.edit", fields...), nil
}

func (f *Funcs) cronEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	if !c.Req.Submit {
		return f.cronForm(ctx, c)
	}
	p := c.Req.Params
	has := func(k string) bool { _, ok := p[k]; return ok }
	create := c.Req.ElID == ""
	var j store.CronJob
	var acc store.Account
	if create {
		if acc, err = f.siteOwner(ctx, c); err != nil {
			return nil, err
		}
		j = store.CronJob{Account: acc.Name, Active: true}
	} else if j, acc, err = f.cronJobOf(ctx, c, c.Req.ElID); err != nil {
		return nil, err
	}
	target := c.Req.ElID
	defer func() { f.audit(ctx, c, "scheduler.edit", acc.Name+" "+target, nil, err) }()

	if create || has("command") {
		j.Command = strings.TrimSpace(p.Get("command"))
		if j.Command == "" || !cronOneLine(j.Command, crontab.MaxCommand) {
			return nil, ispmgr.ErrValueAs("command", "Command", "", "One line of up to 4096 characters")
		}
	}
	if has("description") {
		j.Description = strings.TrimSpace(p.Get("description"))
		if !cronOneLine(j.Description, crontab.MaxDescription) {
			return nil, ispmgr.ErrValueAs("description", "Description", "", "One line of up to 512 characters")
		}
	}
	if has("active") {
		j.Active = p.Get("active") == "on"
	}
	if create || has("input_min") || has("schedule_type") {
		if t := p.Get("schedule_type"); t != "" && t != "type_expert" {
			return nil, ispmgr.ErrValueAs("schedule_type", "Schedule", t, "Only the expert schedule (crontab fields) is supported")
		}
		var parts []string
		for _, k := range cronInputs {
			if v := strings.TrimSpace(p.Get(k)); v != "" {
				parts = append(parts, v)
			}
		}
		sched, ok := crontab.Schedule(strings.Join(parts, " "))
		if !ok {
			return nil, ispmgr.ErrValueAs("input_min", "Schedule", sched, "Five crontab fields, e.g. */5 * * * *")
		}
		j.Schedule = sched
	}
	if create {
		if err := limitCheck(acc, "limit_scheduler", "cron jobs", func() (int, error) {
			return f.Store.CountCronJobs(ctx, acc.Name)
		}); err != nil {
			return nil, err
		}
	}
	if j, err = f.changeCron(ctx, acc, j, false); err != nil {
		return nil, agentError(err, "command", "")
	}
	target = strconv.FormatInt(j.ID, 10)
	return ispmgr.Done("scheduler.edit").Set("elid", s(target)), nil
}

func (f *Funcs) cronDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	for _, n := range elids(c) {
		j, acc, err := f.cronJobOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		_, err = f.changeCron(ctx, acc, j, true)
		f.audit(ctx, c, "scheduler.delete", acc.Name+" "+n, nil, err)
		if err != nil {
			return nil, agentError(err, "elid", n)
		}
	}
	return ispmgr.Done("scheduler.delete"), nil
}

func (f *Funcs) cronActive(ctx context.Context, c *ispmgr.Call, active bool) (*ispmgr.Doc, error) {
	action := map[bool]string{true: "scheduler.resume", false: "scheduler.suspend"}[active]
	for _, n := range elids(c) {
		j, acc, err := f.cronJobOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		j.Active = active
		_, err = f.changeCron(ctx, acc, j, false)
		f.audit(ctx, c, action, acc.Name+" "+n, nil, err)
		if err != nil {
			return nil, agentError(err, "elid", n)
		}
	}
	return ispmgr.Done(action), nil
}

// setAccountCron rewrites an account's crontab after its suspension or resumption.
func (f *Funcs) setAccountCron(ctx context.Context, acc store.Account) error {
	jobs, err := f.Store.CronJobs(ctx, acc.Name)
	if err != nil || len(jobs) == 0 {
		return err
	}
	ca, err := f.cronAgent()
	if err != nil {
		return err
	}
	return f.writeCron(ctx, ca, acc, jobs)
}

// removeAccountCron removes an account's crontab (before the account goes).
func (f *Funcs) removeAccountCron(ctx context.Context, acc store.Account) error {
	n, err := f.Store.CountCronJobs(ctx, acc.Name)
	if err != nil || n == 0 {
		return err
	}
	ca, err := f.cronAgent()
	if err != nil {
		return err
	}
	return ca.RemoveCron(ctx, acc.Name)
}
