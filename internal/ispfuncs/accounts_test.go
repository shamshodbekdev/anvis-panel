package ispfuncs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/crontab"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
	"github.com/shamshodbekdev/anvis-panel/internal/web"
)

// fakeAgent keeps the "system" in memory and records every call.
type fakeAgent struct {
	mu         sync.Mutex
	traffic    map[string]int64 // web.traffic's next answer
	trafficErr string
	sites      map[string]web.Site // applied site configurations
	certs      map[string][]string // account/name -> names
	mail       map[string]agent.MailDomain
	boxes      map[string]agent.Mailbox
	ftp        map[string]agent.FTPUser
	crontabs   map[string]fakeCrontab // account -> its crontab
	files      map[string]map[string]*fakeFile
	spool      string                    // the panel's spool directory
	dbs        map[string]string         // database -> account
	dbUsers    map[string][]string       // user -> granted databases
	dbHosts    map[string]string         // user -> "localhost" | "dsbl_localhost"
	pg         *fakePG                   // PostgreSQL (pg_test.go)
	dbLimits   map[string]agent.DBLimits // MySQL limits per account (dblimits_test.go)
	users      map[string]*fakeUser
	zones      map[string][]agent.DNSRecord // PowerDNS: zone -> records
	nextRec    uint64
	calls      []string
	nextUID    int
	failNext   string // operation that fails once with an agent error code ("op:code")
	// accounts' containers: what runs in them, their limits, SSH access
	apps       map[string]agent.ContainerApps
	containers map[string]fakeContainer
	ssh        map[string]bool
	appStates  map[string][]agent.AppState
}

type fakeUser struct {
	password string
	legacy   bool
	shell    string
	locked   bool
	blockKB  uint64
	inodes   uint64
	lve      agent.LVE
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{users: map[string]*fakeUser{}, nextUID: 1001, sites: map[string]web.Site{}, certs: map[string][]string{},
		mail: map[string]agent.MailDomain{}, boxes: map[string]agent.Mailbox{}, ftp: map[string]agent.FTPUser{},
		crontabs: map[string]fakeCrontab{}, zones: map[string][]agent.DNSRecord{}, nextRec: 100, dbs: map[string]string{}, dbUsers: map[string][]string{}, dbHosts: map[string]string{}}
}

func (f *fakeAgent) WebApply(_ context.Context, site web.Site) (bool, error) {
	if err := f.note("web.apply", site.Name); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.users[site.Account]; !ok {
		return false, &agent.Error{Op: "web.apply", Code: agent.CodeNotFound, Message: "no account"}
	}
	f.sites[site.Name] = site
	return true, nil
}

func (f *fakeAgent) WebRemove(_ context.Context, account, name string) (bool, error) {
	if err := f.note("web.remove", name); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, had := f.sites[name]
	delete(f.sites, name)
	return had, nil
}

func (f *fakeAgent) SelfSignedCert(_ context.Context, account, name string, names []string) (bool, error) {
	if err := f.note("cert.selfsigned", name); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.certs[account+"/"+name]; ok {
		return false, nil
	}
	f.certs[account+"/"+name] = names
	return true, nil
}

func (f *fakeAgent) InstallCert(_ context.Context, account, name string, cert, chain, key []byte) (bool, error) {
	if err := f.note("cert.install", name); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.certs[account+"/"+name] = []string{string(cert)}
	return true, nil
}

func (f *fakeAgent) DeleteCert(_ context.Context, account, name string) (bool, error) {
	if err := f.note("cert.delete", name); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, had := f.certs[account+"/"+name]
	delete(f.certs, account+"/"+name)
	return had, nil
}

func (f *fakeAgent) site(name string) (web.Site, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sites[name]
	return s, ok
}

func (f *fakeAgent) SetMailDomain(_ context.Context, d agent.MailDomain) error {
	if err := f.note("mail.domain.set", d.Name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mail[d.Name] = d
	return nil
}

func (f *fakeAgent) RemoveMailDomain(_ context.Context, account, name string) error {
	if err := f.note("mail.domain.remove", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.mail, name)
	for a := range f.boxes {
		if strings.HasSuffix(a, "@"+name) {
			delete(f.boxes, a)
		}
	}
	return nil
}

func (f *fakeAgent) SetMailbox(_ context.Context, b agent.Mailbox) error {
	if err := f.note("mail.box.set", b.Address); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	_, dom, _ := strings.Cut(b.Address, "@")
	if _, ok := f.mail[dom]; !ok {
		return &agent.Error{Op: "mail.box.set", Code: agent.CodeNotFound, Message: "no mail domain"}
	}
	f.boxes[b.Address] = b
	return nil
}

func (f *fakeAgent) RemoveMailbox(_ context.Context, account, address string) error {
	if err := f.note("mail.box.remove", address); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.boxes, address)
	return nil
}

