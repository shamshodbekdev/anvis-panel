package ispfuncs

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// NodeAgent is what the account functions need from the node's privileged agent
// (implemented by *agent.Client; tests use a fake).
type NodeAgent interface {
	EnsureAccount(ctx context.Context, name, shell, password string) (agent.Account, error)
	SetPassword(ctx context.Context, name, password string) error
	VerifyPassword(ctx context.Context, name, password string) (ok, legacy bool, err error)
	Lock(ctx context.Context, name string) error
	Unlock(ctx context.Context, name string) error
	DeleteAccount(ctx context.Context, name, quotaMount string) error
	SetQuota(ctx context.Context, name, mount string, blockHardKB, inodeHard uint64) error
	ApplyLVE(ctx context.Context, name string, l agent.LVE, remove bool) error
	GetQuota(ctx context.Context, name, mount string) (agent.Quota, error)
}

// account names AnvisPanel creates: what the system accepts for a user name
var newAccountName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

const customPreset = "#custom"

func (f *Funcs) registerAccounts(srv *ispmgr.Server) {
	srv.Handle("user.edit", f.userEdit)
	srv.Handle("user.suspend", f.userSuspend)
	srv.Handle("user.resume", f.userResume)
	srv.Handle("user.delete", f.userDelete)
	srv.Handle("webdomain.suspend", f.setSitesActive(false))
	srv.Handle("webdomain.resume", f.setSitesActive(true))
	srv.Handle("webdomain.delete", f.webdomainDelete)
	srv.Handle("letsencrypt.generate", f.letsencryptGenerate)
	srv.Handle("sslcert.setcrt", f.sslcertSetcrt)
	srv.Handle("sslcert.delete", f.sslcertDelete)
}

// mayManageUser: the user.* functions work on hosting accounts only (resellers have
// reseller.*).
func mayManageUser(p ispmgr.Principal, a store.Account) bool {
	return a.Level == ispmgr.LevelUser && mayManage(p, a)
}

// mayManage: staff manage every account, a reseller its own clients.
func mayManage(p ispmgr.Principal, a store.Account) bool {
	if isAdmin(p) {
		return a.Level < ispmgr.LevelAdmin
	}
	return isReseller(p) && a.Owner == p.Name && a.Level < ispmgr.LevelReseller
}

func (f *Funcs) needAgent() error {
	if f.Agent == nil {
		return &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent is not configured"}
	}
	return nil
}

func (f *Funcs) quotaMount() string {
	switch f.QuotaMount {
	case "off":
		return "" // a server without disk quotas
	case "":
		return "/"
	}
	return f.QuotaMount
}

func (f *Funcs) setQuota(ctx context.Context, name string, l store.Limits) error {
	if f.quotaMount() == "" {
		return nil
	}
	return f.Agent.SetQuota(ctx, name, f.quotaMount(), quotaKB(l), inodeLimit(l))
}

// lveOf reads an account's CloudLinux limits from its plan (limit_cl_*, as the previous
// panel's presets name them).
func lveOf(l store.Limits) agent.LVE {
	n := func(k string) uint64 {
		v, err := strconv.ParseUint(strings.TrimSpace(l[k]), 10, 32)
		if err != nil {
			return 0
		}
		return v
	}
	return agent.LVE{CageFS: l["limit_cl_cagefs"] == "on", Speed: n("limit_cl_cpu"), PmemMB: n("limit_cl_pmem"),
		EP: n("limit_cl_maxentryprocs"), Nproc: n("limit_cl_nproc"), IOKB: n("limit_cl_io"), IOPS: n("limit_cl_iops")}
}

// lveFor is lveOf for an account in its own container (inContainer) or not: in a container
// CageFS is off, whatever the plan says.
func lveFor(l map[string]string, inContainer bool) agent.LVE {
	v := lveOf(l)
	if inContainer {
		v.CageFS = false
	}
	return v
}

func (f *Funcs) audit(ctx context.Context, c *ispmgr.Call, action, target string, params map[string]string, err error) {
	e := store.AuditEntry{Actor: c.Caller.Name, IP: ispmgr.ClientIP(ctx), Action: action, Target: target, Params: params}
	if c.Acting.Name != c.Caller.Name {
		e.Actor += " as " + c.Acting.Name
	}
	if err != nil {
		e.Result = err.Error()
	}
	_ = f.Store.Audit(ctx, e)
}

