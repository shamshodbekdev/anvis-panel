package ispfuncs

import (
	"context"
	"errors"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// Apps: programs an account runs in its container (docs/HOSTING-CONTAINERS.md) — Python and
// Node.js backends of sites, Telegram bots, workers — and the account's own Redis. The
// node's apps.json is written whole from the store, before the store changes (as cron).

// AppsAgent runs what the panel asks for in accounts' containers.
type AppsAgent interface {
	SetContainerApps(ctx context.Context, account string, a agent.ContainerApps) (bool, error)
	ContainerAppsState(ctx context.Context, account string) ([]agent.AppState, error)
	RestartApp(ctx context.Context, account, name string) error
	AppLog(ctx context.Context, account, name string) (string, error)
}

// ContainerAgent moves an account into its container and lets it in over SSH.
type ContainerAgent interface {
	EnsureContainer(ctx context.Context, account string, l agent.ContainerLimits, suspended bool) (string, error)
	RemoveContainer(ctx context.Context, account string) error
	SetSSHAccess(ctx context.Context, account string, enabled bool) error
}

func (f *Funcs) containerAgent() (ContainerAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	ca, ok := f.Agent.(ContainerAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot run containers"}
	}
	return ca, nil
}

// syncContainer brings a moved account's container in line with the account: its plan's
// limits, suspended or not, SSH by the plan's shell access, what runs in it. An account not
// moved yet is left alone.
func (f *Funcs) syncContainer(ctx context.Context, acc store.Account) (string, error) {
	if in, err := f.Store.InContainer(ctx, acc.Name); err != nil || !in {
		return "", err
	}
	ca, err := f.containerAgent()
	if err != nil {
		return "", err
	}
	if err := f.writeApps(ctx, acc, nil); err != nil {
		return "", err
	}
	action, err := ca.EnsureContainer(ctx, acc.Name, containerLimits(acc.Limits), !acc.Active)
	if err != nil {
		return action, err
	}
	// its cron jobs run in the container too (cronie on the node hands them to the gate)
	if err := f.setAccountCron(ctx, acc); err != nil {
		return action, err
	}
	// the container is the account's cage: CageFS would only hide the SSH gate from its
	// sign-ins and cron jobs (both run their shell inside the cage)
	if err := f.Agent.ApplyLVE(ctx, acc.Name, lveFor(acc.Limits, true), false); err != nil {
		return action, err
	}
	return action, ca.SetSSHAccess(ctx, acc.Name, acc.Limits["limit_shell"] == "on" && acc.Active)
}

// removeAccountContainer removes the account's container and apps (before the account goes;
// its home goes with the account).
func (f *Funcs) removeAccountContainer(ctx context.Context, acc store.Account) error {
	in, err := f.Store.InContainer(ctx, acc.Name)
	if err != nil {
		return err
	}
	if in {
		ca, err := f.containerAgent()
		if err != nil {
			return err
		}
		if err := ca.SetSSHAccess(ctx, acc.Name, false); err != nil {
			return err
		}
		if err := ca.RemoveContainer(ctx, acc.Name); err != nil {
			return err
		}
	}
	return f.Store.DeleteAccountApps(ctx, acc.Name)
}

// What the runtime image has (deploy/runtime/Dockerfile).
var (
	appVersions = map[string][]string{
		"python": {"3.14", "3.12", "3.11", "3.9"},
		"node":   {"24", "22", "20", "18"},
		"other":  {""},
	}
	appName   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	envKey    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	maxApps   = 50
	maxEnv    = 50
	redisMBs  = []int{32, 64, 128, 256, 512}
	maxAppDir = 512
)

func (f *Funcs) appsAgent() (AppsAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	a, ok := f.Agent.(AppsAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot run apps"}
	}
	return a, nil
}

func (f *Funcs) registerApps(srv *ispmgr.Server) {
	srv.Handle("anvis.app", f.appList)
	srv.Handle("anvis.app.edit", f.appEdit)
	srv.Handle("anvis.app.delete", f.appDelete)
	srv.Handle("anvis.app.suspend", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.appActive(ctx, c, false)
	})
	srv.Handle("anvis.app.resume", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.appActive(ctx, c, true)
	})
	srv.Handle("anvis.app.restart", f.appRestart)
	srv.Handle("anvis.app.log", f.appLog)
	srv.Handle("anvis.redis", f.redisEdit)
	srv.Handle("anvis.container.move", f.containerMove)
	srv.Handle("anvis.container.leave", f.containerLeave)
}

