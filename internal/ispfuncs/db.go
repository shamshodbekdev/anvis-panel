package ispfuncs

import (
	"context"
	"errors"
	"regexp"
	"strconv"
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

// The database servers ("name->MySQL", "name->PostgreSQL" pairs, as listed).
const (
	mysqlServer = "MySQL"
	pgServer    = "PostgreSQL"
)

// PGAgent manages an account's PostgreSQL databases and roles on the node (agent/src/pg.rs).
type PGAgent interface {
	PGCreateDB(ctx context.Context, account, name string) error
	PGDropDB(ctx context.Context, account, name string) error
	PGSetUser(ctx context.Context, account, name, hash string, grant []string, connLimit int) error
	PGDropUser(ctx context.Context, account, name string, databases []string) error
	PGSuspend(ctx context.Context, account string, suspended bool) error
	PGSizes(ctx context.Context, account string) (map[string]uint64, error)
}

// dbServerOps is what one database server does for an account.
type dbServerOps interface {
	createDB(ctx context.Context, account, name, charset string) error
	dropDB(ctx context.Context, account, name string) error
	// setUser: hash "" keeps the password; dbs are the account's databases on this server
	setUser(ctx context.Context, acc store.Account, name, hash string, grant []string) error
	dropUser(ctx context.Context, account, name string, dbs []string) error
	suspend(ctx context.Context, account string, suspended bool) error
	hash(password string) (string, error)
	maxDB() int
	maxUser() int
}

// DBLimitsAgent puts the plan's limits on an account's MySQL users (agent db.limits).
type DBLimitsAgent interface {
	SetDBLimits(ctx context.Context, account string, l agent.DBLimits) error
}

// dbLimitsOf: the plan's MySQL limits (an empty or invalid value: none).
func dbLimitsOf(acc store.Account) agent.DBLimits {
	n := func(k string) int {
		v, err := strconv.Atoi(acc.Limits[k])
		if err != nil || v < 0 {
			return 0
		}
		return v
	}
	return agent.DBLimits{MaxUserConnections: min(n("limit_mysql_maxuserconn"), 10000),
		MaxQueriesPerHour: min(n("limit_mysql_query"), 100_000_000), MaxUpdatesPerHour: min(n("limit_mysql_update"), 100_000_000),
		MaxConnectionsPerHour: min(n("limit_mysql_maxconn"), 100_000_000)}
}

// applyDBLimits puts the account's plan limits on its MySQL users; with force also when the
// plan has none (so limits a previous plan had are lifted).
func (f *Funcs) applyDBLimits(ctx context.Context, acc store.Account, force bool) error {
	la, ok := f.Agent.(DBLimitsAgent)
	if !ok || f.Agent == nil {
		return nil
	}
	l := dbLimitsOf(acc)
	if !force && l == (agent.DBLimits{}) {
		return nil
	}
	users, err := f.Store.DBUsers(ctx, acc.Name)
	if err != nil {
		return err
	}
	for _, u := range users {
		if u.Server == mysqlServer {
			return la.SetDBLimits(ctx, acc.Name, l)
		}
	}
	return nil
}

type mysqlOps struct{ a DBAgent }

func (m mysqlOps) createDB(ctx context.Context, account, name, charset string) error {
	return m.a.CreateDB(ctx, account, name, charset)
}
func (m mysqlOps) dropDB(ctx context.Context, account, name string) error {
	return m.a.DropDB(ctx, account, name)
}
func (m mysqlOps) setUser(ctx context.Context, acc store.Account, name, hash string, grant []string) error {
	if err := m.a.SetDBUser(ctx, acc.Name, name, hash, grant); err != nil {
		return err
	}
	// a new user takes the plan's limits too
	if la, ok := m.a.(DBLimitsAgent); ok {
		if l := dbLimitsOf(acc); l != (agent.DBLimits{}) {
			return la.SetDBLimits(ctx, acc.Name, l)
		}
	}
	return nil
}
func (m mysqlOps) dropUser(ctx context.Context, account, name string, _ []string) error {
	return dropDBUser(ctx, m.a, account, name)
}
func (m mysqlOps) suspend(ctx context.Context, account string, suspended bool) error {
	return m.a.SuspendDBs(ctx, account, suspended)
}
func (mysqlOps) hash(pw string) (string, error) { return pwhash.MySQLNative(pw), nil }
func (mysqlOps) maxDB() int                     { return 64 }
func (mysqlOps) maxUser() int                   { return 32 }

type pgOps struct{ a PGAgent }

func (p pgOps) createDB(ctx context.Context, account, name, _ string) error {
	return p.a.PGCreateDB(ctx, account, name)
}
func (p pgOps) dropDB(ctx context.Context, account, name string) error {
	return p.a.PGDropDB(ctx, account, name)
}
func (p pgOps) setUser(ctx context.Context, acc store.Account, name, hash string, grant []string) error {
	// the plan's connections per user (limit_mysql_maxuserconn, as for MySQL), else the agent's
	conn, _ := strconv.Atoi(acc.Limits["limit_mysql_maxuserconn"])
	return p.a.PGSetUser(ctx, acc.Name, name, hash, grant, min(max(conn, 0), 1000))
}
func (p pgOps) dropUser(ctx context.Context, account, name string, dbs []string) error {
	err := p.a.PGDropUser(ctx, account, name, dbs)
	if ae := new(agent.Error); errors.As(err, &ae) && ae.Code == agent.CodeNotFound {
		return nil
	}
	return err
}
func (p pgOps) suspend(ctx context.Context, account string, suspended bool) error {
	return p.a.PGSuspend(ctx, account, suspended)
}
func (pgOps) hash(pw string) (string, error) { return pwhash.PostgresSCRAM(pw) }
func (pgOps) maxDB() int                     { return 63 }
func (pgOps) maxUser() int                   { return 63 }

// dbServers: the servers this node offers, MySQL first.
func (f *Funcs) dbServers() []string {
	if _, ok := f.Agent.(PGAgent); ok && f.Agent != nil {
		return []string{mysqlServer, pgServer}
	}
	return []string{mysqlServer}
}

// dbOps is the server's operations on the node; an unknown server is the field's error.
func (f *Funcs) dbOps(server string) (dbServerOps, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	switch server {
	case mysqlServer:
		da, err := f.dbAgent()
		if err != nil {
			return nil, err
		}
		return mysqlOps{da}, nil
	case pgServer:
		if pa, ok := f.Agent.(PGAgent); ok {
			return pgOps{pa}, nil
		}
	}
	return nil, ispmgr.ErrValueAs("server", "Database server", server, "")
}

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

// dbOf resolves a "name->server" pair (or a bare name: MySQL) to a database the caller may
// manage, with its server.
func (f *Funcs) dbOf(ctx context.Context, c *ispmgr.Call, pair string) (string, string, store.Account, error) {
	name, server, _ := strings.Cut(pair, "->")
	if server == "" {
		server = mysqlServer
	}
	owner, err := f.Store.DatabaseOwner(ctx, server, name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", "", store.Account{}, ispmgr.ErrMissedAs("elid", "", pair)
		}
		return "", "", store.Account{}, err
	}
	acc, err := f.Store.Account(ctx, owner)
	if err != nil || (owner != c.Acting.Name && !mayManage(c.Acting, acc)) {
		return "", "", acc, ispmgr.ErrMissedAs("elid", "", pair)
	}
	return name, server, acc, nil
}

