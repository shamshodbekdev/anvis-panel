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
