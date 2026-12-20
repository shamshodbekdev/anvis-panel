package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestApps(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	bot, err := st.CreateApp(ctx, App{Account: "u1", Name: "bot", Runtime: "python", Version: "3.12", Command: "python bot.py",
		Dir: "www/bot", Env: "TZ=Asia/Tashkent", Active: true})
	if err != nil || bot.ID == 0 {
		t.Fatal(bot, err)
	}
	if _, err := st.CreateApp(ctx, App{Account: "u1", Name: "bot", Runtime: "other", Command: "x"}); !errors.Is(err, ErrExists) {
		t.Fatal("a second app of the same name:", err)
	}
	web, _ := st.CreateApp(ctx, App{Account: "u1", Name: "api", Runtime: "node", Version: "22", Command: "node app.js", Socket: true, Active: true})
	_, _ = st.CreateApp(ctx, App{Account: "u2", Name: "bot", Runtime: "other", Command: "true"})
	apps, err := st.Apps(ctx, "u1")
	if err != nil || len(apps) != 2 || apps[0] != web || apps[1] != bot {
		t.Fatalf("%+v %v", apps, err)
	}
	bot.Command, bot.Active, bot.Version = "python main.py", false, "3.14"
	if err := st.UpdateApp(ctx, bot); err != nil {
		t.Fatal(err)
	}
	if got, err := st.App(ctx, bot.ID); err != nil || got != bot {
		t.Fatal(got, err)
	}
	if n, _ := st.CountApps(ctx, "u1"); n != 2 {
		t.Error(n)
	}
	if err := st.DeleteApp(ctx, web.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.App(ctx, web.ID); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}

	if mb, err := st.AccountRedis(ctx, "u1"); err != nil || mb != 0 {
		t.Fatal(mb, err)
	}
	for _, mb := range []int{64, 128} {
		if err := st.SetAccountRedis(ctx, "u1", mb); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.AccountRedis(ctx, "u1"); got != mb {
			t.Fatal(got, mb)
		}
	}
	_ = st.SetAccountRedis(ctx, "u1", 0)
	if got, _ := st.AccountRedis(ctx, "u1"); got != 0 {
		t.Fatal("Redis left on:", got)
	}
	_ = st.SetAccountRedis(ctx, "u1", 64)
	if in, err := st.InContainer(ctx, "u1"); err != nil || in {
		t.Fatal(in, err)
	}
	for range 2 { // again: the first move's time stays
		if err := st.MarkInContainer(ctx, "u1", 5); err != nil {
			t.Fatal(err)
		}
	}
	if in, _ := st.InContainer(ctx, "u1"); !in {
		t.Fatal("not marked")
	}
	_ = st.UnmarkInContainer(ctx, "u1")
	if in, _ := st.InContainer(ctx, "u1"); in {
		t.Fatal("still marked")
	}
	_ = st.MarkInContainer(ctx, "u1", 5)
	if err := st.DeleteAccountApps(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CountApps(ctx, "u1"); n != 0 {
		t.Error("apps left:", n)
	}
	if got, _ := st.AccountRedis(ctx, "u1"); got != 0 {
		t.Error("Redis left:", got)
	}
	if in, _ := st.InContainer(ctx, "u1"); in {
		t.Error("the container's mark left")
	}
	if n, _ := st.CountApps(ctx, "u2"); n != 1 {
		t.Error("another account's apps went too")
	}

	for _, s := range []Site{
		{Name: "a.uz", Account: "u1", PHP: true, PHPVersion: "8.3", Active: true},
		{Name: "b.uz", Account: "u1", PHP: true, PHPVersion: "7.4", Active: true},
		{Name: "c.uz", Account: "u1", PHP: true, PHPVersion: "8.3", Active: true},
		{Name: "d.uz", Account: "u1", PHP: true, PHPVersion: "native", Active: true},
		{Name: "e.uz", Account: "u1", PHP: false, PHPVersion: "8.1", Active: true},
		{Name: "f.uz", Account: "u2", PHP: true, PHPVersion: "8.4", Active: true},
	} {
		s.Options = map[string]string{}
		if err := st.CreateSite(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if v, err := st.PHPVersionsOf(ctx, "u1"); err != nil || !reflect.DeepEqual(v, []string{"7.4", "8.3"}) {
		t.Fatal(v, err)
	}
	if v, _ := st.PHPVersionsOf(ctx, "u2"); !reflect.DeepEqual(v, []string{"8.4"}) {
		t.Fatal(v)
	}
	_ = st.CreateSite(ctx, Site{Name: "g.uz", Account: "u3", PHP: true, PHPVersion: "native", Active: true, Options: map[string]string{}})
	if v, _ := st.PHPVersionsOf(ctx, "u3"); !reflect.DeepEqual(v, []string{"8.3"}) {
		t.Fatal("native is the container's 8.3:", v)
	}

	api, _ := st.CreateApp(ctx, App{Account: "u2", Name: "api", Runtime: "node", Version: "22", Command: "node a.js",
		Domain: "f.uz", Socket: true, Active: true})
	if n, err := st.AppOfSite(ctx, "u2", "f.uz"); err != nil || n != "api" {
		t.Fatal(n, err)
	}
	if n, _ := st.AppOfSite(ctx, "u1", "f.uz"); n != "" {
		t.Fatal("another account's app serves the site:", n)
	}
	api.Active = false
	_ = st.UpdateApp(ctx, api)
	if n, _ := st.AppOfSite(ctx, "u2", "f.uz"); n != "" {
		t.Fatal("a stopped app serves the site:", n)
	}
}
