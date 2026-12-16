package store

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestFTPWrites(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	f := FTPUser{Name: "ft1", Account: "u1", Home: "/www", Active: true, Hash: "$6$x"}
	if err := st.CreateFTPUser(ctx, f); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateFTPUser(ctx, FTPUser{Name: "ft1", Account: "u2"}); !errors.Is(err, ErrExists) {
		t.Fatalf("taken: %v", err)
	}
	f.Active, f.Hash = false, "$6$y"
	if err := st.UpdateFTPUser(ctx, f); err != nil {
		t.Fatal(err)
	}
	got, err := st.FTPUser(ctx, "ft1")
	if err != nil || got != f {
		t.Fatalf("%+v %v", got, err)
	}
	if n, _ := st.CountFTPUsers(ctx, "u1"); n != 1 {
		t.Error(n)
	}
	if err := st.DeleteFTPUser(ctx, "ft1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FTPUser(ctx, "ft1"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}

func TestDatabaseWrites(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	for _, n := range []string{"u1_a", "u1_b"} {
		if err := st.CreateDatabase(ctx, Database{Server: "MySQL", Name: n, Account: "u1"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.CreateDatabase(ctx, Database{Server: "MySQL", Name: "u1_a", Account: "u1"}); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.PutDBUser(ctx, DBUser{Server: "MySQL", Name: "u1_x", Account: "u1"}, "u1_a"))
	must(st.PutDBUser(ctx, DBUser{Server: "MySQL", Name: "u1_x", Account: "u1"}, "u1_b"))
	must(st.PutDBUser(ctx, DBUser{Server: "MySQL", Name: "u1_y", Account: "u1"}, "u1_a"))
	if err := st.PutDBUser(ctx, DBUser{Server: "MySQL", Name: "u1_y", Account: "u2"}, ""); !errors.Is(err, ErrExists) {
		t.Errorf("another account's user: %v", err)
	}
	g, _ := st.DBGrants(ctx, "MySQL", "u1")
	if !reflect.DeepEqual(g, map[string][]string{"u1_a": {"u1_x", "u1_y"}, "u1_b": {"u1_x"}}) {
		t.Fatalf("%v", g)
	}
	if owner, _ := st.DatabaseOwner(ctx, "MySQL", "u1_a"); owner != "u1" {
		t.Error(owner)
	}
	// u1_y used only u1_a: left without a database; u1_x still has u1_b
	orphans, err := st.DeleteDatabase(ctx, "MySQL", "u1_a")
	if err != nil || !reflect.DeepEqual(orphans, []string{"u1_y"}) {
		t.Fatalf("%v %v", orphans, err)
	}
	must(st.DeleteDBUser(ctx, "MySQL", "u1_y"))
	if n, _ := st.CountDBUsers(ctx, "u1"); n != 1 {
		t.Error(n)
	}
	if n, _ := st.CountDatabases(ctx, "u1"); n != 1 {
		t.Error(n)
	}
	if _, err := st.DeleteDatabase(ctx, "MySQL", "u1_a"); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
}