// appOf returns an app the caller may manage (its own, or one of an account it manages).
func (f *Funcs) appOf(ctx context.Context, c *ispmgr.Call, elid string) (store.App, store.Account, error) {
	id, ok := cronID(elid)
	if !ok {
		return store.App{}, store.Account{}, ispmgr.ErrMissedAs("elid", "", elid)
	}
	a, err := f.Store.App(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return a, store.Account{}, ispmgr.ErrMissedAs("elid", "", elid)
		}
		return a, store.Account{}, err
	}
	acc, err := f.Store.Account(ctx, a.Account)
	if err != nil || (a.Account != c.Acting.Name && !mayManage(c.Acting, acc)) {
		return a, acc, ispmgr.ErrMissedAs("elid", "", elid)
	}
	return a, acc, nil
}

// nodeApps is what the account's container runs, as the store has it with apps in place of
// the account's apps (nil: as stored).
func (f *Funcs) nodeApps(ctx context.Context, acc store.Account, apps []store.App) (agent.ContainerApps, error) {
	var err error
	if apps == nil {
		if apps, err = f.Store.Apps(ctx, acc.Name); err != nil {
			return agent.ContainerApps{}, err
		}
	}
	out := agent.ContainerApps{Apps: make([]agent.App, 0, len(apps))}
	if out.PHP, err = f.Store.PHPVersionsOf(ctx, acc.Name); err != nil {
		return out, err
	}
	if n, _ := strconv.Atoi(acc.Limits["limit_cl_maxentryprocs"]); n > 0 {
		out.PHPMaxChildren = min(n, 500)
	}
	if out.RedisMB, err = f.Store.AccountRedis(ctx, acc.Name); err != nil {
		return out, err
	}
	home := path.Join(f.homeBase(), acc.Name, "data")
	for _, a := range apps {
		x := agent.App{Name: a.Name, Command: a.Command, Cwd: home, Socket: a.Socket, Enabled: a.Active && acc.Active,
			Env: parseEnv(a.Env)}
		if a.Dir != "" {
			x.Cwd = path.Join(home, a.Dir)
		}
		switch a.Runtime {
		case "python":
			x.Python = a.Version
		case "node":
			x.Node = a.Version
		}
		out.Apps = append(out.Apps, x)
	}
	return out, nil
}

// writeApps writes what the account's container runs; with apps nil, as stored.
func (f *Funcs) writeApps(ctx context.Context, acc store.Account, apps []store.App) error {
	aa, err := f.appsAgent()
	if err != nil {
		return err
	}
	spec, err := f.nodeApps(ctx, acc, apps)
	if err != nil {
		return err
	}
	_, err = aa.SetContainerApps(ctx, acc.Name, spec)
	return err
}

// changeApp writes the node with one app added, replaced (same id) or removed, and only
// then stores the change; a refused store puts the node back.
func (f *Funcs) changeApp(ctx context.Context, acc store.Account, a store.App, remove bool) (store.App, error) {
	apps, err := f.Store.Apps(ctx, acc.Name)
	if err != nil {
		return a, err
	}
	// the sites this change concerns: the app's before and after
	touched := map[string]bool{}
	if a.Domain != "" {
		touched[a.Domain] = true
	}
	for _, x := range apps {
		if x.ID == a.ID && a.ID != 0 && x.Domain != "" {
			touched[x.Domain] = true
		}
	}
	next := make([]store.App, 0, len(apps)+1)
	for _, x := range apps {
		switch {
		case x.ID != a.ID || a.ID == 0:
			next = append(next, x)
		case !remove:
			next = append(next, a)
		}
	}
	if a.ID == 0 {
		next = append(next, a)
	}
	if err := f.writeApps(ctx, acc, next); err != nil {
		return a, err
	}
	switch {
	case remove:
		err = f.Store.DeleteApp(ctx, a.ID)
	case a.ID == 0:
		a, err = f.Store.CreateApp(ctx, a)
	default:
		err = f.Store.UpdateApp(ctx, a)
	}
	if err != nil {
		_ = f.writeApps(ctx, acc, nil)
		return a, err
	}
	// a moved account's sites follow: to the app now serving them, or back to PHP/files
	return a, f.reapplySites(ctx, acc, touched)
}