func (f *fakeAgent) MailDKIM(_ context.Context, domain string, bits int) (agent.DKIM, error) {
	if err := f.note("mail.dkim", domain); err != nil {
		return agent.DKIM{}, err
	}
	return agent.DKIM{Selector: "dkim", TXT: "v=DKIM1; k=rsa; s=email; p=KEY" + domain}, nil
}

type fakeCrontab struct {
	jobs        []agent.CronJob
	suspended   bool
	inContainer bool
}

func (f *fakeAgent) SetCron(_ context.Context, account string, jobs []agent.CronJob, suspended, inContainer bool) error {
	if err := f.note("cron.set", account); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.users[account]; !ok {
		return &agent.Error{Op: "cron.set", Code: "not_found", Message: "no such account: " + account}
	}
	for _, j := range jobs {
		if _, ok := crontab.Schedule(j.Schedule); !ok || j.Command == "" {
			return &agent.Error{Op: "cron.set", Code: "invalid", Message: "invalid job"}
		}
	}
	f.crontabs[account] = fakeCrontab{jobs: jobs, suspended: suspended, inContainer: inContainer}
	return nil
}

func (f *fakeAgent) RemoveCron(_ context.Context, account string) error {
	if err := f.note("cron.remove", account); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.crontabs, account)
	return nil
}

