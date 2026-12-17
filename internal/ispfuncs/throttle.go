package ispfuncs

import (
	"sync"
	"time"
)

// Throttle counts failed sign-ins. Too many from one address for one name, or from one
// address in all, and that pair or address is refused for a while without its
// credentials being checked. The pair, not the name alone, is the unit: someone
// guessing a name's password from their own address cannot lock its owner out.
type Throttle struct {
	PairMax, AddrMax int           // failures allowed within Window
	Window, Block    time.Duration // how long failures count; how long a refusal lasts
	Now              func() time.Time

	mu    sync.Mutex
	marks map[string]*mark
	calls int
}

type mark struct {
	fails        int
	since, until time.Time // the window's start; refused until
}

// NewThrottle: 5 failures per address and name, 30 per address, in 15 minutes; then
// 15 minutes' refusal.
func NewThrottle() *Throttle {
	return &Throttle{PairMax: 5, AddrMax: 30, Window: 15 * time.Minute, Block: 15 * time.Minute, Now: time.Now}
}

func pairKey(ip, name string) string { return "p\x00" + ip + "\x00" + name }
func addrKey(ip string) string       { return "a\x00" + ip }

// Blocked reports how long the address (or it for this name) is still refused.
func (t *Throttle) Blocked(ip, name string) (time.Duration, bool) {
	if t == nil {
		return 0, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.Now()
	var left time.Duration
	for _, k := range []string{addrKey(ip), pairKey(ip, name)} {
		if m := t.marks[k]; m != nil && now.Before(m.until) && m.until.Sub(now) > left {
			left = m.until.Sub(now)
		}
	}
	return left, left > 0
}

// Fail records a failed sign-in.
func (t *Throttle) Fail(ip, name string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.Now()
	if t.marks == nil {
		t.marks = map[string]*mark{}
	}
	if t.calls++; t.calls%1024 == 0 {
		t.sweep(now)
	}
	for k, max := range map[string]int{addrKey(ip): t.AddrMax, pairKey(ip, name): t.PairMax} {
		m := t.marks[k]
		if m == nil || now.Sub(m.since) > t.Window {
			m = &mark{since: now}
			t.marks[k] = m
		}
		if m.fails++; m.fails >= max {
			m.until = now.Add(t.Block)
			m.fails, m.since = 0, now
		}
	}
}

// Success forgets the failures of this name from this address.
func (t *Throttle) Success(ip, name string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if m := t.marks[pairKey(ip, name)]; m != nil && !t.Now().Before(m.until) {
		delete(t.marks, pairKey(ip, name))
	}
}

// sweep drops marks that no longer count, so memory stays bounded.
func (t *Throttle) sweep(now time.Time) {
	for k, m := range t.marks {
		if now.Sub(m.since) > t.Window && !now.Before(m.until) {
			delete(t.marks, k)
		}
	}
}

func (t *Throttle) size() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.marks)
}