// reapplySitesAll writes every site of the account as the store has it (moved or not).
func (f *Funcs) reapplySitesAll(ctx context.Context, acc store.Account) error {
	sites, err := f.Store.Sites(ctx, acc.Name)
	if err != nil || len(sites) == 0 {
		return err
	}
	sa, err := f.sites()
	if err != nil {
		return err
	}
	for _, st := range sites {
		if err := f.applySite(ctx, sa, st); err != nil {
			return err
		}
	}
	return nil
}

// reapplySites writes the named sites of a moved account again (all its sites with nil).
func (f *Funcs) reapplySites(ctx context.Context, acc store.Account, names map[string]bool) error {
	if in, err := f.Store.InContainer(ctx, acc.Name); err != nil || !in || (names != nil && len(names) == 0) {
		return err
	}
	sites, err := f.Store.Sites(ctx, acc.Name)
	if err != nil || len(sites) == 0 {
		return err
	}
	sa, err := f.sites()
	if err != nil {
		return err
	}
	for _, st := range sites {
		if names == nil || names[st.Name] {
			if err := f.applySite(ctx, sa, st); err != nil {
				return err
			}
		}
	}
	return nil
}

// parseEnv reads KEY=value lines (blank lines and # comments skipped).
func parseEnv(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			out[strings.TrimSpace(k)] = v
		}
	}
	return out
}

// checkEnv: at most maxEnv KEY=value lines, plain keys, values of one line.
func checkEnv(text string) (string, bool) {
	var keep []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !envKey.MatchString(strings.TrimSpace(k)) || len(v) > 8192 || strings.ContainsRune(v, 0) {
			return "", false
		}
		keep = append(keep, strings.TrimSpace(k)+"="+v)
	}
	return strings.Join(keep, "\n"), len(keep) <= maxEnv
}

// cleanAppDir: a folder inside the home, given relative to it (a leading ~/ or the home's
// own path is taken off); "" is the home.
func (f *Funcs) cleanAppDir(acc store.Account, dir string) (string, bool) {
	dir = strings.TrimSpace(dir)
	home := path.Join(f.homeBase(), acc.Name, "data")
	dir = strings.TrimPrefix(dir, "~/")
	if dir == "~" || dir == home {
		return "", true
	}
	dir = strings.TrimPrefix(dir, home+"/")
	if dir == "" {
		return "", true
	}
	if strings.HasPrefix(dir, "/") || len(dir) > maxAppDir || strings.ContainsFunc(dir, unicode.IsControl) {
		return "", false
	}
	for _, part := range strings.Split(dir, "/") {
		if part == ".." {
			return "", false
		}
	}
	return path.Clean(dir), true
}

func appRow(a store.App, st map[string]agent.AppState, known bool) ispmgr.Elem {
	state := "unknown"
	var restarts string
	if known {
		if p, ok := st[a.Name]; ok && p.Running {
			state = "running"
			restarts = strconv.Itoa(p.Restarts)
		} else if a.Active {
			state = "starting"
		} else {
			state = "stopped"
		}
	}
	runtime := a.Runtime
	if a.Version != "" {
		runtime += " " + a.Version
	}
	return ispmgr.Elem{
		{Key: "key", Val: s(strconv.FormatInt(a.ID, 10))}, {Key: "name", Val: s(a.Name)},
		{Key: "runtime", Val: s(a.Runtime)}, {Key: "version", Val: s(a.Version)}, {Key: "runtime_name", Val: s(runtime)},
		{Key: "command", Val: s(a.Command)}, {Key: "dir", Val: s(a.Dir)}, {Key: "socket", Val: onOff(a.Socket)},
		{Key: "domain", Val: s(a.Domain)},
		{Key: "active", Val: onOff(a.Active)}, {Key: "state", Val: s(state)}, {Key: "restarts", Val: s(restarts)},
	}
}