func (f *fakeAgent) SetFTPUser(_ context.Context, u agent.FTPUser) error {
	if err := f.note("ftp.user.set", u.Name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if old, ok := f.ftp[u.Name]; ok && old.Account != u.Account {
		return &agent.Error{Op: "ftp.user.set", Code: "refused", Message: "another account's user"}
	}
	f.ftp[u.Name] = u
	return nil
}

func (f *fakeAgent) RemoveFTPUser(_ context.Context, account, name string) error {
	if err := f.note("ftp.user.remove", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ftp[name].Account == account {
		delete(f.ftp, name)
	}
	return nil
}

func (f *fakeAgent) CreateDB(_ context.Context, account, name, charset string) error {
	if err := f.note("db.create", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.dbs[name]; ok {
		return &agent.Error{Op: "db.create", Code: agent.CodeExists, Message: "exists"}
	}
	f.dbs[name] = account
	return nil
}

func (f *fakeAgent) DropDB(_ context.Context, account, name string) error {
	if err := f.note("db.drop", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.dbs, name)
	for u, g := range f.dbUsers {
		f.dbUsers[u] = slices.DeleteFunc(g, func(d string) bool { return d == name })
	}
	return nil
}

func (f *fakeAgent) SetDBUser(_ context.Context, account, name, hash string, grant []string) error {
	if err := f.note("db.user.set", name+" "+hash); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.dbHosts[name]; !ok {
		if hash == "" {
			return &agent.Error{Op: "db.user.set", Code: "invalid", Message: "hash required"}
		}
		f.dbHosts[name] = "localhost"
	}
	f.dbUsers[name] = append(f.dbUsers[name], grant...)
	return nil
}

func (f *fakeAgent) DropDBUser(_ context.Context, account, name string) error {
	if err := f.note("db.user.drop", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.dbHosts[name]; !ok {
		return &agent.Error{Op: "db.user.drop", Code: agent.CodeNotFound, Message: "no database user"}
	}
	delete(f.dbUsers, name)
	delete(f.dbHosts, name)
	return nil
}

func (f *fakeAgent) SuspendDBs(_ context.Context, account string, suspended bool) error {
	if err := f.note("db.suspend", account); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for u := range f.dbHosts {
		if strings.HasPrefix(u, account+"_") {
			f.dbHosts[u] = map[bool]string{true: "dsbl_localhost", false: "localhost"}[suspended]
		}
	}
	return nil
}

func (f *fakeAgent) ReleaseDBs(_ context.Context, account string) (agent.DBRelease, error) {
	if err := f.note("db.release", account); err != nil {
		return agent.DBRelease{}, err
	}
	return agent.DBRelease{Users: []string{account + "_x"}, Killed: 3}, nil
}

func (f *fakeAgent) DBSizes(_ context.Context, account string) (map[string]uint64, error) {
	if err := f.note("db.sizes", account); err != nil {
		return nil, err
	}
	return map[string]uint64{account + "_wp": 5 << 20}, nil
}

func (f *fakeAgent) DBVersion(context.Context) (string, error) {
	return "8.0.46-cll-lve", f.note("db.version", "")
}

func (f *fakeAgent) OpenDBSession(_ context.Context, account, name, hash, db string) error {
	return f.note("db.session.open", account+" "+name+" "+hash+" "+db)
}

func (f *fakeAgent) SweepDBSessions(_ context.Context, before time.Time) ([]string, error) {
	return nil, f.note("db.session.sweep", strconv.FormatInt(before.Unix(), 10))
}

func (f *fakeAgent) DNSZone(_ context.Context, zone string) ([]agent.DNSRecord, error) {
	if err := f.note("dns.zone.get", zone); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	recs, ok := f.zones[zone]
	if !ok {
		return nil, &agent.Error{Op: "dns.zone.get", Code: agent.CodeNotFound, Message: "no zone"}
	}
	return append([]agent.DNSRecord(nil), recs...), nil
}

func (f *fakeAgent) CreateDNSZone(_ context.Context, zone, primary, hostmaster string, serial uint32, records []agent.DNSRecord) error {
	if err := f.note("dns.zone.create", zone); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.zones[zone]; ok {
		return &agent.Error{Op: "dns.zone.create", Code: agent.CodeExists, Message: "exists"}
	}
	recs := []agent.DNSRecord{{ID: f.nextRec, Name: zone, Type: "SOA", Content: fmt.Sprintf("%s %s %d 10800 3600 604800 3600", primary, hostmaster, serial), TTL: 3600}}
	f.nextRec++
	for _, r := range records {
		r.ID = f.nextRec
		f.nextRec++
		recs = append(recs, r)
	}
	f.zones[zone] = recs
	return nil
}

func (f *fakeAgent) RemoveDNSZone(_ context.Context, zone string) error {
	if err := f.note("dns.zone.remove", zone); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.zones, zone)
	return nil
}

func (f *fakeAgent) SetDNSRecord(_ context.Context, zone string, id uint64, r agent.DNSRecord) (uint64, error) {
	if err := f.note("dns.record.set", zone+" "+r.Type+" "+r.Name+" "+r.Content); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	recs, ok := f.zones[zone]
	if !ok {
		return 0, &agent.Error{Op: "dns.record.set", Code: agent.CodeNotFound, Message: "no zone"}
	}
	if id == 0 {
		r.ID = f.nextRec
		f.nextRec++
		f.zones[zone] = append(recs, r)
		return r.ID, nil
	}
	for i := range recs {
		if recs[i].ID == id && recs[i].Type != "SOA" {
			r.ID = id
			recs[i] = r
			return id, nil
		}
	}
	return 0, &agent.Error{Op: "dns.record.set", Code: agent.CodeNotFound, Message: "no record"}
}

func (f *fakeAgent) DeleteDNSRecord(_ context.Context, zone string, id uint64) error {
	if err := f.note("dns.record.delete", zone); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	recs := f.zones[zone]
	for i := range recs {
		if recs[i].ID == id && recs[i].Type != "SOA" {
			f.zones[zone] = append(recs[:i], recs[i+1:]...)
			return nil
		}
	}
	return &agent.Error{Op: "dns.record.delete", Code: agent.CodeNotFound, Message: "no record"}
}

// count is how many calls were noted as exactly call ("op name").
func (f *fakeAgent) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

func (f *fakeAgent) note(op, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, op+" "+name)
	if op2, code, ok := strings.Cut(f.failNext, ":"); ok && op2 == op {
		f.failNext = ""
		if code == "unavailable" {
			return agent.ErrUnavailable
		}
		return &agent.Error{Op: op, Code: code, Message: "fake"}
	}
	return nil
}

func (f *fakeAgent) EnsureAccount(_ context.Context, name, shell, password string) (agent.Account, error) {
	if err := f.note("ensure", name); err != nil {
		return agent.Account{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[name]
	if !ok {
		u = &fakeUser{}
		f.users[name] = u
		f.nextUID++
	}
	u.shell = shell
	if password != "" {
		u.password = password
	}
	return agent.Account{Name: name, UID: f.nextUID - 1, GID: f.nextUID - 1, Home: "/var/www/" + name + "/data"}, nil
}

func (f *fakeAgent) SetPassword(_ context.Context, name, password string) error {
	if err := f.note("set_password", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[name].password, f.users[name].legacy = password, false
	return nil
}

func (f *fakeAgent) VerifyPassword(_ context.Context, name, password string) (bool, bool, error) {
	if err := f.note("verify", name); err != nil {
		return false, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.users[name]
	if !ok || u.locked {
		return false, false, nil
	}
	return u.password == password, u.legacy && u.password == password, nil
}

func (f *fakeAgent) Lock(_ context.Context, name string) error {
	if err := f.note("lock", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[name].locked = true
	return nil
}

func (f *fakeAgent) Unlock(_ context.Context, name string) error {
	if err := f.note("unlock", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[name].locked = false
	return nil
}

func (f *fakeAgent) DeleteAccount(_ context.Context, name, _ string) error {
	if err := f.note("delete", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.users, name)
	return nil
}

func (f *fakeAgent) SetQuota(_ context.Context, name, _ string, blockKB, inodes uint64) error {
	if err := f.note("quota", name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.users[name].blockKB, f.users[name].inodes = blockKB, inodes
	return nil
}

func (f *fakeAgent) ApplyLVE(_ context.Context, name string, l agent.LVE, remove bool) error {
	op := "lve"
	if remove {
		op = "lve-remove"
	}
	if err := f.note(op, name); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if u := f.users[name]; u != nil {
		u.lve = l
	}
	return nil
}

func (f *fakeAgent) GetQuota(_ context.Context, name, _ string) (agent.Quota, error) {
	if err := f.note("quota.get", name); err != nil {
		return agent.Quota{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.users[name]
	return agent.Quota{BlockHardKB: u.blockKB, InodeHard: u.inodes}, nil
}

func (f *fakeAgent) user(name string) *fakeUser {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.users[name]
}

func (f *fakeAgent) callCount(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

type writeEnv struct {
	srv   *ispmgr.Server
	st    *store.Store
	agent *fakeAgent
	funcs *Funcs
	auth  *Auth
}

func newWriteEnv(t *testing.T) *writeEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.ReplaceSnapshot(ctx, snapshot()); err != nil {
		t.Fatal(err)
	}
	if err := st.SetStaff(ctx, "billing", ispmgr.LevelAdmin, staffPW); err != nil {
		t.Fatal(err)
	}
	fa := newFakeAgent()
	// the snapshot's accounts exist on the "system" too
	for _, n := range []string{"uxs1", "uxs2", "custom", "res1"} {
		fa.users[n] = &fakeUser{password: n + " pw", shell: "/bin/bash"}
	}
	auth := &Auth{Store: st, Accounts: &AgentPasswords{Agent: fa}}
	srv := ispmgr.NewServer(auth, slog.New(slog.NewTextHandler(io.Discard, nil)))
	auth.Register(srv)
	fa.spool = t.TempDir()
	funcs := &Funcs{Store: st, PHP: testPHP(), Agent: fa, SiteIP: "203.0.113.7", Spool: fa.spool,
		DNS: DNSConfig{NameServers: []string{"ns1.example.net", "ns2.example.net"}}}
	funcs.Register(srv)
	return &writeEnv{srv: srv, st: st, agent: fa, funcs: funcs, auth: auth}
}

func testPHP() *PHPInventory {
	return NewPHPInventory(PHP{Short: "7.4", Full: "7.4.33", Flavor: "alt", Binary: "/opt/alt/php74/usr/bin/php"},
		PHP{Short: "8.4", Full: "8.4.28", Flavor: "alt", Binary: "/opt/alt/php84/usr/bin/php"})
}

func (e *writeEnv) call(t *testing.T, auth, fn string, form url.Values) doc {
	t.Helper()
	return call(t, e.srv, auth, fn, form)
}

func errOf(d doc) string {
	if d.Error == nil {
		return ""
	}
	return d.Error.Type + "/" + d.Error.Object
}

func TestCreateAccount(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "name": {"uxs9"}, "passwd": {"New pw 1"},
		"confirm": {"New pw 1"}, "preset": {"nano"}, "limit_webdomains": {"3"},
		"limit_cl_cagefs": {"on"}, "limit_cl_cpu": {"50"}, "limit_cl_pmem": {"512"}, "limit_cl_maxentryprocs": {"8"},
		"limit_cl_nproc": {"30"}, "limit_cl_io": {"512"}})
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if v := formValue(d, "elid"); v != "uxs9" {
		t.Errorf("elid %q", v)
	}
	if _, ok := d.raw["ok"]; !ok {
		t.Error("no ok")
	}
	a, err := e.st.Account(ctx, "uxs9")
	if err != nil {
		t.Fatal(err)
	}
	if a.Preset != "nano" || a.Limits["limit_quota"] != "2048" || a.Limits["limit_webdomains"] != "3" ||
		a.UID == 0 || a.Home != "/var/www/uxs9/data" || !a.Active || a.Level != ispmgr.LevelUser || a.Owner != "" {
		t.Errorf("stored %+v", a)
	}
	u := e.agent.user("uxs9")
	if u.password != "New pw 1" || u.blockKB != 2048*1024 || u.shell != "/bin/bash" {
		t.Errorf("system %+v", u)
	}
	// CageFS and the plan's LVE limits (CloudLinux), from limit_cl_*
	if want := (agent.LVE{CageFS: true, Speed: 50, PmemMB: 512, EP: 8, Nproc: 30, IOKB: 512}); u.lve != want {
		t.Errorf("lve %+v", u.lve)
	}
	// the new account signs in
	if d := e.call(t, "uxs9:New pw 1", "webdomain", nil); d.Error != nil {
		t.Errorf("sign-in: %+v", d.Error)
	}
	// audited, without the password
	log, _ := e.st.AuditLog(ctx, 5)
	if len(log) == 0 || log[0].Action != "user.create" || log[0].Target != "uxs9" || log[0].Result != "ok" {
		t.Fatalf("audit %+v", log)
	}
	for _, l := range log {
		for _, v := range l.Params {
			if strings.Contains(v, "New pw 1") {
				t.Fatal("password in the audit log")
			}
		}
	}
}

func TestCreateAccountErrors(t *testing.T) {
	e := newWriteEnv(t)
	for _, tc := range []struct {
		form url.Values
		want string
		msg  string
	}{
		{url.Values{"name": {"uxs1"}, "passwd": {"Long-pw-x"}, "preset": {"nano"}}, "exists/user", "User with 'uxs1' already exists"},
		{url.Values{"name": {"uxs9"}, "passwd": {"Long-pw-x"}, "preset": {"nosuch"}}, "missed/preset", "Template with  'nosuch' does not exist "},
		{url.Values{"name": {"Bad Name"}, "passwd": {"Long-pw-x"}, "preset": {"nano"}}, "value/name", ""},
		{url.Values{"name": {"uxs9"}, "preset": {"nano"}}, "value/passwd", ""},
	} {
		tc.form.Set("sok", "ok")
		d := e.call(t, admin(), "user.edit", tc.form)
		if errOf(d) != tc.want {
			t.Errorf("%v: got %s want %s", tc.form, errOf(d), tc.want)
		}
		if tc.msg != "" {
			var m struct {
				Msg struct {
					V string `json:"$"`
				} `json:"msg"`
			}
			_ = jsonUnmarshal(d.raw["error"], &m)
			if m.Msg.V != tc.msg {
				t.Errorf("message %q want %q", m.Msg.V, tc.msg)
			}
		}
	}
	if n := e.agent.callCount("ensure"); n != 0 {
		t.Errorf("the system was touched %d times for refused requests", n)
	}
	// a hosting account cannot create accounts
	d := e.call(t, "uxs1:uxs1 pw", "user.edit", url.Values{"sok": {"ok"}, "name": {"uxs9"}, "passwd": {"Long-pw-x"}})
	if errOf(d) != "access/user" {
		t.Errorf("account created an account: %s", errOf(d))
	}
}

func TestCreateFailureLeavesNoRecordAndRetryConverges(t *testing.T) {
	e := newWriteEnv(t)
	form := url.Values{"sok": {"ok"}, "name": {"uxs9"}, "passwd": {"Long-pw-1"}, "preset": {"nano"}}
	e.agent.failNext = "quota:failed"
	if d := e.call(t, admin(), "user.edit", form); d.Error == nil {
		t.Fatal("a failed quota must fail the creation")
	}
	if _, err := e.st.Account(context.Background(), "uxs9"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("a half-created account was recorded")
	}
	if d := e.call(t, admin(), "user.edit", form); d.Error != nil { // the billing system retries
		t.Fatalf("retry: %+v", d.Error)
	}
	if u := e.agent.user("uxs9"); u.blockKB != 2048*1024 {
		t.Errorf("after retry %+v", u)
	}
	e.agent.failNext = "ensure:refused" // a system user of that name that is not ours
	d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "name": {"mysql"}, "passwd": {"Long-pw-1"}})
	if errOf(d) != "exists/name" {
		t.Errorf("refused name: %s", errOf(d))
	}
}

func TestResellerCreatesItsOwnClients(t *testing.T) {
	e := newWriteEnv(t)
	d := e.call(t, "res1:res1 pw", "user.edit", url.Values{"sok": {"ok"}, "name": {"rc1"}, "passwd": {"Long-pw-1"}, "preset": {"nano"}})
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	a, _ := e.st.Account(context.Background(), "rc1")
	if a.Owner != "res1" {
		t.Fatalf("owner %q", a.Owner)
	}
	// and may not touch the provider's accounts
	if d := e.call(t, "res1:res1 pw", "user.suspend", url.Values{"elid": {"uxs1"}}); errOf(d) != "missed/elid" {
		t.Errorf("reseller suspended a provider account: %s", errOf(d))
	}
	if d := e.call(t, "res1:res1 pw", "user.suspend", url.Values{"elid": {"rc1"}}); d.Error != nil {
		t.Errorf("reseller suspends its client: %+v", d.Error)
	}
}

func TestPasswordAndPresetChange(t *testing.T) {
	e := newWriteEnv(t)
	// the hosting service's set_password: passwd + confirm
	d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "passwd": {"Changed 2"}, "confirm": {"Changed 2"}})
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := e.call(t, "uxs1:Changed 2", "webdomain", nil); d.Error != nil {
		t.Fatalf("new password: %+v", d.Error)
	}
	if d := e.call(t, "uxs1:uxs1 pw", "webdomain", nil); d.Error == nil {
		t.Fatal("the old password still works")
	}
	// change_preset: preset + every limit of the preset (as preset_limits returns them)
	d = e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "preset": {"empty"},
		"limit_quota": {"4096"}, "limit_inodes": {"200000"}})
	if d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	a, _ := e.st.Account(context.Background(), "uxs1")
	if a.Preset != "empty" || a.Limits["limit_quota"] != "4096" || a.Limits["limit_webdomains"] != "" {
		t.Errorf("after preset change %+v", a)
	}
	if u := e.agent.user("uxs1"); u.blockKB != 4096*1024 || u.inodes != 200000 {
		t.Errorf("quota %+v", u)
	}
	// a new LVE limit reaches the node; the same limits again do not call it
	e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "limit_cl_cpu": {"75"}})
	if u := e.agent.user("uxs1"); u.lve.Speed != 75 {
		t.Errorf("lve after change %+v", u.lve)
	}
	before := e.agent.count("lve uxs1")
	e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "limit_cl_cpu": {"75"}})
	if n := e.agent.count("lve uxs1"); n != before {
		t.Errorf("unchanged limits applied again (%d -> %d)", before, n)
	}
	// shell off → nologin
	e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "limit_shell": {"off"}})
	if u := e.agent.user("uxs1"); u.shell != "/sbin/nologin" {
		t.Errorf("shell %q", u.shell)
	}
	if d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"ghost"}, "passwd": {"Long-pw-x"}}); errOf(d) != "value/elid" {
		t.Errorf("unknown account: %s", errOf(d))
	}
	if d := e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "preset": {"nosuch"}}); errOf(d) != "missed/preset" {
		t.Errorf("unknown preset: %s", errOf(d))
	}
}

