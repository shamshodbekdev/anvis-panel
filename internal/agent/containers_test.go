package agent

import (
	"context"
	"sort"
	"strings"
	"sync"
	"testing"
)

// The container operations send exactly the fields agent/src/container.rs and ssh.rs take.
func TestContainerCallsSendTheAgentsFields(t *testing.T) {
	var got sync.Map
	f := startFake(t, func(op string, args map[string]any) (any, *Error) {
		got.Store(op, args)
		switch op {
		case "container.ensure":
			return map[string]any{"action": "created"}, nil
		case "container.apps":
			return map[string]any{"reloaded": true, "apps": 1}, nil
		case "container.apps.status":
			return map[string]any{"ok": true, "procs": []map[string]any{{"name": "bot", "running": true, "pid": 9, "since": 5, "restarts": 2}}}, nil
		case "container.app.log":
			return map[string]any{"name": "bot", "text": "hi\n"}, nil
		}
		return map[string]any{}, nil
	})
	c := &Client{Socket: f.path}
	defer c.Close()
	ctx := context.Background()
	if a, err := c.EnsureContainer(ctx, "u1", ContainerLimits{CPU: 100, MemoryMB: 512, NProc: 50}, false); err != nil || a != "created" {
		t.Fatal(a, err)
	}
	if r, err := c.SetContainerApps(ctx, "u1", ContainerApps{}); err != nil || !r {
		t.Fatal(r, err)
	}
	st, err := c.ContainerAppsState(ctx, "u1")
	if err != nil || len(st) != 1 || st[0] != (AppState{Name: "bot", Running: true, PID: 9, Since: 5, Restarts: 2}) {
		t.Fatal(st, err)
	}
	if l, err := c.AppLog(ctx, "u1", "bot"); err != nil || l != "hi\n" {
		t.Fatal(l, err)
	}
	for _, err := range []error{c.RestartApp(ctx, "u1", "bot"), c.SetSSHAccess(ctx, "u1", true), c.RemoveContainer(ctx, "u1")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	keys := func(op string) string {
		a, ok := got.Load(op)
		if !ok {
			return "not called"
		}
		var k []string
		for key := range a.(map[string]any) {
			k = append(k, key)
		}
		sort.Strings(k)
		return strings.Join(k, ",")
	}
	for op, want := range map[string]string{
		"container.ensure": "account,limits,suspended", "container.remove": "account",
		"container.apps":        "account,apps,php", // no Redis, no children: the agent's defaults
		"container.apps.status": "account", "container.app.restart": "account,name",
		"container.app.log": "account,name", "ssh.access": "account,enabled",
	} {
		if k := keys(op); k != want {
			t.Errorf("%s sent %s, want %s", op, k, want)
		}
	}
	a, _ := got.Load("container.apps")
	if a.(map[string]any)["apps"] == nil || a.(map[string]any)["php"] == nil {
		t.Error("lists sent as null; the agent wants lists")
	}
	_, _ = c.SetContainerApps(ctx, "u1", ContainerApps{RedisMB: 32, PHPMaxChildren: 4,
		Apps: []App{{Name: "bot", Command: "python bot.py", Python: "3.12", Enabled: true}}})
	a, _ = got.Load("container.apps")
	m := a.(map[string]any)
	if m["redis"].(map[string]any)["maxmemory_mb"] != float64(32) || m["php_max_children"] != float64(4) {
		t.Errorf("%v", m)
	}
	app := m["apps"].([]any)[0].(map[string]any)
	if _, ok := app["node"]; ok || app["python"] != "3.12" || app["enabled"] != true {
		t.Errorf("%v", app)
	}
}

// PostgreSQL: the fields agent/src/pg.rs takes.
func TestPostgresCallsSendTheAgentsFields(t *testing.T) {
	var got sync.Map
	f := startFake(t, func(op string, args map[string]any) (any, *Error) {
		got.Store(op, args)
		if op == "pg.sizes" {
			return map[string]any{"sizes": map[string]any{"u1_a": 8192}}, nil
		}
		return map[string]any{}, nil
	})
	c := &Client{Socket: f.path}
	defer c.Close()
	ctx := context.Background()
	for _, err := range []error{c.PGCreateDB(ctx, "u1", "u1_a"), c.PGSetUser(ctx, "u1", "u1_a", "SCRAM-SHA-256$x", []string{"u1_a"}, 10),
		c.PGDropUser(ctx, "u1", "u1_a", nil), c.PGSuspend(ctx, "u1", true), c.PGDropDB(ctx, "u1", "u1_a")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if sz, err := c.PGSizes(ctx, "u1"); err != nil || sz["u1_a"] != 8192 {
		t.Fatal(sz, err)
	}
	keys := func(op string) string {
		a, _ := got.Load(op)
		var k []string
		for key := range a.(map[string]any) {
			k = append(k, key)
		}
		sort.Strings(k)
		return strings.Join(k, ",")
	}
	for op, want := range map[string]string{"pg.db.create": "account,name", "pg.db.drop": "account,name",
		"pg.user.set": "account,conn_limit,grant,hash,name", "pg.user.drop": "account,databases,name",
		"pg.suspend": "account,suspended", "pg.sizes": "account"} {
		if k := keys(op); k != want {
			t.Errorf("%s sent %s, want %s", op, k, want)
		}
	}
	_ = c.PGSetUser(ctx, "u1", "u1_a", "", nil, 0)
	a, _ := got.Load("pg.user.set")
	if m := a.(map[string]any); m["grant"] == nil || m["hash"] != nil || m["conn_limit"] != nil {
		t.Errorf("%v", m)
	}
}

// MySQL limits and the watchdog: the fields agent/src/db.rs takes.
func TestDBLimitsAndWatchdogFields(t *testing.T) {
	var got sync.Map
	f := startFake(t, func(op string, args map[string]any) (any, *Error) {
		got.Store(op, args)
		if op == "db.watchdog" {
			return map[string]any{"stopped": []any{map[string]any{"account": "u1", "user": "u1_a", "seconds": 400}}}, nil
		}
		return map[string]any{"users": 1}, nil
	})
	c := &Client{Socket: f.path}
	defer c.Close()
	ctx := context.Background()
	if err := c.SetDBLimits(ctx, "u1", DBLimits{MaxUserConnections: 20}); err != nil {
		t.Fatal(err)
	}
	a, _ := got.Load("db.limits")
	l := a.(map[string]any)["limits"].(map[string]any)
	if l["max_user_connections"] != float64(20) || len(l) != 4 {
		t.Fatalf("%v", l)
	}
	st, err := c.DBWatchdog(ctx, 300)
	if err != nil || len(st) != 1 || st[0].Seconds != 400 || st[0].Account != "u1" {
		t.Fatal(st, err)
	}
	if w, _ := got.Load("db.watchdog"); w.(map[string]any)["max_seconds"] != float64(300) {
		t.Fatal(w)
	}
}

// web.traffic's answer as agent/src/web/traffic.rs gives it.
func TestWebTrafficAnswer(t *testing.T) {
	f := startFake(t, func(op string, _ map[string]any) (any, *Error) {
		return map[string]any{"hosts": map[string]any{"a.uz": 2110}, "lines": 3, "skipped": 1, "pending": true}, nil
	})
	c := &Client{Socket: f.path}
	defer c.Close()
	tr, err := c.WebTraffic(context.Background())
	if err != nil || tr.Hosts["a.uz"] != 2110 || tr.Lines != 3 || tr.Skipped != 1 || !tr.Pending {
		t.Fatal(tr, err)
	}
}