// serverDBs lists the account's databases on one server.
func (f *Funcs) serverDBs(ctx context.Context, account, server string) ([]string, error) {
	dbs, err := f.Store.Databases(ctx, account)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range dbs {
		if d.Server == server {
			out = append(out, d.Name)
		}
	}
	return out, nil
}

func (f *Funcs) dbEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	if !c.Req.Submit {
		d := ispmgr.Form("db.edit", ispmgr.Field{Key: "elid", Val: s(c.Req.ElID)}, ispmgr.Field{Key: "name"},
			ispmgr.Field{Key: "server", Val: s(mysqlServer)}, ispmgr.Field{Key: "charset", Val: s("utf8mb4")},
			ispmgr.Field{Key: "user", Val: s("*")}, ispmgr.Field{Key: "username"})
		var opts []ispmgr.Option
		for _, srv := range f.dbServers() {
			opts = append(opts, ispmgr.Option{Key: srv, Label: srv})
		}
		d.SLists = append(d.SLists, ispmgr.SList{Name: "server", Options: opts})
		return d, nil
	}
	if c.Req.ElID != "" {
		return nil, errNotYet("db.edit elid") // a database is not renamed or moved
	}
	server := p.Get("server")
	if server == "" {
		server = mysqlServer
	}
	ops, err := f.dbOps(server)
	if err != nil {
		return nil, err
	}
	target := p.Get("name")
	defer func() { f.audit(ctx, c, "db.edit", target, nil, err) }() // never the password

	acc, err := f.siteOwner(ctx, c)
	if err != nil {
		return nil, err
	}
	charset := p.Get("charset")
	if charset == "" {
		charset = "utf8mb4"
	}
	if !dbCharsets[charset] {
		return nil, ispmgr.ErrValueAs("charset", "Charset", charset, "")
	}
	name := dbName(acc.Name, p.Get("name"), ops.maxDB())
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
	user = dbName(acc.Name, user, ops.maxUser())
	if user == "" {
		return nil, ispmgr.ErrValueAs("username", "Username", p.Get("username"), "")
	}
	existing, err := f.dbUserOwner(ctx, server, user)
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
		if err := weakPassword("password", pw, user); err != nil {
			return nil, err
		}
		if hash, err = ops.hash(pw); err != nil {
			return nil, err
		}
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
	db := store.Database{Server: server, Name: name, Account: acc.Name}
	if err := f.Store.CreateDatabase(ctx, db); errors.Is(err, store.ErrExists) {
		return nil, ispmgr.ErrExistsAs("db", "Database", name)
	} else if err != nil {
		return nil, err
	}
	undo := func() {
		_ = ops.dropDB(ctx, acc.Name, name)
		_, _ = f.Store.DeleteDatabase(ctx, server, name)
	}
	if err := ops.createDB(ctx, acc.Name, name, charset); err != nil {
		_, _ = f.Store.DeleteDatabase(ctx, server, name)
		if ae := new(agent.Error); errors.As(err, &ae) && ae.Code == agent.CodeExists {
			return nil, ispmgr.ErrExistsAs("db", "Database", name)
		}
		return nil, err
	}
	if err := ops.setUser(ctx, acc, user, hash, []string{name}); err != nil {
		undo()
		return nil, err
	}
	if err := f.Store.PutDBUser(ctx, store.DBUser{Server: server, Name: user, Account: acc.Name}, name); err != nil {
		undo()
		return nil, err
	}
	return ispmgr.Done("db.edit").Set("elid", s(name+"->"+server)), nil
}

