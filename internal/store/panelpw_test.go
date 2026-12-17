package store

import (
	"context"
	"errors"
	"testing"
)

func TestPanelPassword(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	if err := st.SetPanelPassword(ctx, "rx", "Reseller password 1"); !errors.Is(err, ErrNotFound) {
		t.Fatal("a password for no account", err)
	}
	if _, err := st.PanelPasswordHash(ctx, "rx"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := st.CreateAccount(ctx, Account{Name: "rx", Level: 24, Active: true}); err != nil {
		t.Fatal(err)
	}
	if h, err := st.PanelPasswordHash(ctx, "rx"); err != nil || h != "" {
		t.Fatal("a new account has a hash", h, err)
	}
	if err := st.SetPanelPassword(ctx, "rx", "Reseller password 1"); err != nil {
		t.Fatal(err)
	}
	h, err := st.PanelPasswordHash(ctx, "rx")
	if err != nil || !VerifyPassword(h, "Reseller password 1") || VerifyPassword(h, "another") {
		t.Fatal("the stored hash does not check the password", err)
	}
	// the account's other fields are untouched by a password change
	if _, err := st.UpdateAccount(ctx, "rx", func(a *Account) error { a.Preset = "rstart"; return nil }); err != nil {
		t.Fatal(err)
	}
	if h2, _ := st.PanelPasswordHash(ctx, "rx"); h2 != h {
		t.Fatal("an update lost the hash")
	}
}
