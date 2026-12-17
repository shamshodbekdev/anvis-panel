package ispfuncs

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/pwhash"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// DBAgent manages an account's MySQL databases and users on the node.
type DBAgent interface {
	CreateDB(ctx context.Context, account, name, charset string) error
	DropDB(ctx context.Context, account, name string) error
	SetDBUser(ctx context.Context, account, name, hash string, grant []string) error
	DropDBUser(ctx context.Context, account, name string) error
	SuspendDBs(ctx context.Context, account string, suspended bool) error
	ReleaseDBs(ctx context.Context, account string) (agent.DBRelease, error)
	DBSizes(ctx context.Context, account string) (map[string]uint64, error)
	DBVersion(ctx context.Context) (string, error)
}

// MySQL is the only database server of this version ("name->MySQL" pairs, as listed).
const mysqlServer = "MySQL"

func (f *Funcs) dbAgent() (DBAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	da, ok := f.Agent.(DBAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot manage databases"}
	}
	return da, nil
}

func (f *Funcs) registerDB(srv *ispmgr.Server) {
	srv.Handle("db.edit", f.dbEdit)
	srv.Handle("db.delete", f.dbDelete)
	srv.Handle("db.users", f.dbUsers)
	srv.Handle("db.users.edit", f.dbUsersEdit)
}

// the part after the account's prefix (agent/src/db.rs checks the same)
var dbSuffix = regexp.MustCompile(`^[a-z0-9_]+$`)

// dbName gives name with the account's prefix, as the previous panel named them; "" if
// it cannot be one (letters, digits and _, at most max in all).
func dbName(account, name string, max int) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if !strings.HasPrefix(name, account+"_") {
		name = account + "_" + name
	}
	rest := strings.TrimPrefix(name, account+"_")
	if rest == "" || !dbSuffix.MatchString(rest) || len(name) > max {
		return ""
	}
	return name
}

var dbCharsets = map[string]bool{"utf8mb4": true, "utf8mb3": true, "utf8": true, "latin1": true, "cp1251": true,
	"koi8r": true, "ascii": true}

// dbOf resolves a "name->server" pair (or a bare name) to a database the caller may manage.
func (f *Funcs) dbOf(ctx context.Context, c *ispmgr.Call, pair string) (string, store.Account, error) {
	name, server, _ := strings.Cut(pair, "->")
	if server == "" {
		server = mysqlServer
	}
	owner, err := f.Store.DatabaseOwner(ctx, server, name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", store.Account{}, ispmgr.ErrMissedAs("elid", "", pair)
		}
		return "", store.Account{}, err
	}
	acc, err := f.Store.Account(ctx, owner)
	if err != nil || (owner != c.Acting.Name && !mayManage(c.Acting, acc)) {
		return "", acc, ispmgr.ErrMissedAs("elid", "", pair)
	}
	if server != mysqlServer {
		return "", acc, errNotYet("db." + server)
	}
	return name, acc, nil
}

