package ispfuncs

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"runtime"
	"sync"
	"time"
)

// CredCache remembers, for a short time, that a name/password pair was verified, so a
// client that sends its credentials with every request (as the ISPmanager API clients
// do) pays for one Argon2id or sha512-crypt check, not one per request.
//
//   - Only successes are remembered, under an HMAC of the pair with a random per-process
//     key: the cache never holds a password or a hash an attacker could test offline.
//   - Entries expire after TTL and are dropped at once when the account's password
//     changes (Forget); whether the account is active is checked on every request anyway.
//   - Concurrent checks of the same pair share one computation, and at most Parallel
//     password checks run at once, so a burst cannot exhaust memory (Argon2id uses 64 MiB).
type CredCache struct {
	TTL        time.Duration
	MaxEntries int

	key   [32]byte
	mu    sync.Mutex
	ok    map[[32]byte]entry
	calls map[[32]byte]*flight
	slots chan struct{}
}

type entry struct {
	user    string
	expires time.Time
}

type flight struct {
	done chan struct{}
	ok   bool
}

// NewCredCache returns a cache with a fresh key. parallel ≤ 0 means the number of CPUs.
func NewCredCache(ttl time.Duration, parallel int) *CredCache {
	if parallel <= 0 {
		parallel = runtime.NumCPU()
	}
	c := &CredCache{TTL: ttl, MaxEntries: 10000, ok: map[[32]byte]entry{}, calls: map[[32]byte]*flight{},
		slots: make(chan struct{}, parallel)}
	if _, err := rand.Read(c.key[:]); err != nil {
		panic(err)
	}
	return c
}

func (c *CredCache) id(scope, user, password string) [32]byte {
	m := hmac.New(sha256.New, c.key[:])
	m.Write([]byte(scope))
	m.Write([]byte{0})
	m.Write([]byte(user))
	m.Write([]byte{0})
	m.Write([]byte(password))
	var out [32]byte
	copy(out[:], m.Sum(nil))
	return out
}

// Check returns whether the pair is valid, calling verify only when the answer is not
// cached. scope separates kinds of logins ("staff", "account").
func (c *CredCache) Check(ctx context.Context, scope, user, password string, verify func() bool) bool {
	if c == nil {
		return verify()
	}
	k := c.id(scope, user, password)
	now := time.Now()
	c.mu.Lock()
	if e, ok := c.ok[k]; ok && now.Before(e.expires) {
		c.mu.Unlock()
		return true
	}
	if cl, ok := c.calls[k]; ok { // the same pair is being checked: wait for that answer
		c.mu.Unlock()
		select {
		case <-cl.done:
			return cl.ok
		case <-ctx.Done():
			return false
		}
	}
	cl := &flight{done: make(chan struct{})}
	c.calls[k] = cl
	c.mu.Unlock()

	select {
	case c.slots <- struct{}{}:
		cl.ok = verify()
		<-c.slots
	case <-ctx.Done():
	}

	c.mu.Lock()
	delete(c.calls, k)
	if cl.ok {
		if len(c.ok) >= c.MaxEntries {
			c.sweep(now)
		}
		c.ok[k] = entry{user: scope + "\x00" + user, expires: now.Add(c.TTL)}
	}
	c.mu.Unlock()
	close(cl.done)
	return cl.ok
}

// sweep drops expired entries, and everything if the cache is still full. Locked.
func (c *CredCache) sweep(now time.Time) {
	for k, e := range c.ok {
		if !now.Before(e.expires) {
			delete(c.ok, k)
		}
	}
	if len(c.ok) >= c.MaxEntries {
		c.ok = map[[32]byte]entry{}
	}
}

// Forget drops every remembered password of a user (after a password change).
func (c *CredCache) Forget(scope, user string) {
	if c == nil {
		return
	}
	tag := scope + "\x00" + user
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, e := range c.ok {
		if e.user == tag {
			delete(c.ok, k)
		}
	}
}