// dbUserOwner: the account of a database user on a server, "" if there is none.
func (f *Funcs) dbUserOwner(ctx context.Context, server, user string) (string, error) {
	owner, err := f.Store.DBUserOwner(ctx, server, user)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return owner, err
}

// dbDelete drops databases, and with each the users left without any database (as the
// previous panel did).
func (f *Funcs) dbDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	for _, pair := range elids(c) {
		name, server, acc, err := f.dbOf(ctx, c, pair)
		if err != nil {
			return nil, err
		}
		ops, err := f.dbOps(server)
		if err != nil {
			return nil, err
		}
		err = ops.dropDB(ctx, acc.Name, name)
		var orphans []string
		if err == nil {
			orphans, err = f.Store.DeleteDatabase(ctx, server, name)
		}
		var left []string
		if err == nil && len(orphans) > 0 {
			left, err = f.serverDBs(ctx, acc.Name, server)
		}
		for _, u := range orphans {
			if err == nil {
				err = ops.dropUser(ctx, acc.Name, u, left)
			}
			if err == nil {
				err = f.Store.DeleteDBUser(ctx, server, u)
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
	name, server, acc, err := f.dbOf(ctx, c, c.Req.ElID)
	if err != nil {
		return nil, err
	}
	grants, err := f.Store.DBGrants(ctx, server, acc.Name)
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
	name, server, acc, err := f.dbOf(ctx, c, plid)
	if err != nil {
		return nil, err
	}
	if !c.Req.Submit {
		return ispmgr.Form("db.users.edit", ispmgr.Field{Key: "elid", Val: s(c.Req.ElID)},
			ispmgr.Field{Key: "plid", Val: s(plid)}, ispmgr.Field{Key: "name", Val: s(c.Req.ElID)}), nil
	}
	ops, err := f.dbOps(server)
	if err != nil {
		return nil, err
	}
	user := c.Req.ElID
	create := user == ""
	if create {
		user = dbName(acc.Name, p.Get("name"), ops.maxUser())
	}
	defer func() { f.audit(ctx, c, "db.users.edit", name+"/"+user, nil, err) }()
	if user == "" {
		return nil, ispmgr.ErrValueAs("name", "Username", p.Get("name"), "")
	}
	grants, err := f.Store.DBGrants(ctx, server, acc.Name)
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
	owner, err := f.dbUserOwner(ctx, server, user)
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
		if err := weakPassword("password", pw, user); err != nil {
			return nil, err
		}
		if hash, err = ops.hash(pw); err != nil {
			return nil, err
		}
	}
	if owner == "" {
		if err := limitCheck(acc, "limit_db_users", "database users", func() (int, error) {
			return f.Store.CountDBUsers(ctx, acc.Name)
		}); err != nil {
			return nil, err
		}
	}
	if err := ops.setUser(ctx, acc, user, hash, []string{name}); err != nil {
		return nil, err
	}
	if err := f.Store.PutDBUser(ctx, store.DBUser{Server: server, Name: user, Account: acc.Name}, name); err != nil {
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
	users, err := f.Store.DBUsers(ctx, acc.Name)
	if err != nil || len(users) == 0 {
		return err
	}
	servers := map[string]bool{}
	for _, u := range users {
		servers[u.Server] = true
	}
	for _, srv := range []string{mysqlServer, pgServer} {
		if !servers[srv] {
			continue
		}
		ops, err := f.dbOps(srv)
		if err != nil {
			return err
		}
		if err := ops.suspend(ctx, acc.Name, !acc.Active); err != nil {
			return err
		}
	}
	return nil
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
	uses := map[string]bool{}
	for _, d := range dbs {
		uses[d.Server] = true
	}
	for _, u := range users {
		uses[u.Server] = true
	}
	if uses[mysqlServer] {
		da, err := f.dbAgent()
		if err != nil {
			return err
		}
		if _, err := da.ReleaseDBs(ctx, acc.Name); err != nil {
			return err
		}
	}
	// the users first (PostgreSQL hands what they own in the databases to the server)
	for _, u := range users {
		ops, err := f.dbOps(u.Server)
		if err != nil {
			return err
		}
		left, err := f.serverDBs(ctx, acc.Name, u.Server)
		if err != nil {
			return err
		}
		if err := ops.dropUser(ctx, acc.Name, u.Name, left); err != nil {
			return err
		}
		if err := f.Store.DeleteDBUser(ctx, u.Server, u.Name); err != nil {
			return err
		}
	}
	for _, d := range dbs {
		ops, err := f.dbOps(d.Server)
		if err != nil {
			return err
		}
		if err := ops.dropDB(ctx, acc.Name, d.Name); err != nil {
			return err
		}
		if _, err := f.Store.DeleteDatabase(ctx, d.Server, d.Name); err != nil {
			return err
		}
	}
	return nil
}

// DBWatchdogAgent stops long statements of the accounts (agent db.watchdog).
type DBWatchdogAgent interface {
	DBWatchdog(ctx context.Context, maxSeconds int) ([]agent.Stopped, error)
}

// MySQLWatchdog stops the accounts' MySQL statements running longer than maxSeconds and
// writes each into the audit log (as the system), so the owner sees what was stopped.
func (f *Funcs) MySQLWatchdog(ctx context.Context, maxSeconds int) ([]agent.Stopped, error) {
	wa, ok := f.Agent.(DBWatchdogAgent)
	if !ok || f.Agent == nil || maxSeconds <= 0 {
		return nil, nil
	}
	stopped, err := wa.DBWatchdog(ctx, maxSeconds)
	for _, st := range stopped {
		_ = f.Store.Audit(ctx, store.AuditEntry{Actor: "system", Action: "db.watchdog", Target: st.Account + "/" + st.User,
			Params: map[string]string{"seconds": strconv.Itoa(st.Seconds)}})
	}
	return stopped, err
}