func (f *Funcs) appList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	apps, err := f.Store.Apps(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	// what runs now; an account not yet in its container (or no agent) shows "unknown"
	states, known := map[string]agent.AppState{}, false
	if aa, err := f.appsAgent(); err == nil && len(apps) > 0 {
		if list, err := aa.ContainerAppsState(ctx, c.Acting.Name); err == nil {
			known = true
			for _, p := range list {
				states[p.Name] = p
			}
		}
	}
	rows := make([]ispmgr.Elem, 0, len(apps))
	for _, a := range apps {
		rows = append(rows, appRow(a, states, known))
	}
	return ispmgr.List("anvis.app", rows), nil
}

func (f *Funcs) appForm(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	a := store.App{Runtime: "python", Version: "3.12", Active: true}
	if c.Req.ElID != "" {
		var err error
		if a, _, err = f.appOf(ctx, c, c.Req.ElID); err != nil {
			return nil, ispmgr.ErrBadElid(c.Req.ElID)
		}
	}
	return ispmgr.Form("anvis.app.edit",
		ispmgr.Field{Key: "elid", Val: s(c.Req.ElID)}, ispmgr.Field{Key: "name", Val: s(a.Name)},
		ispmgr.Field{Key: "runtime", Val: s(a.Runtime)}, ispmgr.Field{Key: "version", Val: s(a.Version)},
		ispmgr.Field{Key: "command", Val: s(a.Command)}, ispmgr.Field{Key: "dir", Val: s(a.Dir)},
		ispmgr.Field{Key: "env", Val: s(a.Env)}, ispmgr.Field{Key: "socket", Val: onOff(a.Socket)},
		ispmgr.Field{Key: "domain", Val: s(a.Domain)},
		ispmgr.Field{Key: "active", Val: onOff(a.Active)}), nil
}