// requestLimits: the limit_* fields of a submitted form.
func requestLimits(c *ispmgr.Call) store.Limits {
	out := store.Limits{}
	for k, v := range c.Req.Params {
		if strings.HasPrefix(k, "limit_") && !strings.HasSuffix(k, "_enabled") && !strings.HasSuffix(k, "_inaccess") && len(v) > 0 {
			out[k] = strings.TrimSpace(v[len(v)-1])
		}
	}
	return out
}

func shellFor(l store.Limits) string {
	if l["limit_shell"] == "off" {
		return "/sbin/nologin"
	}
	return "/bin/bash"
}

// quotaKB: limit_quota is in MiB; "" or 0 = unlimited.
func quotaKB(l store.Limits) uint64 {
	mb, _ := strconv.ParseFloat(strings.TrimSpace(l["limit_quota"]), 64)
	if mb <= 0 {
		return 0
	}
	return uint64(mb * 1024)
}

// inodeLimit: limit_inodes (an AnvisPanel limit the old panel did not have); "" = unlimited.
func inodeLimit(l store.Limits) uint64 {
	n, _ := strconv.ParseUint(strings.TrimSpace(l["limit_inodes"]), 10, 64)
	return n
}

func (f *Funcs) userEdit(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if !isAdmin(c.Acting) && !isReseller(c.Acting) {
		return nil, ispmgr.ErrAccess("user")
	}
	if !c.Req.Submit {
		return f.userForm(ctx, c)
	}
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	if c.Req.ElID == "" {
		return f.userCreate(ctx, c)
	}
	return f.userUpdate(ctx, c)
}

func (f *Funcs) userForm(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if c.Req.ElID == "" {
		return ispmgr.Form("user.edit", ispmgr.Field{Key: "name"}, ispmgr.Field{Key: "passwd"},
			ispmgr.Field{Key: "confirm"}, ispmgr.Field{Key: "preset"}, ispmgr.Field{Key: "level", Val: s("16")}), nil
	}
	a, err := f.Store.Account(ctx, c.Req.ElID)
	if err != nil || !mayManageUser(c.Acting, a) {
		return nil, ispmgr.ErrBadElid(c.Req.ElID)
	}
	d := ispmgr.Form("user.edit",
		ispmgr.Field{Key: "elid", Val: s(a.Name)}, ispmgr.Field{Key: "name", Val: s(a.Name)},
		ispmgr.Field{Key: "active", Val: onOff(a.Active)}, ispmgr.Field{Key: "level", Val: s(strconv.Itoa(a.Level))},
		ispmgr.Field{Key: "home", Val: s(a.Home)}, ispmgr.Field{Key: "uid", Val: s(strconv.Itoa(a.UID))},
		ispmgr.Field{Key: "gid", Val: s(strconv.Itoa(a.GID))}, ispmgr.Field{Key: "shell", Val: s(a.Shell)},
		ispmgr.Field{Key: "fullname", Val: s(a.Fullname)}, ispmgr.Field{Key: "comment", Val: s(a.Comment)},
		ispmgr.Field{Key: "create_time", Val: s(a.CreatedAt)}, ispmgr.Field{Key: "owner", Val: s(a.Owner)},
		ispmgr.Field{Key: "passwd"}, ispmgr.Field{Key: "confirm"},
	)
	if a.Preset != "" && a.Preset != customPreset {
		d.Set("preset", s(a.Preset))
	}
	for _, k := range sortedKeys(a.Limits) {
		d.Set(k, s(a.Limits[k]))
	}
	return d, nil
}

