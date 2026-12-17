package ispfuncs

import (
	"context"
	"strconv"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
)

func (f *Funcs) registerSessions(srv *ispmgr.Server) {
	srv.Handle("su", f.su)
	srv.Handle("logon", f.logon)
	srv.Handle("session.newkey", f.newKey)
}

// newKey (session.newkey) registers a one-time key with which the account signs in
// through func=auth: the billing system's "open the panel" link. Administrators, and
// resellers for their own clients.
func (f *Funcs) newKey(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	name, key := strings.TrimSpace(c.Req.Get("username")), c.Req.Get("key")
	if !isAdmin(c.Acting) && !isReseller(c.Acting) {
		return nil, ispmgr.ErrAccess("session.newkey")
	}
	acc, err := f.Store.Account(ctx, name)
	if err != nil || !mayManage(c.Acting, acc) {
		return nil, ispmgr.ErrMissed("users", name)
	}
	if !LoginKey.MatchString(key) {
		return nil, ispmgr.ErrValueAs("key", "Key", "", "32-256 letters, digits, '-' or '_'")
	}
	err = f.Store.AddLoginKey(ctx, acc.Name, key)
	f.audit(ctx, c, "session.newkey", acc.Name, nil, err) // never the key
	if err != nil {
		return nil, err
	}
	return ispmgr.Done("session.newkey"), nil
}

// su opens a session of an account for its administrator (or reseller): the
// browser-only parts, phpMyAdmin sign-in among them, are reached with it. It is not
// the account's own sign-in and is not recorded as one.
func (f *Funcs) su(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	name := c.Req.ElID
	acc, err := f.Store.Account(ctx, name)
	if err != nil || !mayManage(c.Acting, acc) {
		return nil, ispmgr.ErrMissedAs("elid", "", name)
	}
	if !acc.Active {
		return nil, ispmgr.ErrAccess("the account is suspended")
	}
	id, err := f.Store.CreateSession(ctx, acc.Name, "account")
	f.audit(ctx, c, "su", acc.Name, nil, err)
	if err != nil {
		return nil, err
	}
	return ispmgr.Done("su").Set("auth", ispmgr.Scalar{Text: id, ID: id}).
		Set("user", ispmgr.S(acc.Name)).Set("level", ispmgr.S(strconv.Itoa(acc.Level))), nil
}

// logon with auth=<session> ends that session: the mobile panel closes the sessions
// it opened with su this way.
func (f *Funcs) logon(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if c.Req.Session != "" {
		if err := f.Store.DeleteSession(ctx, c.Req.Session); err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("logon"), nil
}
