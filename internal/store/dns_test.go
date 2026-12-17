package store

import (
	"context"
	"errors"
	"testing"
)

func TestDNSDomains(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	if err := st.CreateDNSDomain(ctx, DNSDomain{Name: "a.uz", Account: "u1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDNSDomain(ctx, DNSDomain{Name: "a.uz", Account: "u2"}); !errors.Is(err, ErrExists) {
		t.Fatal("a zone name taken twice", err)
	}
	d, err := st.DNSDomainByName(ctx, "a.uz")
	if err != nil || d.Account != "u1" || d.DType != "master" {
		t.Fatal(d, err)
	}
	if n, _ := st.CountDNSDomains(ctx, "u1"); n != 1 {
		t.Fatal(n)
	}
	if err := st.DeleteDNSDomain(ctx, "a.uz"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DNSDomainByName(ctx, "a.uz"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := st.DeleteDNSDomain(ctx, "a.uz"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