func TestSuspendResume(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	if d := e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if a, _ := e.st.Account(ctx, "uxs1"); a.Active {
		t.Error("still active")
	}
	if !e.agent.user("uxs1").locked {
		t.Error("not locked on the system")
	}
	// the sites follow the account, as in the panel
	for _, n := range []string{"a.uz", "b.uz", "c.uz"} {
		if st, _ := e.st.Site(ctx, n); st.Active {
			t.Errorf("%s still active", n)
		}
	}
	if e.mustSite(t, "a.uz").Active || e.mustSite(t, "c.uz").Active {
		t.Error("sites still served")
	}
	if d := e.call(t, "uxs1:uxs1 pw", "webdomain", nil); d.Error == nil {
		t.Error("a suspended account signed in")
	}
	// suspending twice is fine, like the panel
	if d := e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Errorf("twice: %+v", d.Error)
	}
	if d := e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if d := e.call(t, "uxs1:uxs1 pw", "webdomain", nil); d.Error != nil {
		t.Errorf("resumed account cannot sign in: %+v", d.Error)
	}
	for _, n := range []string{"a.uz", "b.uz", "c.uz"} {
		if st, _ := e.st.Site(ctx, n); !st.Active || !e.mustSite(t, n).Active {
			t.Errorf("%s not resumed", n)
		}
	}
	applies := e.agent.callCount("web.apply")
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if e.agent.callCount("web.apply") != applies {
		t.Error("resuming an active account rewrote its sites")
	}
	// group action, all or nothing
	d := e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1, ghost"}})
	if errOf(d) != "missed/elid" {
		t.Errorf("group with unknown: %s", errOf(d))
	}
	if a, _ := e.st.Account(ctx, "uxs1"); !a.Active {
		t.Error("partial group action")
	}
	if d := e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1, custom"}}); d.Error != nil {
		t.Errorf("group: %+v", d.Error)
	}
}