func (f *Funcs) appEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	if !c.Req.Submit {
		return f.appForm(ctx, c)
	}
	p := c.Req.Params
	has := func(k string) bool { _, ok := p[k]; return ok }
	create := c.Req.ElID == ""
	var a store.App
	var acc store.Account
	if create {
		if acc, err = f.siteOwner(ctx, c); err != nil {
			return nil, err
		}
		a = store.App{Account: acc.Name, Active: true}
		a.Name = strings.TrimSpace(p.Get("name"))
		if !appName.MatchString(a.Name) || strings.HasPrefix(a.Name, "php") || a.Name == "redis" {
			return nil, ispmgr.ErrValueAs("name", "Name", a.Name, "Latin small letters, digits, - and _ (up to 40); not php… or redis")
		}
	} else if a, acc, err = f.appOf(ctx, c, c.Req.ElID); err != nil {
		return nil, err
	}
	target := acc.Name + " " + a.Name
	// the environment may hold a bot's token: never in the journal
	defer func() { f.audit(ctx, c, "anvis.app.edit", target, nil, err) }()

	if create || has("runtime") {
		a.Runtime = strings.TrimSpace(p.Get("runtime"))
		versions, ok := appVersions[a.Runtime]
		if !ok {
			return nil, ispmgr.ErrValueAs("runtime", "Runtime", a.Runtime, "python, node or other")
		}
		a.Version = strings.TrimSpace(p.Get("version"))
		if a.Runtime != "other" && a.Version == "" {
			a.Version = versions[1] // the one most apps are written for
		}
		found := false
		for _, v := range versions {
			found = found || v == a.Version
		}
		if !found {
			return nil, ispmgr.ErrValueAs("version", "Version", a.Version, strings.Join(versions, ", "))
		}
	}
	if create || has("command") {
		a.Command = strings.TrimSpace(p.Get("command"))
		if a.Command == "" || !cronOneLine(a.Command, 4096) {
			return nil, ispmgr.ErrValueAs("command", "Command", "", "One line of up to 4096 characters")
		}
	}
	if has("dir") {
		dir, ok := f.cleanAppDir(acc, p.Get("dir"))
		if !ok {
			return nil, ispmgr.ErrValueAs("dir", "Folder", p.Get("dir"), "A folder inside your home, e.g. www/bot")
		}
		a.Dir = dir
	}
	if has("env") {
		env, ok := checkEnv(p.Get("env"))
		if !ok {
			return nil, ispmgr.ErrValueAs("env", "Environment", "", "KEY=value lines (up to 50)")
		}
		a.Env = env
	}
	if has("socket") {
		a.Socket = p.Get("socket") == "on"
	}
	if has("domain") {
		a.Domain = strings.ToLower(strings.TrimSpace(p.Get("domain")))
	}
	if !a.Socket {
		a.Domain = "" // only an app on its socket can serve a site
	}
	if a.Domain != "" {
		st, err := f.Store.Site(ctx, a.Domain)
		if err != nil || st.Account != acc.Name {
			return nil, ispmgr.ErrValueAs("domain", "Site", a.Domain, "One of your sites")
		}
		apps, err := f.Store.Apps(ctx, acc.Name)
		if err != nil {
			return nil, err
		}
		for _, x := range apps {
			if x.Domain == a.Domain && x.ID != a.ID {
				return nil, &ispmgr.Error{Type: ispmgr.TypeExists, Object: "domain", Value: a.Domain,
					Msg: "The app '" + x.Name + "' serves this site already"}
			}
		}
	}
	if has("active") {
		a.Active = p.Get("active") == "on"
	}
	if create {
		apps, err := f.Store.Apps(ctx, acc.Name)
		if err != nil {
			return nil, err
		}
		for _, x := range apps {
			if x.Name == a.Name {
				return nil, &ispmgr.Error{Type: ispmgr.TypeExists, Object: "name", Value: a.Name,
					Msg: "An app named '" + a.Name + "' exists already"}
			}
		}
		if len(apps) >= maxApps {
			return nil, ispmgr.ErrLimitAs("apps", "You have reached the maximum number of apps ("+strconv.Itoa(maxApps)+")")
		}
	}
	if a, err = f.changeApp(ctx, acc, a, false); err != nil {
		return nil, agentError(err, "command", "")
	}
	return ispmgr.Done("anvis.app.edit").Set("elid", s(strconv.FormatInt(a.ID, 10))), nil
}

func (f *Funcs) appDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	for _, n := range elids(c) {
		a, acc, err := f.appOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		_, err = f.changeApp(ctx, acc, a, true)
		f.audit(ctx, c, "anvis.app.delete", acc.Name+" "+a.Name, nil, err)
		if err != nil {
			return nil, agentError(err, "elid", n)
		}
	}
	return ispmgr.Done("anvis.app.delete"), nil
}

func (f *Funcs) appActive(ctx context.Context, c *ispmgr.Call, active bool) (*ispmgr.Doc, error) {
	action := map[bool]string{true: "anvis.app.resume", false: "anvis.app.suspend"}[active]
	for _, n := range elids(c) {
		a, acc, err := f.appOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		a.Active = active
		_, err = f.changeApp(ctx, acc, a, false)
		f.audit(ctx, c, action, acc.Name+" "+a.Name, nil, err)
		if err != nil {
			return nil, agentError(err, "elid", n)
		}
	}
	return ispmgr.Done(action), nil
}

// containerDown: what the agent says when the account's container does not run yet.
func containerDown(err error) error {
	var e *agent.Error
	if errors.As(err, &e) && (e.Code == agent.CodeRefused || e.Code == agent.CodeNotFound ||
		strings.Contains(e.Message, "No such container") || strings.Contains(e.Message, "is not running")) {
		return &ispmgr.Error{Type: ispmgr.TypeError, Object: "container",
			Msg: "Your hosting has not moved to its container yet: apps start after the move"}
	}
	return err
}

