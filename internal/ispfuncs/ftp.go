package ispfuncs

import (
	"context"
	"errors"
	"path"
	"regexp"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/pwhash"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// FTPAgent writes the FTP server's user file on the node.
type FTPAgent interface {
	SetFTPUser(ctx context.Context, u agent.FTPUser) error
	RemoveFTPUser(ctx context.Context, account, name string) error
}

func (f *Funcs) ftpAgent() (FTPAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	fa, ok := f.Agent.(FTPAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot manage FTP users"}
	}
	return fa, nil
}

func (f *Funcs) registerFTP(srv *ispmgr.Server) {
	srv.Handle("ftp.user.edit", f.ftpUserEdit)
	srv.Handle("ftp.user.delete", f.ftpUserDelete)
	srv.Handle("ftp.user.suspend", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.ftpUserActive(ctx, c, false)
	})
	srv.Handle("ftp.user.resume", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.ftpUserActive(ctx, c, true)
	})
}

// the agent's rule (agent/src/ftp.rs): 2-32 lower-case letters, digits, '.', '_', '-'
var ftpName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,31}$`)

// ftpHome cleans a home as the panel shows it ("/www/site.uz"); "" if it leaves the account's home.
func ftpHome(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || strings.ContainsAny(v, "\x00\r\n:") || len(v) > 1024 {
		return ""
	}
	for _, seg := range strings.Split(v, "/") {
		if seg == ".." {
			return ""
		}
	}
	return path.Clean("/" + v)
}

func (f *Funcs) ftpUserOf(ctx context.Context, c *ispmgr.Call, name string) (store.FTPUser, store.Account, error) {
	u, err := f.Store.FTPUser(ctx, name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return u, store.Account{}, ispmgr.ErrMissedAs("elid", "", name)
		}
		return u, store.Account{}, err
	}
	acc, err := f.Store.Account(ctx, u.Account)
	if err != nil || (u.Account != c.Acting.Name && !mayManage(c.Acting, acc)) {
		return u, acc, ispmgr.ErrMissedAs("elid", "", name)
	}
	return u, acc, nil
}

func (f *Funcs) applyFTPUser(ctx context.Context, fa FTPAgent, u store.FTPUser, acc store.Account) error {
	hash := u.Hash
	if hash == "" {
		hash = "$-" // imported without a hash: it cannot sign in until a password is set
	}
	return fa.SetFTPUser(ctx, agent.FTPUser{Account: acc.Name, Name: u.Name, Hash: hash, Home: u.Home,
		Suspended: !u.Active || !acc.Active || u.Hash == ""})
}

func (f *Funcs) ftpUserEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	if !c.Req.Submit {
		var u store.FTPUser
		if c.Req.ElID != "" {
			if u, _, err = f.ftpUserOf(ctx, c, c.Req.ElID); err != nil {
				return nil, ispmgr.ErrBadElid(c.Req.ElID)
			}
		}
		return ispmgr.Form("ftp.user.edit", ispmgr.Field{Key: "elid", Val: s(c.Req.ElID)},
			ispmgr.Field{Key: "name", Val: s(u.Name)}, ispmgr.Field{Key: "home", Val: s(u.Home)},
			ispmgr.Field{Key: "active", Val: onOff(u.Active || c.Req.ElID == "")}), nil
	}
	fa, err := f.ftpAgent()
	if err != nil {
		return nil, err
	}
	target := c.Req.ElID
	if target == "" {
		target = strings.ToLower(strings.TrimSpace(p.Get("name")))
	}
	defer func() { f.audit(ctx, c, "ftp.user.edit", target, nil, err) }() // never the password

	var u store.FTPUser
	var acc store.Account
	create := c.Req.ElID == ""
	if create {
		if !ftpName.MatchString(target) {
			return nil, ispmgr.ErrValueAs("name", "Username", target, "")
		}
		if acc, err = f.siteOwner(ctx, c); err != nil {
			return nil, err
		}
		u = store.FTPUser{Name: target, Account: acc.Name, Home: "/", Active: true}
	} else if u, acc, err = f.ftpUserOf(ctx, c, c.Req.ElID); err != nil {
		return nil, err
	}
	if _, sent := p["home"]; create || sent {
		h := ftpHome(p.Get("home"))
		if h == "" {
			return nil, ispmgr.ErrValueAs("home", "Home directory", p.Get("home"), "")
		}
		u.Home = h
	}
	pw := p.Get("passwd")
	if create && pw == "" {
		return nil, ispmgr.ErrValueAs("passwd", "Password", "", "")
	}
	if pw != "" {
		if _, sent := p["confirm"]; sent && p.Get("confirm") != pw {
			return nil, ispmgr.ErrValueAs("confirm", "Confirm", "", "Passwords do not match")
		}
		if err := weakPassword("passwd", pw, u.Name, acc.Name); err != nil {
			return nil, err
		}
		if u.Hash, err = pwhash.SHA512Crypt(pw); err != nil {
			return nil, err
		}
	}
	if create {
		if err := limitCheck(acc, "limit_ftp_users", "FTP users", func() (int, error) {
			return f.Store.CountFTPUsers(ctx, acc.Name)
		}); err != nil {
			return nil, err
		}
		if err := f.Store.CreateFTPUser(ctx, u); errors.Is(err, store.ErrExists) {
			return nil, ispmgr.ErrExistsAs("ftp.user", "FTP user", u.Name)
		} else if err != nil {
			return nil, err
		}
	} else if err := f.Store.UpdateFTPUser(ctx, u); err != nil {
		return nil, err
	}
	if err := f.applyFTPUser(ctx, fa, u, acc); err != nil {
		if create {
			_ = f.Store.DeleteFTPUser(ctx, u.Name)
		}
		return nil, err
	}
	return ispmgr.Done("ftp.user.edit").Set("elid", s(u.Name)), nil
}

func (f *Funcs) ftpUserDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	fa, err := f.ftpAgent()
	if err != nil {
		return nil, err
	}
	for _, n := range elids(c) {
		u, acc, err := f.ftpUserOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		err = fa.RemoveFTPUser(ctx, acc.Name, u.Name)
		if err == nil {
			err = f.Store.DeleteFTPUser(ctx, u.Name)
		}
		f.audit(ctx, c, "ftp.user.delete", u.Name, nil, err)
		if err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("ftp.user.delete"), nil
}

func (f *Funcs) ftpUserActive(ctx context.Context, c *ispmgr.Call, active bool) (*ispmgr.Doc, error) {
	fa, err := f.ftpAgent()
	if err != nil {
		return nil, err
	}
	action := map[bool]string{true: "ftp.user.resume", false: "ftp.user.suspend"}[active]
	for _, n := range elids(c) {
		u, acc, err := f.ftpUserOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		u.Active = active
		err = f.Store.UpdateFTPUser(ctx, u)
		if err == nil {
			err = f.applyFTPUser(ctx, fa, u, acc)
		}
		f.audit(ctx, c, action, u.Name, nil, err)
		if err != nil {
			return nil, err
		}
	}
	return ispmgr.Done(action), nil
}

// setAccountFTP rewrites an account's FTP users after its suspension or resumption.
func (f *Funcs) setAccountFTP(ctx context.Context, acc store.Account) error {
	users, err := f.Store.FTPUsers(ctx, acc.Name)
	if err != nil || len(users) == 0 {
		return err
	}
	fa, err := f.ftpAgent()
	if err != nil {
		return err
	}
	for _, u := range users {
		if err := f.applyFTPUser(ctx, fa, u, acc); err != nil {
			return err
		}
	}
	return nil
}

// removeAccountFTP removes an account's FTP users (before the account goes).
func (f *Funcs) removeAccountFTP(ctx context.Context, acc store.Account) error {
	users, err := f.Store.FTPUsers(ctx, acc.Name)
	if err != nil || len(users) == 0 {
		return err
	}
	fa, err := f.ftpAgent()
	if err != nil {
		return err
	}
	for _, u := range users {
		if err := fa.RemoveFTPUser(ctx, acc.Name, u.Name); err != nil {
			return err
		}
		if err := f.Store.DeleteFTPUser(ctx, u.Name); err != nil {
			return err
		}
	}
	return nil
}
