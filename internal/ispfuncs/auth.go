// Package ispfuncs implements the functions of the /ispmgr compatibility endpoint on top
// of the store. Field names, value formats and display texts follow the answers of the
// panel AnvisPanel replaces (see docs/ISPMGR-COMPAT.md and docs/compat/).
package ispfuncs

import (
	"context"
	"errors"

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
}

var errDenied = errors.New("denied")

// Password implements ispmgr.Auth.
func (a *Auth) Password(ctx context.Context, user, password string) (ispmgr.Principal, error) {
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
	ok := a.Creds.Check(ctx, "account", user, password, func() bool {
		return a.Accounts.Verify(ctx, user, password)
	})
	if err != nil || !ok || !acc.Active {
		return ispmgr.Principal{}, errDenied
	}
	return principalOf(acc), nil
}

// Session implements ispmgr.Auth. Sessions arrive with the panel UI (milestone 6).
func (a *Auth) Session(context.Context, string) (ispmgr.Principal, error) {
	return ispmgr.Principal{}, errDenied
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