func (f *Funcs) appRestart(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	aa, err := f.appsAgent()
	if err != nil {
		return nil, err
	}
	for _, n := range elids(c) {
		a, acc, err := f.appOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		if !a.Active {
			return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "elid", Value: n, Msg: "The app is stopped: turn it on first"}
		}
		err = aa.RestartApp(ctx, acc.Name, a.Name)
		f.audit(ctx, c, "anvis.app.restart", acc.Name+" "+a.Name, nil, err)
		if err != nil {
			return nil, containerDown(err)
		}
	}
	return ispmgr.Done("anvis.app.restart"), nil
}

func (f *Funcs) appLog(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	aa, err := f.appsAgent()
	if err != nil {
		return nil, err
	}
	a, acc, err := f.appOf(ctx, c, c.Req.ElID)
	if err != nil {
		return nil, err
	}
	text, err := aa.AppLog(ctx, acc.Name, a.Name)
	if err != nil {
		return nil, containerDown(err)
	}
	return ispmgr.Form("anvis.app.log", ispmgr.Field{Key: "elid", Val: s(c.Req.ElID)},
		ispmgr.Field{Key: "name", Val: s(a.Name)}, ispmgr.Field{Key: "log", Val: s(text)}), nil
}

// redisEdit shows or sets the account's own Redis (memory_mb 0: off).
func (f *Funcs) redisEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	acc, err := f.Store.Account(ctx, c.Acting.Name)
	if err != nil || acc.Level != ispmgr.LevelUser {
		return nil, &ispmgr.Error{Type: ispmgr.TypeAccess, Msg: "Only a hosting account has its own Redis"}
	}
	home := path.Join(f.homeBase(), acc.Name, "data")
	form := func(mb int) *ispmgr.Doc {
		sizes := make([]string, len(redisMBs))
		for i, m := range redisMBs {
			sizes[i] = strconv.Itoa(m)
		}
		return ispmgr.Form("anvis.redis", ispmgr.Field{Key: "enabled", Val: onOff(mb > 0)},
			ispmgr.Field{Key: "memory_mb", Val: s(strconv.Itoa(mb))}, ispmgr.Field{Key: "sizes", Val: s(strings.Join(sizes, ","))},
			ispmgr.Field{Key: "socket", Val: s(home + "/.anvis/run/redis.sock")})
	}
	mb, err := f.Store.AccountRedis(ctx, acc.Name)
	if err != nil {
		return nil, err
	}
	if !c.Req.Submit {
		return form(mb), nil
	}
	defer func() { f.audit(ctx, c, "anvis.redis", acc.Name, nil, err) }()
	next := 0
	if c.Req.Params.Get("enabled") == "on" {
		next, _ = strconv.Atoi(c.Req.Params.Get("memory_mb"))
		ok := false
		for _, m := range redisMBs {
			ok = ok || m == next
		}
		if !ok {
			return nil, ispmgr.ErrValueAs("memory_mb", "Memory", c.Req.Params.Get("memory_mb"), "32, 64, 128, 256 or 512 MB")
		}
	}
	if err := f.Store.SetAccountRedis(ctx, acc.Name, next); err != nil {
		return nil, err
	}
	if err := f.writeApps(ctx, acc, nil); err != nil {
		_ = f.Store.SetAccountRedis(ctx, acc.Name, mb) // the node refused: as it was
		return nil, agentError(err, "memory_mb", "")
	}
	return form(next), nil
}

// containerLimits: the plan's LVE-style limits as the container takes them (one core, 1 GB
// and 100 processes where the plan says nothing).
func containerLimits(l store.Limits) agent.ContainerLimits {
	num := func(k string, def int) int {
		if n, err := strconv.Atoi(strings.TrimSpace(l[k])); err == nil && n > 0 {
			return n
		}
		return def
	}
	return agent.ContainerLimits{CPU: num("limit_cl_cpu", 100), MemoryMB: max(num("limit_cl_pmem", 1024), 128),
		IOKBps: num("limit_cl_io", 0), NProc: max(num("limit_cl_nproc", 100), 20)}
}

