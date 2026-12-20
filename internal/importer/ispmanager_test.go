package importer

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// fixtureDB: the miniature of the old panel's database in testdata/ispmgr.sql.
func fixtureDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "isp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	fixture, err := os.ReadFile("testdata/ispmgr.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(fixture)); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestFromISPmanager(t *testing.T) {
	quotas := map[int]Quota{2001: {UsedKB: 51200, HardKB: 1048576}}
	sn, err := FromISPmanager(context.Background(), fixtureDB(t), quotas)
	if err != nil {
		t.Fatal(err)
	}
	c := sn.Counts()
	want := map[string]int{"presets": 2, "accounts": 4, "sites": 2, "certificates": 3, "mail_domains": 1,
		"mailboxes": 1, "databases": 2, "db_users": 3, "ftp_users": 1, "dns_domains": 1}
	for k, v := range want {
		if c[k] != v {
			t.Errorf("%s: %d, want %d", k, c[k], v)
		}
	}

	acc := map[string]store.Account{}
	for _, a := range sn.Accounts {
		acc[a.Name] = a
	}
	a := acc["uxsaaa1"]
	if !a.Active || a.Level != 16 || a.Preset != "nano" || a.UID != 2001 || a.Fullname != "Ali" {
		t.Errorf("uxsaaa1 %+v", a)
	}
	if a.QuotaUsedMB != 50 || a.QuotaTotalMB != 1024 {
		t.Errorf("quota %v / %v", a.QuotaUsedMB, a.QuotaTotalMB)
	}
	if a.Limits["limit_cl_cpu"] != "50" || a.Limits["letsencrypt_logs_view"] != "" {
		t.Errorf("limits %v (only limit_* belong there)", a.Limits)
	}
	// suspended stays suspended; owner resolved from id; no quota measured -> preset size
	if b := acc["uxsaaa"]; b.Active || b.Owner != "res1" || b.Comment != "expired" || b.QuotaTotalMB != 0 {
		t.Errorf("uxsaaa %+v", b)
	}

	sites := map[string]store.Site{}
	for _, s := range sn.Sites {
		sites[s.Name] = s
	}
	s := sites["a.uz"]
	if s.Account != "uxsaaa1" || !s.PHP || s.PHPVersion != "8.2" || !s.Secure || !s.RedirectHTTP ||
		s.SSLCert != "a.uz_le1" || s.IPAddr != "203.0.113.7" || strings.Join(s.Aliases, ",") != "shop.a.uz,www.a.uz" ||
		s.Options["srv_gzip"] != "on" || s.Options["gzip_level"] != "5" {
		t.Errorf("a.uz %+v", s)
	}
	if b := sites["b.uz"]; b.Active || b.PHP || b.Options["suspend_by_admin"] != "on" || b.Options["python"] != "on" {
		t.Errorf("b.uz %+v", b)
	}

	certs := map[string]store.Certificate{}
	for _, c := range sn.Certificates {
		certs[c.Name] = c
	}
	if c := certs["a.uz_le1"]; c.Kind != "ssl_existing" || c.LEState != "issued" || c.NotAfter != "2027-03-01" || c.Account != "uxsaaa1" {
		t.Errorf("issued cert %+v", c)
	}
	if c := certs["b.uz_le1"]; c.Kind != "ssl_selfsigned" || c.LEState != "failed" {
		t.Errorf("failed cert %+v", c)
	}
	if c := certs["a.uz"]; c.Kind != "ssl_selfsigned" || c.LetsEncrypt || c.LEState != "" {
		t.Errorf("self-signed cert %+v", c)
	}

	mb := sn.Mailboxes[0]
	if mb.Domain != "a.uz" || mb.MaxSizeMB != 1024 || mb.UsedMB != 3 || mb.Aliases[0] != "hello" || mb.Forwards[0] != "boss@example.com" {
		t.Errorf("mailbox %+v", mb)
	}
	owners := map[string]string{}
	for _, u := range sn.DBUsers {
		owners[u.Name] = u.Account
	}
	// longest prefix wins: uxsaaa_admin belongs to uxsaaa, not uxsaaa1
	if owners["uxsaaa1_wp"] != "uxsaaa1" || owners["uxsaaa_admin"] != "uxsaaa" || owners["stray"] != "" {
		t.Errorf("db user owners %v", owners)
	}
	if sn.Databases[1].Server != "PostgreSQL" || sn.Databases[1].Account != "uxsaaa" {
		t.Errorf("databases %+v", sn.Databases)
	}
}