func TestDelete(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "name": {"uxs9"}, "passwd": {"Long-pw-1"}, "preset": {"nano"}})
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs9"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if _, err := e.st.Account(ctx, "uxs9"); !errors.Is(err, store.ErrNotFound) {
		t.Error("record left")
	}
	if e.agent.user("uxs9") != nil {
		t.Error("system user left")
	}
	if e.agent.count("lve-remove uxs9") != 1 {
		t.Error("its LVE and CageFS were not given back")
	}
	// missing: ok, like the panel
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs9"}}); d.Error != nil {
		t.Errorf("missing: %+v", d.Error)
	}
	// an account whose zone the node will not remove stays (with its system user); a
	// retry finishes the job
	e.agent.failNext = "dns.zone.remove:failed"
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs1"}}); errOf(d) == "" {
		t.Error("no error")
	}
	if e.agent.user("uxs1") == nil {
		t.Error("the system user went while its zone stayed")
	}
	if _, err := e.st.DNSDomainByName(ctx, "a.uz"); err != nil {
		t.Error("the zone's record went while the node kept it")
	}
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("retry: %+v", d.Error)
	}
	if _, err := e.st.DNSDomainByName(ctx, "a.uz"); err == nil || e.agent.user("uxs1") != nil {
		t.Error("zone or user left after the retry")
	}
	before := e.agent.callCount("web.remove")
	// sites go with their account
	e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "name": {"uxs8"}, "passwd": {"Long-pw-1"}, "preset": {"empty"}})
	for _, s := range []string{"s1.uz", "s2.uz"} {
		if d := e.call(t, admin(), "webdomain.edit", url.Values{"sok": {"ok"}, "name": {s}, "owner": {"uxs8"}}); d.Error != nil {
			t.Fatal(errOf(d))
		}
	}
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs8"}}); d.Error != nil {
		t.Fatal(errOf(d))
	}
	if _, ok := e.agent.site("s1.uz"); ok || e.agent.callCount("web.remove") != before+2 || e.agent.user("uxs8") != nil {
		t.Error("sites or user left on the node")
	}
	if _, err := e.st.SiteFor(ctx, "www.s2.uz"); !errors.Is(err, store.ErrNotFound) {
		t.Error("site records left")
	}
	// a site the node will not remove keeps the account
	e.call(t, admin(), "user.edit", url.Values{"sok": {"ok"}, "name": {"uxs7"}, "passwd": {"Long-pw-1"}, "preset": {"empty"}})
	e.call(t, admin(), "webdomain.edit", url.Values{"sok": {"ok"}, "name": {"s3.uz"}, "owner": {"uxs7"}})
	e.agent.failNext = "web.remove:failed"
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs7"}}); errOf(d) == "" {
		t.Fatal("no error")
	}
	if e.agent.user("uxs7") == nil {
		t.Error("account removed while its site stayed")
	}
}