func (f *Funcs) dbEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	if !c.Req.Submit {
		d := ispmgr.Form("db.edit", ispmgr.Field{Key: "elid", Val: s(c.Req.ElID)}, ispmgr.Field{Key: "name"},
			ispmgr.Field{Key: "server", Val: s(mysqlServer)}, ispmgr.Field{Key: "charset", Val: s("utf8mb4")},
			ispmgr.Field{Key: "user", Val: s("*")}, ispmgr.Field{Key: "username"})
		d.SLists = append(d.SLists, ispmgr.SList{Name: "server", Options: []ispmgr.Option{{Key: mysqlServer, Label: mysqlServer}}})
		return d, nil
	}
	if c.Req.ElID != "" {
		return nil, errNotYet("db.edit elid") // a database is not renamed or moved
	}
	da, err := f.dbAgent()
	if err != nil {
		return nil, err
	}
	target := p.Get("name")
	defer func() { f.audit(ctx, c, "db.edit", target, nil, err) }() // never the password

	acc, err := f.siteOwner(ctx, c)
	if err != nil {
		return nil, err
	}
	if srv := p.Get("server"); srv != "" && srv != mysqlServer {
		return nil, ispmgr.ErrValueAs("server", "Database server", srv, "")
	}
	charset := p.Get("charset")
	if charset == "" {
		charset = "utf8mb4"
	}
	if !dbCharsets[charset] {
		return nil, ispmgr.ErrValueAs("charset", "Charset", charset, "")
	}
	name := dbName(acc.Name, p.Get("name"), 64)
	if name == "" {
		return nil, ispmgr.ErrValueAs("name", "Name", p.Get("name"), "")
	}
	target = name
	// the user: an existing one of the account ("user"), or a new one ("username")
	user := p.Get("user")
	newUser := user == "" || user == "*"
	if newUser {
		user = p.Get("username")
		if user == "" {
			user = name
		}
	}
	user = dbName(acc.Name, user, 32)
	if user == "" {
		return nil, ispmgr.ErrValueAs("username", "Username", p.Get("username"), "")
	}
	existing, err := f.dbUserOwner(ctx, user)
	if err != nil {
		return nil, err
	}
	if existing != "" && existing != acc.Name {
		return nil, ispmgr.ErrExistsAs("db.users", "Database user", user)
	}
	pw := p.Get("password")
	hash := ""
	if pw != "" {
		if _, sent := p["confirm"]; sent && p.Get("confirm") != pw {
			return nil, ispmgr.ErrValueAs("confirm", "Confirm", "", "Passwords do not match")
		}
		hash = pwhash.MySQLNative(pw)
	} else if existing == "" {
		return nil, ispmgr.ErrValueAs("password", "Password", "", "")
	}

	if err := limitCheck(acc, "limit_db", "databases", func() (int, error) {
		return f.Store.CountDatabases(ctx, acc.Name)
	}); err != nil {
		return nil, err
	}
	if existing == "" {
		if err := limitCheck(acc, "limit_db_users", "database users", func() (int, error) {
			return f.Store.CountDBUsers(ctx, acc.Name)
		}); err != nil {
			return nil, err
		}
	}
	db := store.Database{Server: mysqlServer, Name: name, Account: acc.Name}
	if err := f.Store.CreateDatabase(ctx, db); errors.Is(err, store.ErrExists) {
		return nil, ispmgr.ErrExistsAs("db", "Database", name)
	} else if err != nil {
		return nil, err
	}
	undo := func() {
		_ = da.DropDB(ctx, acc.Name, name)
		_, _ = f.Store.DeleteDatabase(ctx, mysqlServer, name)
	}
	if err := da.CreateDB(ctx, acc.Name, name, charset); err != nil {
		_, _ = f.Store.DeleteDatabase(ctx, mysqlServer, name)
		if ae := new(agent.Error); errors.As(err, &ae) && ae.Code == agent.CodeExists {
			return nil, ispmgr.ErrExistsAs("db", "Database", name)
		}
		return nil, err
	}
	if err := da.SetDBUser(ctx, acc.Name, user, hash, []string{name}); err != nil {
		undo()
		return nil, err
	}
	if err := f.Store.PutDBUser(ctx, store.DBUser{Server: mysqlServer, Name: user, Account: acc.Name}, name); err != nil {
		undo()
		return nil, err
	}
	return ispmgr.Done("db.edit").Set("elid", s(name+"->"+mysqlServer)), nil
}

// dbUserOwner: the account of a database user, "" if there is none.
func (f *Funcs) dbUserOwner(ctx context.Context, user string) (string, error) {
	owner, err := f.Store.DBUserOwner(ctx, mysqlServer, user)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return owner, err
}

// dbDelete drops databases, and with each the users left without any database (as the
// previous panel did).
func (f *Funcs) dbDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	da, err := f.dbAgent()
	if err != nil {
		return nil, err
	}
	for _, pair := range elids(c) {
		name, acc, err := f.dbOf(ctx, c, pair)
		if err != nil {
			return nil, err
		}
		err = da.DropDB(ctx, acc.Name, name)
		var orphans []string
		if err == nil {
			orphans, err = f.Store.DeleteDatabase(ctx, mysqlServer, name)
		}
		for _, u := range orphans {
			if err == nil {
				err = dropDBUser(ctx, da, acc.Name, u)
			}
			if err == nil {
				err = f.Store.DeleteDBUser(ctx, mysqlServer, u)
			}
		}
		f.audit(ctx, c, "db.delete", name, nil, err)
		if err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("db.delete"), nil
}

// dbUsers lists the users of a database (elid: its "name->server" pair).
func (f *Funcs) dbUsers(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	name, acc, err := f.dbOf(ctx, c, c.Req.ElID)
	if err != nil {
		return nil, err
	}
	grants, err := f.Store.DBGrants(ctx, mysqlServer, acc.Name)
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(grants[name]))
	for _, u := range grants[name] {
		rows = append(rows, ispmgr.Elem{{Key: "name", Val: s(u)}, {Key: "read_only", Val: s("off")},
			{Key: "remote_access", Val: s("off")}})
	}
	return ispmgr.List("db.users", rows), nil
}

