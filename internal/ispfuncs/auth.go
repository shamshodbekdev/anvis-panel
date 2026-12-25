// Package ispfuncs implements the functions of the /ispmgr compatibility endpoint on top
// of the store. Field names, value formats and display texts follow the answers of the
// panel AnvisPanel replaces (see docs/ISPMGR-COMPAT.md and docs/compat/).
package ispfuncs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// AccountPasswords verifies hosting-account passwords (the system password database,
// through anvis-agent). Nil: accounts cannot sign in with a password yet.
type AccountPasswords interface {
	Verify(ctx context.Context, account, password string) bool
}

// Auth authenticates /ispmgr callers: staff logins first, then hosting accounts.
type Auth struct {
	Store    *store.Store
	Accounts AccountPasswords
	// Creds remembers verified logins for a short time (nil: every request is checked).
	Creds *CredCache
	// Throttle refuses an address after too many failures (nil: no limit).
	Throttle *Throttle
	// Issuer names the panel in authenticator apps (default "AnvisPanel").
	Issuer string
	// Log receives failed sign-ins (for fail2ban); nil: not logged.
	Log *slog.Logger
	// Now is the clock of two-factor codes (nil: time.Now).
	Now func() time.Time
}

var (
	errDenied    = errors.New("denied")
	errThrottled = errors.New("throttled")
)

// Password implements ispmgr.Auth: authinfo=user:password. A name with two-factor
// sign-in on cannot use it: a password alone is not enough for it anywhere.
func (a *Auth) Password(ctx context.Context, user, password string) (ispmgr.Principal, error) {
	who, err := a.credentials(ctx, user, password)
	if err != nil {
		return who, err
	}
	if on, err := a.Store.TOTPEnabled(ctx, who.Name); err != nil || on {
		return ispmgr.Principal{}, errDenied
	}
	return who, nil
}

// credentials checks a name and password under the throttle, and logs a failure.
func (a *Auth) credentials(ctx context.Context, user, password string) (ispmgr.Principal, error) {
	ip := ispmgr.ClientIP(ctx)
	if _, blocked := a.Throttle.Blocked(ip, user); blocked {
		return ispmgr.Principal{}, errThrottled
	}
	who, err := a.checkPassword(ctx, user, password)
	switch {
	case err == nil:
		a.Throttle.Success(ip, user)
	case errors.Is(err, errDenied):
		a.failed(ip, user, "password")
	}
	return who, err
}

func (a *Auth) failed(ip, user, what string) {
	a.Throttle.Fail(ip, user)
	if a.Log != nil {
		a.Log.Warn("sign-in failed", "ip", ip, "user", user, "check", what)
	}
}

func (a *Auth) checkPassword(ctx context.Context, user, password string) (ispmgr.Principal, error) {
	st, hash, err := a.Store.StaffRecord(ctx, user)
	switch {
	case err == nil:
		// the stored hash is part of the cache key: a password changed anywhere takes effect at once
		ok := a.Creds.Check(ctx, "staff\x00"+hash, user, password, func() bool {
			return store.VerifyPassword(hash, password)
		})
		if !ok {
			return ispmgr.Principal{}, errDenied
		}
		return ispmgr.Principal{Name: st.Name, Level: st.Level}, nil
	case !errors.Is(err, store.ErrNotFound):
		return ispmgr.Principal{}, err
	}
	if a.Accounts == nil {
		_, _ = a.Store.AuthenticateStaff(ctx, user, password) // same cost as a real check
		return ispmgr.Principal{}, errDenied
	}
	acc, err := a.Store.Account(ctx, user)
	// a suspended account cannot sign in; the check runs anyway so timing is uniform
	var ok bool
	if hash, _ := a.Store.PanelPasswordHash(ctx, user); hash != "" {
		// a panel-only account (a reseller): its hash is in the store, as staff's
		ok = a.Creds.Check(ctx, "panel\x00"+hash, user, password, func() bool {
			return store.VerifyPassword(hash, password)
		})
	} else {
		ok = a.Creds.Check(ctx, "account", user, password, func() bool {
			return a.Accounts.Verify(ctx, user, password)
		})
	}
	if err != nil || !ok || !acc.Active {
		return ispmgr.Principal{}, errDenied
	}
	return principalOf(acc), nil
}

// Session implements ispmgr.Auth: who the session is, read afresh (a suspended
// account's sessions stop working at once).
func (a *Auth) Session(ctx context.Context, id string) (ispmgr.Principal, error) {
	name, kind, err := a.Store.Session(ctx, id)
	if err != nil {
		return ispmgr.Principal{}, errDenied
	}
	if kind == "staff" {
		st, _, err := a.Store.StaffRecord(ctx, name)
		if err != nil {
			return ispmgr.Principal{}, errDenied
		}
		return ispmgr.Principal{Name: st.Name, Level: st.Level}, nil
	}
	acc, err := a.Store.Account(ctx, name)
	if err != nil || !acc.Active {
		return ispmgr.Principal{}, errDenied
	}
	return principalOf(acc), nil
}