func TestAgentUnavailableIsAnInternalError(t *testing.T) {
	e := newWriteEnv(t)
	e.agent.failNext = "lock:unavailable"
	d := e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	if errOf(d) != "error/internal" {
		t.Errorf("got %s", errOf(d))
	}
	if a, _ := e.st.Account(context.Background(), "uxs1"); !a.Active {
		t.Error("recorded as suspended although the system was not changed")
	}
}

func TestLegacyPasswordRehash(t *testing.T) {
	fa := newFakeAgent()
	fa.users["uxs1"] = &fakeUser{password: "old", legacy: true}
	p := &AgentPasswords{Agent: fa}
	if !p.Verify(context.Background(), "uxs1", "old") {
		t.Fatal("verify")
	}
	if fa.callCount("set_password") != 0 {
		t.Fatal("re-hashed without Rehash")
	}
	p.Rehash = true
	p.Verify(context.Background(), "uxs1", "old")
	for i := 0; i < 200 && fa.callCount("set_password") == 0; i++ {
		waitABit()
	}
	if fa.callCount("set_password") != 1 {
		t.Fatal("legacy hash not re-hashed")
	}
}

func TestReadOnlyWithoutAgent(t *testing.T) {
	srv := newServer(t) // no agent
	d := call(t, srv, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	if errOf(d) != "error/agent" {
		t.Fatalf("got %s", errOf(d))
	}
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func waitABit() { time.Sleep(5 * time.Millisecond) }

func (f *fakeAgent) called(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.calls, call)
}

// ---- the file manager: an in-memory tree per account; downloads and uploads go
// through the real spool directory, as with the node's agent.

type fakeFile struct {
	dir  bool
	data []byte
	mode uint32
}

func (f *fakeAgent) tree(account string) map[string]*fakeFile {
	if f.files == nil {
		f.files = map[string]map[string]*fakeFile{}
	}
	if f.files[account] == nil {
		f.files[account] = map[string]*fakeFile{"/": {dir: true, mode: 0o705}}
	}
	return f.files[account]
}

func fileErr(op, code string) error { return &agent.Error{Op: op, Code: code, Message: code} }

func (f *fakeAgent) ListFiles(_ context.Context, account, path string) ([]agent.FileEntry, bool, error) {
	if err := f.note("file.list", account+" "+path); err != nil {
		return nil, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tree(account)
	if d := t[path]; d == nil || !d.dir {
		return nil, false, fileErr("file.list", "not_found")
	}
	var out []agent.FileEntry
	for p, e := range t {
		if p != "/" && filepath.Dir(p) == path {
			typ := "file"
			if e.dir {
				typ = "dir"
			}
			out = append(out, agent.FileEntry{Name: filepath.Base(p), Type: typ, Size: int64(len(e.data)), Mode: e.mode, MTime: 1797480000})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, false, nil
}

func (f *fakeAgent) MakeDir(_ context.Context, account, path string) error {
	if err := f.note("file.mkdir", account+" "+path); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tree(account)
	if t[path] != nil {
		return fileErr("file.mkdir", "exists")
	}
	if d := t[filepath.Dir(path)]; d == nil || !d.dir {
		return fileErr("file.mkdir", "not_found")
	}
	t[path] = &fakeFile{dir: true, mode: 0o755}
	return nil
}

func (f *fakeAgent) CreateFile(_ context.Context, account, path string) error {
	if err := f.note("file.touch", account+" "+path); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tree(account)
	if t[path] != nil {
		return fileErr("file.touch", "exists")
	}
	if d := t[filepath.Dir(path)]; d == nil || !d.dir {
		return fileErr("file.touch", "not_found")
	}
	t[path] = &fakeFile{mode: 0o644}
	return nil
}

func (f *fakeAgent) RenameFile(_ context.Context, account, from, to string) error {
	if err := f.note("file.rename", account+" "+from+" "+to); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tree(account)
	if t[from] == nil {
		return fileErr("file.rename", "not_found")
	}
	if t[to] != nil {
		return fileErr("file.rename", "exists")
	}
	t[to] = t[from]
	delete(t, from)
	return nil
}

func (f *fakeAgent) CopyFile(_ context.Context, account, from, to string) error {
	if err := f.note("file.copy", account+" "+from+" "+to); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.tree(account)
	if t[from] == nil {
		return fileErr("file.copy", "not_found")
	}
	if t[to] != nil {
		return fileErr("file.copy", "exists")
	}
	c := *t[from]
	t[to] = &c
	return nil
}

func (f *fakeAgent) Chmod(_ context.Context, account, path string, mode uint32) error {
	if err := f.note("file.chmod", account+" "+path); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.tree(account)[path]
	if e == nil {
		return fileErr("file.chmod", "not_found")
	}
	e.mode = mode
	return nil
}

func (f *fakeAgent) DeleteFiles(_ context.Context, account string, paths []string) (int, error) {
	if err := f.note("file.delete", account+" "+strings.Join(paths, ",")); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t, n := f.tree(account), 0
	for _, p := range paths {
		for q := range t {
			if q == p || strings.HasPrefix(q, p+"/") {
				delete(t, q)
				if q == p {
					n++
				}
			}
		}
	}
	return n, nil
}

func (f *fakeAgent) Zip(_ context.Context, account string, paths []string, to string) error {
	return f.note("file.zip", account+" "+to)
}

func (f *fakeAgent) Extract(_ context.Context, account, path, to string) error {
	return f.note("file.extract", account+" "+path+" "+to)
}

func (f *fakeAgent) Download(_ context.Context, account, path, spool string) (int64, error) {
	if err := f.note("file.download", account+" "+path); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	e := f.tree(account)[path]
	if e == nil {
		return 0, fileErr("file.download", "not_found")
	}
	if e.dir {
		return 0, fileErr("file.download", "invalid")
	}
	if err := os.WriteFile(filepath.Join(f.spool, spool), e.data, 0o600); err != nil {
		return 0, err
	}
	return int64(len(e.data)), nil
}

func (f *fakeAgent) Upload(_ context.Context, account, path, spool string) (int64, error) {
	if err := f.note("file.upload", account+" "+path); err != nil {
		return 0, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	src := filepath.Join(f.spool, spool)
	data, err := os.ReadFile(src)
	if err != nil {
		return 0, fileErr("file.upload", "not_found")
	}
	_ = os.Remove(src)
	t := f.tree(account)
	if e := t[path]; e != nil && e.dir {
		return 0, fileErr("file.upload", "invalid")
	}
	if d := t[filepath.Dir(path)]; d == nil || !d.dir {
		return 0, fileErr("file.upload", "not_found")
	}
	mode := uint32(0o644)
	if e := t[path]; e != nil {
		mode = e.mode
	}
	t[path] = &fakeFile{data: data, mode: mode}
	return int64(len(data)), nil
}

// Passwords the panel sets: at least MinPassword characters and never the name itself, for
// accounts, resellers, mailboxes, FTP and database users. Signing in is not held to it.
func TestWeakPasswordsAreRefused(t *testing.T) {
	e := newWriteEnv(t)
	u := "uxs1:uxs1 pw" // an older, shorter password still signs in
	e.call(t, u, "emaildomain.edit", url.Values{"sok": {"ok"}, "name": {"x.uz"}})
	for _, c := range []struct {
		who, fn string
		v       url.Values
	}{
		{admin(), "user.edit", url.Values{"sok": {"ok"}, "name": {"uxs9"}, "passwd": {"short"}, "preset": {"nano"}}},
		{admin(), "user.edit", url.Values{"sok": {"ok"}, "name": {"uxs9longer"}, "passwd": {"UXS9LONGER"}, "preset": {"nano"}}},
		{admin(), "user.edit", url.Values{"sok": {"ok"}, "elid": {"uxs1"}, "passwd": {"1234567"}}},
		{admin(), "reseller.edit", url.Values{"sok": {"ok"}, "name": {"res9"}, "passwd": {"x"}, "preset": {"rstart"}}},
		{u, "email.edit", url.Values{"sok": {"ok"}, "name": {"info"}, "domainname": {"x.uz"}, "passwd": {"123456"}}},
		{u, "email.edit", url.Values{"sok": {"ok"}, "name": {"postmaster"}, "domainname": {"x.uz"}, "passwd": {"postmaster"}}},
		{u, "ftp.user.edit", url.Values{"sok": {"ok"}, "name": {"deploy"}, "home": {"/"}, "passwd": {"qwerty"}}},
		{u, "ftp.user.edit", url.Values{"sok": {"ok"}, "name": {"deploy2"}, "home": {"/"}, "passwd": {"deploy2"}}},
		{u, "db.edit", url.Values{"sok": {"ok"}, "name": {"a"}, "username": {"a"}, "password": {"abc"}, "server": {"MySQL"}}},
	} {
		d := e.call(t, c.who, c.fn, c.v)
		if d.Error == nil || d.Error.Type != "value" || (d.Error.Object != "passwd" && d.Error.Object != "password") {
			t.Errorf("%s %v: %+v, want value/passwd", c.fn, c.v, d.Error)
		}
	}
	if d := e.call(t, u, "email.edit", url.Values{"sok": {"ok"}, "name": {"info"}, "domainname": {"x.uz"}, "passwd": {"Mail-pw-ok"}}); d.Error != nil {
		t.Fatalf("a good password: %+v", d.Error)
	}
}
