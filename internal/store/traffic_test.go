package store

import (
	"context"
	"reflect"
	"testing"
)

func TestTrafficPerAccountAndMonth(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	for _, a := range []string{"u1", "u2"} {
		if err := st.CreateAccount(ctx, Account{Name: a}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.CreateSite(ctx, Site{Name: "a.uz", Account: "u1", Aliases: []string{"www.a.uz"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSite(ctx, Site{Name: "b.uz", Account: "u2"}); err != nil {
		t.Fatal(err)
	}
	unknown, err := st.AddTraffic(ctx, "2026-12", map[string]int64{"a.uz": 100, "www.a.uz": 20, "b.uz": 5, "gone.uz": 9})
	if err != nil || !reflect.DeepEqual(unknown, []string{"gone.uz"}) {
		t.Fatal(unknown, err)
	}
	if _, err := st.AddTraffic(ctx, "2026-12", map[string]int64{"b.uz": 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddTraffic(ctx, "2027-01", map[string]int64{"a.uz": 1}); err != nil {
		t.Fatal(err)
	}
	got, err := st.Traffic(ctx, "2026-12")
	if err != nil || !reflect.DeepEqual(got, map[string]int64{"u1": 120, "u2": 10}) {
		t.Fatal(got, err)
	}
	if _, err := st.DeleteAccount(ctx, "u2"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.Traffic(ctx, "2026-12")
	if !reflect.DeepEqual(got, map[string]int64{"u1": 120}) {
		t.Fatal("deleted account's traffic kept:", got)
	}
}