// dbUsersEdit adds a user to a database (plid: its pair) or changes a user's password
// (elid: the user).
func (f *Funcs) dbUsersEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	plid := c.Req.PlID
	name, acc, err := f.dbOf(ctx, c, plid)
	if err != nil {
		return nil, err
	}
	if !c.Req.Submit {
		return ispmgr.Form("db.users.edit", ispmgr.Field{Key: "elid", Val: s(c.Req.ElID)},
			ispmgr.Field{Key: "plid", Val: s(plid)}, ispmgr.Field{Key: "name", Val: s(c.Req.ElID)}), nil
	}
	da, err := f.dbAgent()
	if err != nil {
		return nil, err
	}
	user := c.Req.ElID
	create := user == ""
	if create {
		user = dbName(acc.Name, p.Get("name"), 32)
	}
	defer func() { f.audit(ctx, c, "db.users.edit", name+"/"+user, nil, err) }()
	if user == "" {
		return nil, ispmgr.ErrValueAs("name", "Username", p.Get("name"), "")
	}
	grants, err := f.Store.DBGrants(ctx, mysqlServer, acc.Name)
	if err != nil {
		return nil, err
	}
	isUser := false
	for _, u := range grants[name] {
		isUser = isUser || u == user
	}
	if !create && !isUser {
		return nil, ispmgr.ErrMissedAs("elid", "", user)
	}
	owner, err := f.dbUserOwner(ctx, user)
	if err != nil {
		return nil, err
	}
	if owner != "" && owner != acc.Name {
		return nil, ispmgr.ErrExistsAs("db.users", "Database user", user)
	}
	pw := p.Get("password")
	if pw == "" && owner == "" {
		return nil, ispmgr.ErrValueAs("password", "Password", "", "")
	}
	if _, sent := p["confirm"]; sent && p.Get("confirm") != pw {
		return nil, ispmgr.ErrValueAs("confirm", "Confirm", "", "Passwords do not match")
	}
	hash := ""
	if pw != "" {
		hash = pwhash.MySQLNative(pw)
	}
	if owner == "" {
		if err := limitCheck(acc, "limit_db_users", "database users", func() (int, error) {
			return f.Store.CountDBUsers(ctx, acc.Name)
		}); err != nil {
			return nil, err
		}
	}
	if err := da.SetDBUser(ctx, acc.Name, user, hash, []string{name}); err != nil {
		return nil, err
	}
	if err := f.Store.PutDBUser(ctx, store.DBUser{Server: mysqlServer, Name: user, Account: acc.Name}, name); err != nil {
		return nil, err
	}
	return ispmgr.Done("db.users.edit").Set("elid", s(user)), nil
}

// dropDBUser drops a user; one already gone is fine (a user the previous panel named
// without the prefix goes with its last database on the node).
func dropDBUser(ctx context.Context, da DBAgent, account, name string) error {
	err := da.DropDBUser(ctx, account, name)
	if ae := new(agent.Error); errors.As(err, &ae) && ae.Code == agent.CodeNotFound {
		return nil
	}
	return err
}

// suspendAccountDBs follows an account's suspension or resumption.
func (f *Funcs) suspendAccountDBs(ctx context.Context, acc store.Account) error {
	n, err := f.Store.CountDBUsers(ctx, acc.Name)
	if err != nil || n == 0 {
		return err
	}
	da, err := f.dbAgent()
	if err != nil {
		return err
	}
	return da.SuspendDBs(ctx, acc.Name, !acc.Active)
}

// removeAccountDBs drops an account's databases and users (before the account goes).
func (f *Funcs) removeAccountDBs(ctx context.Context, acc store.Account) error {
	dbs, err := f.Store.Databases(ctx, acc.Name)
	if err != nil {
		return err
	}
	users, err := f.Store.DBUsers(ctx, acc.Name)
	if err != nil || len(dbs)+len(users) == 0 {
		return err
	}
	da, err := f.dbAgent()
	if err != nil {
		return err
	}
	if _, err := da.ReleaseDBs(ctx, acc.Name); err != nil {
		return err
	}
	for _, d := range dbs {
		if d.Server != mysqlServer {
			return errNotYet("db." + d.Server)
		}
		if err := da.DropDB(ctx, acc.Name, d.Name); err != nil {
			return err
		}
		if _, err := f.Store.DeleteDatabase(ctx, d.Server, d.Name); err != nil {
			return err
		}
	}
	for _, u := range users {
		if err := dropDBUser(ctx, da, acc.Name, u.Name); err != nil {
			return err
		}
		if err := f.Store.DeleteDBUser(ctx, u.Server, u.Name); err != nil {
			return err
		}
	}
	return nil
}