// Nothing secret may reach the snapshot.
func TestNoSecretsImported(t *testing.T) {
	sn, err := FromISPmanager(context.Background(), fixtureDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	dump := strings.ToLower(strings.Join(func() []string {
		var out []string
		for _, a := range sn.Accounts {
			out = append(out, a.Comment, a.Fullname, a.Home)
			for k, v := range a.Limits {
				out = append(out, k, v)
			}
		}
		for _, m := range sn.Mailboxes {
			out = append(out, m.Note)
		}
		return out
	}(), " "))
	for _, secret := range []string{"$1$", "encrypted-blob", "server-secret", "hash"} {
		if strings.Contains(dump, secret) {
			t.Errorf("secret %q reached the snapshot", secret)
		}
	}
}

func TestSnapshotLoadsIntoStore(t *testing.T) {
	ctx := context.Background()
	sn, err := FromISPmanager(ctx, fixtureDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.ReplaceSnapshot(ctx, sn); err != nil {
		t.Fatal(err)
	}
	if o, _ := st.SiteOwner(ctx, "shop.a.uz"); o != "uxsaaa1" {
		t.Fatalf("alias owner %q", o)
	}
}

func TestQueryErrorStopsImport(t *testing.T) {
	db := fixtureDB(t)
	if _, err := db.Exec(`DROP TABLE email`); err != nil {
		t.Fatal(err)
	}
	if _, err := FromISPmanager(context.Background(), db, nil); err == nil || !strings.Contains(err.Error(), "read email") {
		t.Fatalf("err = %v", err)
	}
}

func TestReadISPConfig(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "ispmgr.conf.d"), 0o700)
	os.WriteFile(filepath.Join(dir, "ispmgr.conf"), []byte("Option Foo\nDBName old\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "ispmgr.conf.d", "db.conf"),
		[]byte("DBHost localhost\nDBUser ispmgr\nDBPassword p@ss word:x\nDBName ispmgr\n"), 0o600)
	c, err := ReadISPConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "localhost" || c.User != "ispmgr" || c.Password != "p@ss word:x" || c.Name != "ispmgr" {
		t.Fatalf("%+v", c)
	}
	if dsn := c.DSN("/var/lib/mysql/mysql.sock"); !strings.Contains(dsn, "@unix(/var/lib/mysql/mysql.sock)/ispmgr?") {
		t.Fatalf("dsn %s", dsn)
	}
	if _, err := ReadISPConfig(t.TempDir()); err == nil {
		t.Fatal("empty config accepted")
	}
}

func TestParseXFSReport(t *testing.T) {
	q, err := ParseXFSReport("#0 0 0 0 00 [--------]\n#2001 51200 0 1048576 00 [--------]\n\n")
	if err != nil || q[2001] != (Quota{51200, 1048576}) || len(q) != 2 {
		t.Fatalf("%v %v", q, err)
	}
	if _, err := ParseXFSReport("#abc 1 2 3 00"); err == nil {
		t.Fatal("garbage accepted")
	}
}

// The previous panel's Python and Node.js sites become apps of their accounts.
func TestPythonAndNodeSitesBecomeApps(t *testing.T) {
	sn, err := FromISPmanager(context.Background(), fixtureDB(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sn.Apps) != 2 {
		t.Fatalf("%+v", sn.Apps)
	}
	py, node := sn.Apps[0], sn.Apps[1]
	want := store.App{Account: "uxsaaa", Name: "b-uz", Runtime: "python", Version: "3.12",
		Command: "anvis-python server.py --workers 2", Dir: "data/www/b.uz", Domain: "b.uz", Socket: true, Active: false}
	if py != want {
		t.Errorf("python\n got %+v\nwant %+v", py, want)
	}
	want = store.App{Account: "uxsaaa1", Name: "a-uz", Runtime: "node", Version: "20",
		Command: `sh -c 'npm run build && exec npm start'`, Dir: "data/www/a.uz", Domain: "a.uz", Socket: true, Active: true,
		Env: "API_URL=https://a.uz/api\nNODE_ENV=production"}
	if node != want {
		t.Errorf("node\n got %+v\nwant %+v", node, want)
	} // stored with the snapshot, and replaced by the next one
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for range 2 {
		if err := st.ReplaceSnapshot(ctx, sn); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Apps(ctx, "uxsaaa")
	if err != nil || len(got) != 1 || got[0].Command != py.Command || got[0].Domain != "b.uz" {
		t.Fatal(got, err)
	}
}

// An older panel has no python and nodejs tables: no apps, no error.
func TestNoAppTablesNoApps(t *testing.T) {
	db := fixtureDB(t)
	for _, q := range []string{"DROP TABLE python", "DROP TABLE nodejs"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	sn, err := FromISPmanager(context.Background(), db, nil)
	if err != nil || len(sn.Apps) != 0 {
		t.Fatal(err, sn.Apps)
	}
}

func TestAppNames(t *testing.T) {
	taken := map[string]bool{}
	for site, want := range map[string]string{"Shop.Example.uz": "shop-example-uz", "xn--80a.uz": "xn--80a-uz",
		"a-very-long-site-name-that-goes-on-and-on.example.uz": "a-very-long-site-name-that-goes-on-a"} {
		if got := appName(site, taken); got != want {
			t.Errorf("%s: %s, want %s", site, got, want)
		}
	}
	if got := appName("shop.example.uz", taken); got != "shop-example-uz-2" {
		t.Error(got)
	}
	for _, c := range [][2]string{{"/var/www/u1", "/var/www/u1/data/www/a"}, {"/var/www/u1", "/var/www/u1"}, {"/var/www/u1", "/etc"}, {"", "/x"}} {
		got := relDir(c[0], c[1])
		if (c[1] == "/var/www/u1/data/www/a") != (got == "data/www/a") || (got != "" && got != "data/www/a") {
			t.Errorf("%v: %q", c, got)
		}
	}
	if envLines("A=1\nbad line\n1X=2\nB=x=y") != "A=1\nB=x=y" {
		t.Error(envLines("A=1\nbad line\n1X=2\nB=x=y"))
	}
}