func (f *Funcs) userCreate(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	name := strings.TrimSpace(p.Get("name"))
	defer func() { f.audit(ctx, c, "user.create", name, map[string]string{"preset": p.Get("preset")}, err) }()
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
	if _, err := f.Store.Account(ctx, name); err == nil {
		return nil, ispmgr.ErrExistsAs("user", "User", name)
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	presetName := strings.TrimSpace(p.Get("preset"))
	limits := store.Limits{}
	if presetName != "" && presetName != customPreset {
		pr, err := f.Store.Preset(ctx, presetName)
		if errors.Is(err, store.ErrNotFound) {
			return nil, ispmgr.ErrMissedAs("preset", "Template", presetName)
		}
		if err != nil {
			return nil, err
		}
		for k, v := range pr.Limits {
			limits[k] = v
		}
	} else {
		presetName = customPreset
	}
	for k, v := range requestLimits(c) {
		limits[k] = v
	}
	owner := ""
	if isReseller(c.Acting) {
		owner = c.Acting.Name
		if err := f.resellerCapsHold(ctx, owner, requestLimits(c)); err != nil {
			return nil, err
		}
		if err := f.resellerRoom(ctx, owner, "", limits); err != nil {
			return nil, err
		}
	}

	// the system first: a retry after a failure converges (ensure is idempotent) and the
	// store row appears only once the account really exists
	shell := shellFor(limits)
	acc, err := f.Agent.EnsureAccount(ctx, name, shell, password)
	if err != nil {
		return nil, agentError(err, "name", name)
	}
	if err := f.setQuota(ctx, name, limits); err != nil {
		return nil, agentError(err, "name", name)
	}
	if err := f.Agent.ApplyLVE(ctx, name, lveOf(limits), false); err != nil {
		return nil, agentError(err, "name", name)
	}
	err = f.Store.CreateAccount(ctx, store.Account{
		Name: name, Level: ispmgr.LevelUser, Owner: owner, Preset: presetName,
		UID: acc.UID, GID: acc.GID, Home: acc.Home, Shell: shell, Active: true, Limits: limits,
		QuotaTotalMB: float64(quotaKB(limits)) / 1024,
	})
	if errors.Is(err, store.ErrExists) {
		return nil, ispmgr.ErrExistsAs("user", "User", name)
	}
	if err != nil {
		return nil, err
	}
	if f.NewInContainer {
		f.startInContainer(ctx, c, name)
	}
	return ispmgr.Done("user.edit").Set("elid", s(name)).Set("home", s(acc.Home)), nil
}

func (f *Funcs) userUpdate(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	name := c.Req.ElID
	changed := map[string]string{}
	defer func() { f.audit(ctx, c, "user.edit", name, changed, err) }()
	a, err := f.Store.Account(ctx, name)
	if err != nil || !mayManageUser(c.Acting, a) {
		return nil, ispmgr.ErrBadElid(name)
	}
	if pw := p.Get("passwd"); pw != "" {
		if err := weakPassword("passwd", pw, name); err != nil {
			return nil, err
		}
		changed["passwd"] = "changed"
		if err := f.Agent.SetPassword(ctx, name, pw); err != nil {
			return nil, agentError(err, "passwd", "")
		}
		f.Creds.Forget("account", name)
		_ = f.Store.DeleteSessionsOf(ctx, name) // signed in elsewhere with the old password
	}

	limits := store.Limits{}
	for k, v := range a.Limits {
		limits[k] = v
	}
	presetName := a.Preset
	if np := strings.TrimSpace(p.Get("preset")); np != "" && np != customPreset {
		pr, err := f.Store.Preset(ctx, np)
		if errors.Is(err, store.ErrNotFound) {
			return nil, ispmgr.ErrMissedAs("preset", "Template", np)
		}
		if err != nil {
			return nil, err
		}
		presetName = np
		changed["preset"] = np
		// moving to a preset takes all of its limits; the form may override some
		limits = store.Limits{}
		for k, v := range pr.Limits {
			limits[k] = v
		}
	}
	reqLimits := requestLimits(c)
	for k, v := range reqLimits {
		limits[k] = v
	}
	if len(reqLimits) > 0 {
		changed["limits"] = strconv.Itoa(len(reqLimits))
	}

	if a.Owner != "" && (presetName != a.Preset || len(reqLimits) > 0) {
		// a reseller's client: the reseller's totals hold
		if !isAdmin(c.Acting) { // the administrator may go past a reseller's own caps
			if err := f.resellerCapsHold(ctx, a.Owner, reqLimits); err != nil {
				return nil, err
			}
		}
		if err := f.resellerRoom(ctx, a.Owner, a.Name, limits); err != nil {
			return nil, err
		}
	}
	if shell := shellFor(limits); shell != a.Shell {
		if _, err := f.Agent.EnsureAccount(ctx, name, shell, ""); err != nil {
			return nil, agentError(err, "limit_shell", limits["limit_shell"])
		}
		a.Shell = shell
	}
	if quotaKB(limits) != quotaKB(a.Limits) || inodeLimit(limits) != inodeLimit(a.Limits) {
		if err := f.setQuota(ctx, name, limits); err != nil {
			return nil, agentError(err, "limit_quota", limits["limit_quota"])
		}
	}
	if lveOf(limits) != lveOf(a.Limits) {
		in, err := f.Store.InContainer(ctx, name)
		if err != nil {
			return nil, err
		}
		if err := f.Agent.ApplyLVE(ctx, name, lveFor(limits, in), false); err != nil {
			return nil, agentError(err, "limit_cl_cpu", limits["limit_cl_cpu"])
		}
	}
	if presetName != a.Preset || len(reqLimits) > 0 || a.Shell != "" {
		_, err = f.Store.UpdateAccount(ctx, name, func(x *store.Account) error {
			x.Preset, x.Limits, x.Shell = presetName, limits, a.Shell
			x.QuotaTotalMB = float64(quotaKB(limits)) / 1024
			return nil
		})
		if err != nil {
			return nil, err
		}
		// a moved account's container and its MySQL users take the plan's new limits at once
		if acc, err := f.Store.Account(ctx, name); err == nil {
			if _, err := f.syncContainer(ctx, acc); err != nil {
				return nil, agentError(err, "elid", name)
			}
			if err := f.applyDBLimits(ctx, acc, true); err != nil {
				return nil, agentError(err, "elid", name)
			}
		}
	}
	return ispmgr.Done("user.edit").Set("elid", s(name)).Set("home", s(a.Home)), nil
}

// elids: group actions take "a, b, c".
func elids(c *ispmgr.Call) []string {
	var out []string
	for _, e := range strings.Split(c.Req.ElID, ",") {
		if e = strings.TrimSpace(e); e != "" {
			out = append(out, e)
		}
	}
	return out
}

func (f *Funcs) userSuspend(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	return f.setActive(ctx, c, false)
}

func (f *Funcs) userResume(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	return f.setActive(ctx, c, true)
}

func (f *Funcs) setActive(ctx context.Context, c *ispmgr.Call, active bool) (*ispmgr.Doc, error) {
	fn := "user.suspend"
	if active {
		fn = "user.resume"
	}
	if !isAdmin(c.Acting) && !isReseller(c.Acting) {
		return nil, ispmgr.ErrAccess("user")
	}
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	names := elids(c)
	accounts := make([]store.Account, 0, len(names))
	for _, n := range names { // all or nothing: check every name first
		a, err := f.Store.Account(ctx, n)
		if err != nil || !mayManageUser(c.Acting, a) {
			return nil, ispmgr.ErrMissedAs("elid", "", n)
		}
		accounts = append(accounts, a)
	}
	for _, a := range accounts {
		if err := f.setAccountActive(ctx, c, a, active); err != nil {
			return nil, err
		}
	}
	return ispmgr.Done(fn), nil
}

// setAccountActive suspends or resumes one hosting account with everything it has.
func (f *Funcs) setAccountActive(ctx context.Context, c *ispmgr.Call, a store.Account, active bool) error {
	action := "user.suspend"
	if active {
		action = "user.resume"
	}
	var err error
	if active {
		err = f.Agent.Unlock(ctx, a.Name)
	} else {
		err = f.Agent.Lock(ctx, a.Name)
	}
	if err == nil {
		_, err = f.Store.UpdateAccount(ctx, a.Name, func(x *store.Account) error { x.Active = active; return nil })
	}
	if err == nil {
		// as in the panel, the account's sites follow it (they show the disabled page)
		err = f.setAccountSites(ctx, a.Name, active)
	}
	if err == nil {
		// and its mail: a suspended account's mailboxes neither receive nor sign in
		a.Active = active
		err = f.setAccountMail(ctx, a)
	}
	if err == nil {
		err = f.setAccountFTP(ctx, a)
	}
	if err == nil {
		err = f.suspendAccountDBs(ctx, a)
	}
	if err == nil {
		// a suspended account's jobs stay in its crontab, commented out
		err = f.setAccountCron(ctx, a)
	}
	if err == nil {
		// a moved account's container stops with it (its apps, PHP, SSH) and starts again
		_, err = f.syncContainer(ctx, a)
	}
	f.audit(ctx, c, action, a.Name, nil, err)
	if err != nil {
		return agentError(err, "elid", a.Name)
	}
	return nil
}

func (f *Funcs) userDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if !isAdmin(c.Acting) && !isReseller(c.Acting) {
		return nil, ispmgr.ErrAccess("user")
	}
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	for _, n := range elids(c) {
		a, err := f.Store.Account(ctx, n)
		if errors.Is(err, store.ErrNotFound) {
			continue // already gone: the panel answers ok
		}
		if err != nil {
			return nil, err
		}
		if !mayManageUser(c.Acting, a) {
			return nil, ispmgr.ErrAccess("user")
		}
		if err := f.deleteAccount(ctx, c, a); err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("user.delete"), nil
}

// deleteAccount removes one hosting account with everything it has.
func (f *Funcs) deleteAccount(ctx context.Context, c *ispmgr.Call, a store.Account) error {
	n := a.Name
	// sites, mail, FTP, databases, DNS zones and cron go with the account
	var err error
	for _, remove := range []func() error{
		func() error { return f.removeSites(ctx, n) },
		func() error { return f.removeAccountCron(ctx, a) },
		func() error { return f.removeAccountDBs(ctx, a) },
		func() error { return f.removeAccountFTP(ctx, a) },
		func() error { return f.removeAccountMail(ctx, a) },
		func() error { return f.removeAccountZones(ctx, n) },
		func() error { return f.removeAccountContainer(ctx, a) },
	} {
		if err := remove(); err != nil {
			f.audit(ctx, c, "user.delete", n, nil, err)
			return err
		}
	}
	// its LVE and CageFS go back to the defaults (a failure here does not keep it)
	_ = f.Agent.ApplyLVE(ctx, n, agent.LVE{}, true)
	err = f.Agent.DeleteAccount(ctx, n, f.quotaMount())
	if err == nil {
		_, err = f.Store.DeleteAccount(ctx, n)
		f.Creds.Forget("account", n)
		_ = f.Store.DeleteSessionsOf(ctx, n)
	}
	f.audit(ctx, c, "user.delete", n, nil, err)
	if err != nil {
		return agentError(err, "elid", n)
	}
	return nil
}

// agentError turns an agent refusal into the panel's error types; anything else (the
// agent unreachable, a command failing) stays an internal error that the server hides.
func agentError(err error, field, value string) error {
	var e *agent.Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.Code {
	case agent.CodeInvalid:
		return ispmgr.ErrValue(field, value, "")
	case agent.CodeExists, agent.CodeRefused:
		return &ispmgr.Error{Type: ispmgr.TypeExists, Object: field, Value: value,
			Msg: fmt.Sprintf("'%s' is in use on the server and cannot be a hosting account", value)}
	case agent.CodeNotFound:
		return ispmgr.ErrMissedAs(field, "", value)
	case agent.CodeBusy:
		return &ispmgr.Error{Type: ispmgr.TypeError, Object: "busy", Msg: "The server is busy, try again in a minute"}
	}
	return err
}

// ---- passwords of hosting accounts -------------------------------------------------

// AgentPasswords verifies account passwords through the node agent. With Rehash, a
// password that still has the previous panel's md5-crypt hash is stored again as
// sha512-crypt after a successful sign-in (only once the old panel no longer runs).
type AgentPasswords struct {
	Agent  NodeAgent
	Rehash bool
}

// Verify implements AccountPasswords.
func (p *AgentPasswords) Verify(ctx context.Context, account, password string) bool {
	ok, legacy, err := p.Agent.VerifyPassword(ctx, account, password)
	if err != nil || !ok {
		return false
	}
	if legacy && p.Rehash {
		go func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			_ = p.Agent.SetPassword(ctx, account, password)
		}()
	}
	return true
}

// startInContainer puts a new account in its own container. Refused, the account stays on the
// node (CageFS as its plan says) and the refusal is in the audit log: staff move it later.
func (f *Funcs) startInContainer(ctx context.Context, c *ispmgr.Call, name string) {
	acc, err := f.Store.Account(ctx, name)
	if err == nil {
		err = f.Store.MarkInContainer(ctx, name, time.Now().Unix())
	}
	if err == nil {
		if _, err = f.syncContainer(ctx, acc); err != nil {
			_ = f.Store.UnmarkInContainer(ctx, name)
			_ = f.setAccountCron(ctx, acc)
			_ = f.Agent.ApplyLVE(ctx, name, lveFor(acc.Limits, false), false)
		}
	}
	f.audit(ctx, c, "anvis.container.move", name, map[string]string{"action": "new account"}, err)
}
