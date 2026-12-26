package ispfuncs

import (
	"context"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

type fakeContainer struct {
	limits    agent.ContainerLimits
	suspended bool
}

func (f *fakeAgent) SetContainerApps(_ context.Context, account string, a agent.ContainerApps) (bool, error) {
	if err := f.note("container.apps", account); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.apps == nil {
		f.apps = map[string]agent.ContainerApps{}
	}
	f.apps[account] = a
	_, running := f.containers[account]
	return running, nil
}

func (f *fakeAgent) ContainerAppsState(_ context.Context, account string) ([]agent.AppState, error) {
	if err := f.note("container.apps.status", account); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.containers[account]; !ok {
		return nil, &agent.Error{Op: "container.apps.status", Code: agent.CodeFailed, Message: "Error: No such container: anvis-" + account}
	}
	return f.appStates[account], nil
}

func (f *fakeAgent) RestartApp(_ context.Context, account, name string) error {
	if err := f.note("container.app.restart", account+" "+name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.containers[account]; !ok {
		return &agent.Error{Op: "container.app.restart", Code: agent.CodeFailed, Message: "Error response from daemon: No such container: anvis-" + account}
	}
	return nil
}

func (f *fakeAgent) AppLog(_ context.Context, account, name string) (string, error) {
	if err := f.note("container.app.log", account+" "+name); err != nil {
		return "", err
	}
	return "log of " + name + "\n", nil
}

func (f *fakeAgent) EnsureContainer(_ context.Context, account string, l agent.ContainerLimits, suspended bool) (string, error) {
	if err := f.note("container.ensure", account); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.containers == nil {
		f.containers = map[string]fakeContainer{}
	}
	action := "updated"
	if _, ok := f.containers[account]; !ok {
		action = "created"
	}
	f.containers[account] = fakeContainer{limits: l, suspended: suspended}
	return action, nil
}

func (f *fakeAgent) RemoveContainer(_ context.Context, account string) error {
	if err := f.note("container.remove", account); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.containers, account)
	return nil
}

func (f *fakeAgent) SetSSHAccess(_ context.Context, account string, enabled bool) error {
	if err := f.note("ssh.access", account); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ssh == nil {
		f.ssh = map[string]bool{}
	}
	f.ssh[account] = enabled
	return nil
}

func TestAppsOfAnAccount(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	as := func(fn string, v url.Values) doc {
		t.Helper()
		v.Set("su", "uxs1")
		return e.call(t, admin(), fn, v)
	}
	d := as("anvis.app.edit", url.Values{"sok": {"ok"}, "name": {"bot"}, "runtime": {"python"}, "version": {"3.12"},
		"command": {"python bot.py"}, "dir": {"~/www/bot"}, "env": {"BOT_TOKEN=12:ab=c\n# a note\n\nTZ=Asia/Tashkent"}})
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	spec := e.agent.apps["uxs1"]
	want := agent.App{Name: "bot", Command: "python bot.py", Cwd: "/var/www/uxs1/data/www/bot", Python: "3.12",
		Env: map[string]string{"BOT_TOKEN": "12:ab=c", "TZ": "Asia/Tashkent"}, Enabled: true}
	if len(spec.Apps) != 1 || !reflect.DeepEqual(spec.Apps[0], want) {
		t.Fatalf("%+v", spec.Apps)
	}
	php, _ := e.st.PHPVersionsOf(ctx, "uxs1")
	if !reflect.DeepEqual(spec.PHP, php) || spec.RedisMB != 0 {
		t.Fatalf("%+v %v", spec, php)
	}
	// a Node.js site backend: the version the most apps want by default, on a socket
	if d := as("anvis.app.edit", url.Values{"sok": {"ok"}, "name": {"api"}, "runtime": {"node"}, "command": {"node app.js"},
		"socket": {"on"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	list := as("anvis.app", url.Values{})
	if len(list.Elem) != 2 || text(t, list.Elem[0]["name"]) != "api" || text(t, list.Elem[0]["runtime_name"]) != "node 22" ||
		text(t, list.Elem[1]["dir"]) != "www/bot" || text(t, list.Elem[1]["state"]) != "unknown" {
		t.Fatalf("%+v", list.Elem)
	}
	if strings.Contains(strings.Join(e.agent.calls, " "), "12:ab") {
		t.Fatal("the environment reached a log line")
	}
	journal, _ := e.st.AuditLog(ctx, 50)
	for _, j := range journal {
		if strings.Contains(j.Target+" "+strings.Join(mapValues(j.Params), " "), "12:ab") {
			t.Fatal("the environment reached the journal:", j)
		}
	}

	botID := text(t, list.Elem[1]["key"])
	// changes: the node first
	if d := as("anvis.app.edit", url.Values{"sok": {"ok"}, "elid": {botID}, "command": {"python main.py"}, "version": {"3.14"},
		"runtime": {"python"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if a := e.agent.apps["uxs1"].Apps[1]; a.Command != "python main.py" || a.Python != "3.14" || a.Env["TZ"] == "" {
		t.Fatalf("%+v", a)
	}
	e.agent.failNext = "container.apps:invalid"
	if d := as("anvis.app.edit", url.Values{"sok": {"ok"}, "elid": {botID}, "command": {"python other.py"}}); d.Error == nil {
		t.Fatal("the node refused; the panel must too")
	}
	if a, _ := e.st.Apps(ctx, "uxs1"); a[1].Command != "python main.py" {
		t.Fatal("stored what the node refused:", a[1].Command)
	}
	if d := as("anvis.app.suspend", url.Values{"elid": {botID}}); d.Error != nil || e.agent.apps["uxs1"].Apps[1].Enabled {
		t.Fatalf("%+v %+v", d.Error, e.agent.apps["uxs1"].Apps[1])
	}
	if d := as("anvis.app.restart", url.Values{"elid": {botID}}); errOf(d) != "error/elid" {
		t.Fatalf("a stopped app restarted: %+v", d.Error)
	}
	_ = as("anvis.app.resume", url.Values{"elid": {botID}})
	// not moved yet: the panel says so
	if d := as("anvis.app.restart", url.Values{"elid": {botID}}); errOf(d) != "error/container" {
		t.Fatalf("%+v", d.Error)
	}
	if d := as("anvis.app.log", url.Values{"elid": {botID}}); d.Error != nil || text(t, d.raw["log"]) != "log of bot\n" {
		t.Fatalf("%+v %s", d.Error, d.raw["log"])
	}

	for _, bad := range []url.Values{
		{"name": {"php83"}, "runtime": {"other"}, "command": {"x"}},
		{"name": {"redis"}, "runtime": {"other"}, "command": {"x"}},
		{"name": {"../x"}, "runtime": {"other"}, "command": {"x"}},
		{"name": {"bot"}, "runtime": {"other"}, "command": {"x"}}, // taken
		{"name": {"j"}, "runtime": {"java"}, "command": {"x"}},
		{"name": {"p"}, "runtime": {"python"}, "version": {"2.7"}, "command": {"x"}},
		{"name": {"n"}, "runtime": {"node"}, "version": {"8"}, "command": {"x"}},
		{"name": {"c"}, "runtime": {"other"}, "command": {"a\nb"}},
		{"name": {"d"}, "runtime": {"other"}, "command": {"x"}, "dir": {"../../etc"}},
		{"name": {"d"}, "runtime": {"other"}, "command": {"x"}, "dir": {"/etc"}},
		{"name": {"v"}, "runtime": {"other"}, "command": {"x"}, "env": {"A B=1"}},
		{"name": {"v"}, "runtime": {"other"}, "command": {"x"}, "env": {"no equals sign"}},
	} {
		bad.Set("sok", "ok")
		if d := as("anvis.app.edit", bad); d.Error == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	if n, _ := e.st.CountApps(ctx, "uxs1"); n != 2 {
		t.Fatal("a refused app was stored:", n)
	}
	// another account cannot see or touch them
	other := url.Values{"elid": {botID}, "su": {"custom"}}
	if d := e.call(t, admin(), "anvis.app.delete", other); errOf(d) != "missed/elid" {
		t.Fatalf("%+v", d.Error)
	}
	if d := e.call(t, admin(), "anvis.app", url.Values{"su": {"custom"}}); len(d.Elem) != 0 {
		t.Fatal("another account's apps listed")
	}
	if d := as("anvis.app.delete", url.Values{"elid": {botID}}); d.Error != nil || len(e.agent.apps["uxs1"].Apps) != 1 {
		t.Fatalf("%+v", d.Error)
	}
}

func mapValues(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func TestRedisAndTheMoveIntoAContainer(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	as := func(fn string, v url.Values) doc {
		t.Helper()
		v.Set("su", "uxs1")
		return e.call(t, admin(), fn, v)
	}
	if d := as("anvis.redis", url.Values{}); text(t, d.raw["enabled"]) != "off" ||
		text(t, d.raw["socket"]) != "/var/www/uxs1/data/.anvis/run/redis.sock" {
		t.Fatalf("%v", d.raw)
	}
	if d := as("anvis.redis", url.Values{"sok": {"ok"}, "enabled": {"on"}, "memory_mb": {"100"}}); d.Error == nil {
		t.Fatal("a size not offered")
	}
	if d := as("anvis.redis", url.Values{"sok": {"ok"}, "enabled": {"on"}, "memory_mb": {"64"}}); d.Error != nil ||
		e.agent.apps["uxs1"].RedisMB != 64 {
		t.Fatalf("%+v %+v", d.Error, e.agent.apps["uxs1"])
	}
	e.agent.failNext = "container.apps:failed"
	_ = as("anvis.redis", url.Values{"sok": {"ok"}, "enabled": {"off"}})
	if mb, _ := e.st.AccountRedis(ctx, "uxs1"); mb != 64 {
		t.Fatal("the node refused, the store changed:", mb)
	}

	// suspending an account not moved yet leaves containers alone
	_ = e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	_ = e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if len(e.agent.containers) != 0 {
		t.Fatal("a container for an account not moved")
	}
	// only staff move accounts
	if d := e.call(t, "uxs1:uxs1 pw", "anvis.container.move", url.Values{"elid": {"uxs1"}}); d.Error == nil {
		t.Fatal("an account moved itself")
	}
	_, _ = e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error {
		a.Limits["limit_cl_cpu"], a.Limits["limit_cl_pmem"], a.Limits["limit_cl_nproc"], a.Limits["limit_shell"] = "150", "768", "60", "on"
		return nil
	})
	if d := as("scheduler.edit", url.Values{"sok": {"ok"}, "command": {"php a.php"}, "schedule_type": {"type_expert"},
		"active": {"on"}, "input_min": {"5"}, "input_hour": {"*"}, "input_dmonth": {"*"}, "input_month": {"*"}, "input_dweek": {"*"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	e.agent.failNext = "container.ensure:failed"
	if d := e.call(t, admin(), "anvis.container.move", url.Values{"elid": {"uxs1"}}); d.Error == nil {
		t.Fatal("a failed move reported done")
	}
	if in, _ := e.st.InContainer(ctx, "uxs1"); in {
		t.Fatal("marked moved after a failed move")
	}
	if mb, _ := e.st.AccountRedis(ctx, "uxs1"); mb != 64 {
		t.Fatal("a failed move lost the account's settings")
	}
	if d := e.call(t, admin(), "anvis.container.move", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	c := e.agent.containers["uxs1"]
	if c.limits != (agent.ContainerLimits{CPU: 150, MemoryMB: 768, NProc: 60}) || c.suspended || !e.agent.ssh["uxs1"] {
		t.Fatalf("%+v ssh=%v", c, e.agent.ssh)
	}
	// in its container CageFS is off (sshd would run the SSH gate inside the cage)
	if l := e.agent.users["uxs1"].lve; l.CageFS || l.Speed != 150 {
		t.Fatalf("LVE in the container: %+v", l)
	}
	// and its cron jobs run there
	if ct := e.agent.crontabs["uxs1"]; !ct.inContainer || len(ct.jobs) != 1 {
		t.Fatalf("crontab after the move: %+v", ct)
	}
	if d := as("scheduler.edit", url.Values{"sok": {"ok"}, "command": {"php b.php"}, "schedule_type": {"type_expert"},
		"active": {"on"}, "input_min": {"5"}, "input_hour": {"*"}, "input_dmonth": {"*"}, "input_month": {"*"}, "input_dweek": {"*"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if ct := e.agent.crontabs["uxs1"]; !ct.inContainer || len(ct.jobs) != 2 {
		t.Fatalf("a new job of a moved account: %+v", ct)
	}
	_, _ = e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error { a.Limits["limit_cl_cagefs"] = "on"; return nil })
	if d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "limit_cl_cpu": {"150"}, "limit_cl_pmem": {"700"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if l := e.agent.users["uxs1"].lve; l.CageFS {
		t.Fatalf("a new plan turned CageFS on in the container: %+v", l)
	}
	// its PHP site now runs on the container's FPM of its version
	if b := e.agent.sites["a.uz"].Backend; b.Kind != "php" || b.Handler != "container" || b.Version != "74" {
		t.Fatalf("a.uz after the move: %+v", b)
	}
	if spec := e.agent.apps["uxs1"]; !reflect.DeepEqual(spec.PHP, []string{"7.4"}) {
		t.Fatalf("FPM versions: %v", spec.PHP)
	}
	// a site given another PHP: the container runs that FPM before nginx is sent there
	if d := as("webdomain.edit", url.Values{"sok": {"ok"}, "elid": {"a.uz"}, "php_lsapi_version": {"8.4"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if spec := e.agent.apps["uxs1"]; !reflect.DeepEqual(spec.PHP, []string{"8.4"}) {
		t.Fatalf("FPM versions after the change: %v", spec.PHP)
	}
	// refused there: the site stays as it was
	e.agent.failNext = "container.apps:failed"
	if d := as("webdomain.edit", url.Values{"sok": {"ok"}, "elid": {"a.uz"}, "php_lsapi_version": {"7.4"}}); d.Error == nil {
		t.Fatal("a version the container refused was taken")
	}
	if st, _ := e.st.Site(ctx, "a.uz"); st.PHPVersion != "8.4" {
		t.Fatalf("the store took a refused version: %+v", st.PHPVersion)
	}
	if d := as("webdomain.edit", url.Values{"sok": {"ok"}, "elid": {"a.uz"}, "php_lsapi_version": {"7.4"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if spec := e.agent.apps["uxs1"]; !reflect.DeepEqual(spec.PHP, []string{"7.4"}) {
		t.Fatalf("FPM versions back: %v", spec.PHP)
	}
	// an app on its socket serves a site: nginx goes to it; stopped, the site is PHP again
	d := as("anvis.app.edit", url.Values{"sok": {"ok"}, "name": {"api"}, "runtime": {"node"}, "command": {"node app.js"},
		"socket": {"on"}, "domain": {"a.uz"}})
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if b := e.agent.sites["a.uz"].Backend; b.Kind != "container_app" || b.App != "api" {
		t.Fatalf("a.uz with its app: %+v", b)
	}
	apiID := text(t, d.raw["elid"])
	if d := as("anvis.app.edit", url.Values{"sok": {"ok"}, "name": {"api2"}, "runtime": {"node"}, "command": {"node b.js"},
		"socket": {"on"}, "domain": {"a.uz"}}); errOf(d) != "exists/domain" {
		t.Fatalf("two apps for one site: %+v", d.Error)
	}
	if d := as("anvis.app.edit", url.Values{"sok": {"ok"}, "name": {"api3"}, "runtime": {"node"}, "command": {"node b.js"},
		"socket": {"on"}, "domain": {"f.uz"}}); errOf(d) != "value/domain" {
		t.Fatalf("another account's site: %+v", d.Error)
	}
	_ = as("anvis.app.suspend", url.Values{"elid": {apiID}})
	if b := e.agent.sites["a.uz"].Backend; b.Handler != "container" {
		t.Fatalf("a.uz with its app stopped: %+v", b)
	}
	_ = as("anvis.app.resume", url.Values{"elid": {apiID}})
	// the way back: sites on the node's PHP again, the container gone, the apps kept
	if d := e.call(t, "uxs1:uxs1 pw", "anvis.container.leave", url.Values{"elid": {"uxs1"}}); d.Error == nil {
		t.Fatal("an account moved itself back")
	}
	e.agent.failNext = "web.apply:failed"
	if d := e.call(t, admin(), "anvis.container.leave", url.Values{"elid": {"uxs1"}}); d.Error == nil {
		t.Fatal("a refused way back reported done")
	}
	if in, _ := e.st.InContainer(ctx, "uxs1"); !in || e.agent.containers["uxs1"].limits.CPU == 0 {
		t.Fatal("a refused way back left the account half moved")
	}
	if d := e.call(t, admin(), "anvis.container.leave", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if in, _ := e.st.InContainer(ctx, "uxs1"); in {
		t.Fatal("still marked moved")
	}
	if _, ok := e.agent.containers["uxs1"]; ok || e.agent.ssh["uxs1"] {
		t.Fatal("the container stayed")
	}
	if b := e.agent.sites["a.uz"].Backend; b.Kind != "php" || b.Handler == "container" {
		t.Fatalf("a.uz after leaving: %+v", b)
	}
	if !e.agent.users["uxs1"].lve.CageFS {
		t.Fatal("back on the node without its plan's CageFS")
	}
	if ct := e.agent.crontabs["uxs1"]; ct.inContainer || len(ct.jobs) != 2 {
		t.Fatalf("crontab back on the node: %+v", ct)
	}
	if n, _ := e.st.CountApps(ctx, "uxs1"); n == 0 {
		t.Fatal("the apps were lost")
	}
	if d := e.call(t, admin(), "anvis.container.leave", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatal("leaving twice:", d.Error)
	}
	if d := e.call(t, admin(), "anvis.container.move", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	// it follows the account: suspended, resumed, a new plan, gone
	_ = e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	if !e.agent.containers["uxs1"].suspended || e.agent.ssh["uxs1"] {
		t.Fatalf("suspended account: %+v ssh=%v", e.agent.containers["uxs1"], e.agent.ssh["uxs1"])
	}
	_ = e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if e.agent.containers["uxs1"].suspended || !e.agent.ssh["uxs1"] {
		t.Fatal("not resumed")
	}
	if d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "limit_cl_pmem": {"2048"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if e.agent.containers["uxs1"].limits.MemoryMB != 2048 {
		t.Fatalf("new plan not applied: %+v", e.agent.containers["uxs1"])
	}
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if _, ok := e.agent.containers["uxs1"]; ok || e.agent.ssh["uxs1"] {
		t.Fatal("the container stayed")
	}
	if in, _ := e.st.InContainer(ctx, "uxs1"); in {
		t.Fatal("the mark stayed")
	}
}

func TestANewAccountStartsInItsContainer(t *testing.T) {
	e := newWriteEnv(t)
	e.funcs.NewInContainer = true
	ctx := context.Background()
	create := func(name string) doc {
		return e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "name": {name}, "passwd": {"New pw 1"},
			"confirm": {"New pw 1"}, "preset": {"nano"}, "limit_cl_cagefs": {"on"}, "limit_shell": {"on"},
			"limit_cl_cpu": {"50"}, "limit_cl_pmem": {"512"}, "limit_cl_nproc": {"30"}})
	}
	if d := create("uxs9"); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if in, _ := e.st.InContainer(ctx, "uxs9"); !in {
		t.Fatal("a new account on the node")
	}
	c, ok := e.agent.containers["uxs9"]
	if !ok || c.limits != (agent.ContainerLimits{CPU: 50, MemoryMB: 512, NProc: 30}) || c.suspended || !e.agent.ssh["uxs9"] {
		t.Fatalf("%+v ssh=%v", c, e.agent.ssh)
	}
	if e.agent.users["uxs9"].lve.CageFS {
		t.Fatal("CageFS on in the container")
	}
	// the node refuses the container: the account is made all the same, on the node, caged
	e.agent.failNext = "container.ensure:failed"
	if d := create("uxs8"); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if in, _ := e.st.InContainer(ctx, "uxs8"); in {
		t.Fatal("marked moved without a container")
	}
	if _, err := e.st.Account(ctx, "uxs8"); err != nil || !e.agent.users["uxs8"].lve.CageFS {
		t.Fatalf("the account without its container: %v %+v", err, e.agent.users["uxs8"])
	}
}