// SignIn is func=auth with username and password: a session id for auth=<id>. The
// answer for a wrong password, an unknown user and a suspended account is the same.
// With username and key (session.newkey) instead of a password, see keySignIn.
func (a *Auth) SignIn(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	p := c.Req.Params
	user, password := p.Get("username"), p.Get("password")
	if key := p.Get("key"); key != "" && password == "" {
		return a.keySignIn(ctx, c, user, key)
	}
	if user == "" || password == "" || len(user) > 64 || len(password) > 1024 {
		return nil, ispmgr.ErrAuth()
	}
	who, err := a.credentials(ctx, user, password)
	if errors.Is(err, errThrottled) {
		left, _ := a.Throttle.Blocked(ispmgr.ClientIP(ctx), user)
		return nil, &ispmgr.Error{Type: ispmgr.TypeAuth, Object: "throttle",
			Msg: fmt.Sprintf("Too many failed sign-ins: try again in %d min", int((left+time.Minute-1)/time.Minute))}
	}
	if err != nil {
		return nil, ispmgr.ErrAuth()
	}
	if err := a.secondFactor(ctx, who.Name, p.Get("totp")); err != nil {
		return nil, err
	}
	kind := "account"
	if _, _, err := a.Store.StaffRecord(ctx, who.Name); err == nil {
		kind = "staff"
	}
	id, err := a.Store.CreateSession(ctx, who.Name, kind)
	if err != nil {
		return nil, err
	}
	return ispmgr.Done("auth").Set("auth", ispmgr.S(id)).Set("user", ispmgr.S(who.Name)).
		Set("level", ispmgr.S(strconv.Itoa(who.Level))), nil
}

// LoginKey is the shape of a one-time sign-in key: what a random token of 128 bits or
// more looks like in hex or base64url.
var LoginKey = regexp.MustCompile(`^[A-Za-z0-9_-]{32,256}$`)

// keySignIn signs in with a one-time key. A browser opening the link the billing system
// made (no out=json) is sent on to the panel's page with the name and the key in the
// address's fragment, which reaches neither a server nor a Referer; the page then
// spends the key here with out=json and gets a session as a password sign-in does. So
// a session id never travels in an address, and following the link twice spends
// nothing.
func (a *Auth) keySignIn(ctx context.Context, c *ispmgr.Call, user, key string) (*ispmgr.Doc, error) {
	if !ispmgr.ValidAccount(user) || !LoginKey.MatchString(key) {
		return nil, ispmgr.ErrAuth()
	}
	if c.Req.Out != "json" {
		return &ispmgr.Doc{Func: "auth", Redirect: "/#" + url.Values{"username": {user}, "key": {key}}.Encode()}, nil
	}
	ok, err := a.Store.UseLoginKey(ctx, user, key)
	if err != nil {
		return nil, err
	}
	acc, aerr := a.Store.Account(ctx, user)
	if !ok || aerr != nil || !acc.Active {
		return nil, ispmgr.ErrAuth()
	}
	id, err := a.Store.CreateSession(ctx, acc.Name, "account")
	if err != nil {
		return nil, err
	}
	return ispmgr.Done("auth").Set("auth", ispmgr.S(id)).Set("user", ispmgr.S(acc.Name)).
		Set("level", ispmgr.S(strconv.Itoa(acc.Level))), nil
}

// SignOut is func=logout: the session ends.
func (a *Auth) SignOut(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if c.Req.Session != "" {
		if err := a.Store.DeleteSession(ctx, c.Req.Session); err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("logout"), nil
}

// Account implements ispmgr.Auth.
func (a *Auth) Account(ctx context.Context, name string) (ispmgr.Principal, error) {
	acc, err := a.Store.Account(ctx, name)
	if err != nil {
		return ispmgr.Principal{}, err
	}
	return principalOf(acc), nil
}

func principalOf(a store.Account) ispmgr.Principal {
	return ispmgr.Principal{Name: a.Name, Level: a.Level, Owner: a.Owner}
}

// Register adds func=auth (no credentials needed: it checks its own), func=logout and
// func=whoami.
func (a *Auth) Register(srv *ispmgr.Server) {
	srv.HandlePublic("auth", a.SignIn)
	srv.Handle("logout", a.SignOut)
	srv.Handle("whoami", whoami)
	a.registerTwoFactor(srv)
}

// whoami names the account a call acts as (after su=) and its level, as func=auth does.
func whoami(_ context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	return ispmgr.Form("whoami",
		ispmgr.Field{Key: "user", Val: ispmgr.S(c.Acting.Name)},
		ispmgr.Field{Key: "level", Val: ispmgr.S(strconv.Itoa(c.Acting.Level))}), nil
}