// containerLeave (staff): the way back from anvis.container.move, account by account: its
// sites are written for the node's own PHP again, then its container goes (its apps stay in
// the store, stopped with it). Refused by the node, the account stays moved as it was.
func (f *Funcs) containerLeave(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if !isAdmin(c.Acting) {
		return nil, &ispmgr.Error{Type: ispmgr.TypeAccess, Msg: "Only staff move accounts"}
	}
	ca, err := f.containerAgent()
	if err != nil {
		return nil, err
	}
	done := ispmgr.Done("anvis.container.leave")
	for _, n := range elids(c) {
		acc, err := f.Store.Account(ctx, n)
		if err != nil || !mayManageUser(c.Acting, acc) {
			return nil, ispmgr.ErrMissedAs("elid", "", n)
		}
		in, err := f.Store.InContainer(ctx, acc.Name)
		if err == nil && in {
			since, _ := f.Store.ContainerSince(ctx, acc.Name)
			if err = f.Store.UnmarkInContainer(ctx, acc.Name); err == nil {
				if err = f.reapplySitesAll(ctx, acc); err != nil {
					// the sites stay with the container that still serves them
					_ = f.Store.MarkInContainer(ctx, acc.Name, since)
					_ = f.reapplySitesAll(ctx, acc)
				}
			}
			if err == nil {
				if err = ca.SetSSHAccess(ctx, acc.Name, false); err == nil {
					err = ca.RemoveContainer(ctx, acc.Name)
				}
				if err == nil {
					// back on the node: its cron jobs run there, CageFS as its plan has it
					if err = f.setAccountCron(ctx, acc); err == nil {
						err = f.Agent.ApplyLVE(ctx, acc.Name, lveFor(acc.Limits, false), false)
					}
				}
			}
		}
		f.audit(ctx, c, "anvis.container.leave", acc.Name, nil, err)
		if err != nil {
			return nil, agentError(err, "elid", n)
		}
	}
	return done, nil
}

// containerMove (staff): the account's processes move into its own container with its plan's
// limits — apps, PHP-FPM and Redis as stored, SSH by the plan's shell access. Run again, it
// brings the container in line with the plan.
func (f *Funcs) containerMove(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if !isAdmin(c.Acting) {
		return nil, &ispmgr.Error{Type: ispmgr.TypeAccess, Msg: "Only staff move accounts"}
	}
	if _, err := f.containerAgent(); err != nil {
		return nil, err
	}
	done := ispmgr.Done("anvis.container.move")
	for _, n := range elids(c) {
		acc, err := f.Store.Account(ctx, n)
		if err != nil || !mayManageUser(c.Acting, acc) {
			return nil, ispmgr.ErrMissedAs("elid", "", n)
		}
		was, err := f.Store.InContainer(ctx, acc.Name)
		if err == nil && !was {
			err = f.Store.MarkInContainer(ctx, acc.Name, time.Now().Unix())
		}
		var action string
		if err == nil {
			action, err = f.syncContainer(ctx, acc)
		}
		if err == nil {
			// PHP and app sites now go to the container
			err = f.reapplySites(ctx, acc, nil)
		}
		if err != nil && !was {
			// not marked moved when it did not move; sites back to the node's own PHP
			_ = f.Store.UnmarkInContainer(ctx, acc.Name)
			_ = f.reapplySitesAll(ctx, acc)
			_ = f.setAccountCron(ctx, acc)
			_ = f.Agent.ApplyLVE(ctx, acc.Name, lveFor(acc.Limits, false), false)
		}
		f.audit(ctx, c, "anvis.container.move", acc.Name, map[string]string{"action": action}, err)
		if err != nil {
			return nil, agentError(err, "elid", n)
		}
		done.Set("action", s(action))
	}
	return done, nil
}
