package store

import (
	"context"
	"errors"
	"testing"
)

func TestTOTP(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	if on, err := st.TOTPEnabled(ctx, "uxs1"); err != nil || on {
		t.Fatal(on, err)
	}
	if _, err := st.TOTPOf(ctx, "uxs1"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := st.EnableTOTP(ctx, "uxs1", 5, nil); !errors.Is(err, ErrNotFound) {
		t.Fatal("enabled without a pending secret", err)
	}
	if err := st.SetPendingTOTP(ctx, "uxs1", "AAAA"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPendingTOTP(ctx, "uxs1", "BBBB"); err != nil { // a new pending secret replaces the old
		t.Fatal(err)
	}
	if ok, _ := st.UseTOTPStep(ctx, "uxs1", 9); ok {
		t.Fatal("a pending secret's step used")
	}
	if err := st.EnableTOTP(ctx, "uxs1", 100, []string{"ABCD-EFGH", "IJKL-MNOP"}); err != nil {
		t.Fatal(err)
	}
	tt, err := st.TOTPOf(ctx, "uxs1")
	if err != nil || !tt.Enabled || tt.Secret != "BBBB" || tt.LastStep != 100 || tt.Recovery != 2 {
		t.Fatalf("%+v %v", tt, err)
	}
	if err := st.SetPendingTOTP(ctx, "uxs1", "CCCC"); !errors.Is(err, ErrExists) {
		t.Fatal("a secret in force replaced", err)
	}
	// each period once, never an earlier one
	for step, want := range map[int64]bool{100: false, 99: false} {
		if ok, _ := st.UseTOTPStep(ctx, "uxs1", step); ok != want {
			t.Errorf("step %d: %v", step, ok)
		}
	}
	if ok, _ := st.UseTOTPStep(ctx, "uxs1", 101); !ok {
		t.Error("the next period refused")
	}
	if ok, _ := st.UseTOTPStep(ctx, "uxs1", 101); ok {
		t.Error("a period used twice")
	}
	// recovery codes: once each, dashes and case ignored; the stored value is a hash
	var stored string
	_ = st.db.QueryRow(`SELECT hash FROM totp_recovery LIMIT 1`).Scan(&stored)
	if len(stored) != 64 {
		t.Errorf("stored %q", stored)
	}
	if ok, _ := st.UseRecoveryCode(ctx, "uxs1", "abcdefgh"); !ok {
		t.Error("recovery code refused")
	}
	if ok, _ := st.UseRecoveryCode(ctx, "uxs1", "ABCD-EFGH"); ok {
		t.Error("recovery code used twice")
	}
	if ok, _ := st.UseRecoveryCode(ctx, "uxs2", "IJKL-MNOP"); ok {
		t.Error("another name's code")
	}
	if err := st.DeleteTOTP(ctx, "uxs1"); err != nil {
		t.Fatal(err)
	}
	if on, _ := st.TOTPEnabled(ctx, "uxs1"); on {
		t.Fatal("still on")
	}
	var left int
	_ = st.db.QueryRow(`SELECT count(*) FROM totp_recovery`).Scan(&left)
	if left != 0 {
		t.Fatal("recovery codes kept")
	}
}

func TestTOTPGoesWithItsOwner(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	if err := st.ReplaceSnapshot(ctx, &Snapshot{Accounts: []Account{{Name: "uxs1", Level: 16, Active: true}}}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStaff(ctx, "billing", 30, "Staff password 1"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"uxs1", "billing"} {
		_ = st.SetPendingTOTP(ctx, n, "AAAA")
		_ = st.EnableTOTP(ctx, n, 1, []string{"X"})
	}
	if _, err := st.DeleteAccount(ctx, "uxs1"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteStaff(ctx, "billing"); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = st.db.QueryRow(`SELECT (SELECT count(*) FROM totp) + (SELECT count(*) FROM totp_recovery)`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d rows left", n)
	}
}
