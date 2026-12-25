package ispfuncs

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func TestCredCacheRemembersOnlySuccess(t *testing.T) {
	c := NewCredCache(time.Minute, 2)
	ctx := context.Background()
	var calls atomic.Int32
	verify := func(ok bool) func() bool { return func() bool { calls.Add(1); return ok } }

	for i := 0; i < 5; i++ {
		if !c.Check(ctx, "s", "u", "right", verify(true)) {
			t.Fatal("rejected")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("verified %d times, want 1", calls.Load())
	}
	for i := 0; i < 3; i++ {
		c.Check(ctx, "s", "u", "wrong", verify(false))
	}
	if calls.Load() != 4 {
		t.Fatalf("failures were cached: %d verifications", calls.Load())
	}
	// another password, user or scope is a different entry
	if c.Check(ctx, "s", "u", "Right", verify(false)) || c.Check(ctx, "s2", "u", "right", verify(false)) ||
		c.Check(ctx, "s", "v", "right", verify(false)) {
		t.Fatal("cross-entry hit")
	}
	c.Forget("s", "u")
	c.Check(ctx, "s", "u", "right", verify(true))
	if calls.Load() != 8 {
		t.Fatalf("Forget did not drop the entry (%d)", calls.Load())
	}
}

func TestCredCacheExpires(t *testing.T) {
	c := NewCredCache(20*time.Millisecond, 1)
	var calls atomic.Int32
	v := func() bool { calls.Add(1); return true }
	c.Check(context.Background(), "s", "u", "p", v)
	time.Sleep(40 * time.Millisecond)
	c.Check(context.Background(), "s", "u", "p", v)
	if calls.Load() != 2 {
		t.Fatalf("expired entry used (%d)", calls.Load())
	}
}

func TestCredCacheSharesAndBoundsWork(t *testing.T) {
	c := NewCredCache(time.Minute, 2)
	var running, peak, calls atomic.Int32
	slow := func() bool {
		calls.Add(1)
		n := running.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		running.Add(-1)
		return true
	}
	var wg sync.WaitGroup
	// 50 requests with the same credentials: one computation
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); c.Check(context.Background(), "s", "u", "p", slow) }()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("same pair verified %d times concurrently", calls.Load())
	}
	// 20 different pairs: never more than 2 at once
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); c.Check(context.Background(), "s", "u", string(rune('a'+i)), slow) }(i)
	}
	wg.Wait()
	if peak.Load() > 2 {
		t.Fatalf("%d checks ran at once, limit 2", peak.Load())
	}
}

func TestCredCacheBounded(t *testing.T) {
	c := NewCredCache(time.Minute, 1)
	c.MaxEntries = 10
	for i := 0; i < 50; i++ {
		c.Check(context.Background(), "s", "u", string(rune('a'+i)), func() bool { return true })
	}
	c.mu.Lock()
	n := len(c.ok)
	c.mu.Unlock()
	if n > 10 {
		t.Fatalf("%d entries > MaxEntries", n)
	}
}

// A staff password changed by another process (anvisd staff set) works at once, and the
// old one stops working at once, although logins are cached.
func TestStaffPasswordChangeBeatsTheCache(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	_ = st.ReplaceSnapshot(ctx, snapshot())
	_ = st.SetStaff(ctx, "billing", ispmgr.LevelAdmin, "first password 1")
	srv := ispmgr.NewServer(&Auth{Store: st, Creds: NewCredCache(time.Hour, 0)}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	(&Funcs{Store: st, PHP: NewPHPInventory()}).Register(srv)
	if d := call(t, srv, "billing:first password 1", "preset", nil); d.Error != nil {
		t.Fatal(d.Error)
	}
	_ = st.SetStaff(ctx, "billing", ispmgr.LevelAdmin, "second password 2")
	if d := call(t, srv, "billing:first password 1", "preset", nil); d.Error == nil {
		t.Fatal("the old password still works from the cache")
	}
	if d := call(t, srv, "billing:second password 2", "preset", nil); d.Error != nil {
		t.Fatal(d.Error)
	}
}

// A cached account login does not survive a suspension or a password change.
func TestAccountCacheAndSuspension(t *testing.T) {
	e := newWriteEnv(t)
	// rebuild the server with a cache shared by Auth and Funcs, as anvisd does
	creds := NewCredCache(time.Hour, 0)
	e.srv = ispmgr.NewServer(&Auth{Store: e.st, Accounts: &AgentPasswords{Agent: e.agent}, Creds: creds},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	(&Funcs{Store: e.st, PHP: NewPHPInventory(), Agent: e.agent, Creds: creds}).Register(e.srv)

	for i := 0; i < 5; i++ {
		if d := e.call(t, "uxs1:uxs1 pw", "webdomain", nil); d.Error != nil {
			t.Fatal(d.Error)
		}
	}
	if n := e.agent.callCount("verify"); n != 1 {
		t.Fatalf("verified %d times, want 1 (cached)", n)
	}
	e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	if d := e.call(t, "uxs1:uxs1 pw", "webdomain", nil); d.Error == nil {
		t.Fatal("suspended account signed in from the cache")
	}
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "passwd": {"a new one"}})
	if d := e.call(t, "uxs1:uxs1 pw", "webdomain", nil); d.Error == nil {
		t.Fatal("old password signed in from the cache")
	}
}
