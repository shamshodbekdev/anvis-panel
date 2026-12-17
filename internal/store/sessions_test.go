package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSessions(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	id, err := st.CreateSession(ctx, "uxs1", "account")
	if err != nil || len(id) != 64 {
		t.Fatal(id, err)
	}
	if n, k, err := st.Session(ctx, id); err != nil || n != "uxs1" || k != "account" {
		t.Fatal(n, k, err)
	}
	var stored string
	_ = st.db.QueryRow(`SELECT id_hash FROM sessions`).Scan(&stored)
	if stored == id {
		t.Fatal("the session id itself is stored")
	}
	// the same length, the last digit always different
	other := id[:63] + map[bool]string{true: "1", false: "0"}[id[63] == '0']
	for _, bad := range []string{"", "x", other} {
		if _, _, err := st.Session(ctx, bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// idle too long
	_, _ = st.db.Exec(`UPDATE sessions SET seen_at = ?`, time.Now().Add(-2*time.Hour).Unix())
	if _, _, err := st.Session(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatal("idle session still valid")
	}
	// too old, though active
	id2, _ := st.CreateSession(ctx, "billing", "staff")
	_, _ = st.db.Exec(`UPDATE sessions SET created_at = ?`, time.Now().Add(-13*time.Hour).Unix())
	if _, _, err := st.Session(ctx, id2); !errors.Is(err, ErrNotFound) {
		t.Fatal("session past its maximum age")
	}
	id3, _ := st.CreateSession(ctx, "uxs1", "account")
	id4, _ := st.CreateSession(ctx, "uxs1", "account")
	_ = st.DeleteSession(ctx, id3)
	if _, _, err := st.Session(ctx, id3); err == nil {
		t.Fatal("logged out session still valid")
	}
	_ = st.DeleteSessionsOf(ctx, "uxs1")
	if _, _, err := st.Session(ctx, id4); err == nil {
		t.Fatal("session survived DeleteSessionsOf")
	}
}

func TestLoginKeys(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	key := "0123456789abcdef0123456789abcdef"
	if err := st.AddLoginKey(ctx, "uxs1", key); err != nil {
		t.Fatal(err)
	}
	var stored string
	_ = st.db.QueryRow(`SELECT key_hash FROM login_keys`).Scan(&stored)
	if stored == key {
		t.Fatal("the key itself is stored")
	}
	if ok, _ := st.UseLoginKey(ctx, "uxs2", key); ok {
		t.Fatal("another account's name took the key")
	}
	if ok, err := st.UseLoginKey(ctx, "uxs1", key); !ok || err != nil {
		t.Fatal("key refused", err)
	}
	if ok, _ := st.UseLoginKey(ctx, "uxs1", key); ok {
		t.Fatal("a key worked twice")
	}
	// an expired key does not work, and goes when the next one is added
	_ = st.AddLoginKey(ctx, "uxs1", key)
	_, _ = st.db.Exec(`UPDATE login_keys SET expires_at = ?`, time.Now().Add(-time.Second).Unix())
	if ok, _ := st.UseLoginKey(ctx, "uxs1", key); ok {
		t.Fatal("expired key accepted")
	}
	_ = st.AddLoginKey(ctx, "uxs1", "another-key-another-key-another-k")
	var n int
	_ = st.db.QueryRow(`SELECT COUNT(*) FROM login_keys`).Scan(&n)
	if n != 1 {
		t.Errorf("%d keys kept", n)
	}
	_ = st.DeleteSessionsOf(ctx, "uxs1")
	if ok, _ := st.UseLoginKey(ctx, "uxs1", "another-key-another-key-another-k"); ok {
		t.Error("a key outlived DeleteSessionsOf")
	}
}
