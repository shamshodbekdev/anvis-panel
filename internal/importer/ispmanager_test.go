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

// A miniature of the old panel's schema (the columns the importer reads) with made-up data.
const fixture = `
CREATE TABLE preset (id INTEGER, name TEXT, users INTEGER, level INTEGER, backup TEXT, comment TEXT);
CREATE TABLE preset_props (preset INTEGER, name TEXT, value TEXT);
CREATE TABLE users (id INTEGER, name TEXT, active TEXT, passwd TEXT, safepasswd TEXT, level INTEGER, home TEXT,
  fullname TEXT, uid INTEGER, gid INTEGER, shell TEXT, users INTEGER, preset TEXT, create_time TEXT, comment TEXT);
CREATE TABLE userprops (users INTEGER, name TEXT, value TEXT);
CREATE TABLE webdomain (id INTEGER, name TEXT, name_idn TEXT, users INTEGER, docroot TEXT, email TEXT, php TEXT,
  php_mode TEXT, php_cgi_version TEXT, secure TEXT, ssl_cert TEXT, redirect_http TEXT, active TEXT,
  charset TEXT, dirindex TEXT, ssl_port INTEGER, autosubdomain TEXT, cgi TEXT, cgi_ext TEXT, suspend_by_admin TEXT,
  log_access TEXT, log_error TEXT, rotation_period TEXT, rotation_size INTEGER, rotation_count INTEGER, analyzer TEXT,
  hsts TEXT, ssi TEXT, srv_gzip TEXT, gzip_level INTEGER, srv_cache TEXT, expire_period INTEGER, expire_times TEXT,
  ddosshield TEXT, nginx_limitrequest INTEGER, nginx_burstrequest INTEGER, redirect_www TEXT, public_docroot TEXT,
  basedir TEXT, nginx_static_ext TEXT, semantic_url TEXT, python TEXT, nodejs TEXT);
CREATE TABLE webdomain_alias (id INTEGER, name TEXT, name_idn TEXT, webdomain INTEGER);
CREATE TABLE ipaddr (id INTEGER, name TEXT);
CREATE TABLE webdomain_ipaddr (id INTEGER, value TEXT, webdomain INTEGER, ipaddr INTEGER);
CREATE TABLE sslcert (id INTEGER, elid TEXT, name TEXT, users INTEGER, valid_after TEXT, type INTEGER, info TEXT, letsencrypt INTEGER);
CREATE TABLE letsencrypt_ssl (id INTEGER, processing TEXT, verified TEXT, failed TEXT, has_error TEXT);
CREATE TABLE emaildomain (id INTEGER, name TEXT, users INTEGER, active TEXT);
CREATE TABLE email (id INTEGER, name TEXT, domain INTEGER, password TEXT, maxsize INTEGER, used INTEGER, active TEXT, note TEXT, dontsave TEXT);
CREATE TABLE email_alias (id INTEGER, name TEXT, email INTEGER);
CREATE TABLE email_forward (id INTEGER, name TEXT, email INTEGER);
CREATE TABLE db_server (id INTEGER, name TEXT, password TEXT);
CREATE TABLE db_assign (id INTEGER, name TEXT, users INTEGER, db_server INTEGER);
CREATE TABLE db_users_password (id INTEGER, name TEXT, password TEXT, db_server INTEGER);
CREATE TABLE ftp_users (id INTEGER, name TEXT, users INTEGER, home TEXT, active TEXT, password TEXT);
CREATE TABLE domain (id INTEGER, name TEXT, users INTEGER, dtype TEXT);

INSERT INTO preset VALUES (1, 'nano', NULL, 16, NULL, ''), (2, 'reseller-s', NULL, 24, NULL, 'resellers');
INSERT INTO preset_props VALUES (1, 'limit_quota', '1024'), (1, 'limit_webdomains', '1'), (2, 'limit_quota', '10240');
INSERT INTO users VALUES
  (1, 'root', 'on', NULL, NULL, 30, '/root', '', 0, 0, '/bin/bash', NULL, NULL, '', ''),
  (2, 'uxsaaa1', 'on', NULL, '$1$secret$hash', 16, '/var/www/uxsaaa1', 'Ali', 2001, 2001, '/bin/bash', NULL, 'nano', '2026-12-01 10:00', ''),
  (3, 'uxsaaa', 'off', NULL, '$1$x$y', 16, '/var/www/uxsaaa', '', 2002, 2002, '/bin/bash', 4, 'nano', '', 'expired'),
  (4, 'res1', 'on', NULL, NULL, 24, '', '', 0, 0, '', NULL, 'reseller-s', '', '');
INSERT INTO userprops VALUES (2, 'limit_quota', '1024'), (2, 'limit_cl_cpu', '50'), (2, 'letsencrypt_logs_view', 'on');
INSERT INTO webdomain (id, name, name_idn, users, docroot, email, php, php_mode, php_cgi_version, secure, ssl_cert,
  redirect_http, active, srv_gzip, gzip_level, suspend_by_admin, python, nodejs) VALUES
  (10, 'a.uz', 'a.uz', 2, '/var/www/uxsaaa1/data/www/a.uz', 'x@a.uz', 'on', 'php_mode_lsapi', '8.2', 'on', 'a.uz_le1', 'on', 'on', 'on', 5, NULL, 'off', 'off'),
  (11, 'b.uz', 'b.uz', 3, '/var/www/uxsaaa/data/www/b.uz', '', 'off', NULL, NULL, 'off', NULL, 'off', 'off', NULL, NULL, 'on', 'on', 'off');
INSERT INTO webdomain_alias VALUES (1, 'www.a.uz', 'www.a.uz', 10), (2, 'shop.a.uz', 'shop.a.uz', 10);
INSERT INTO ipaddr VALUES (1, '203.0.113.7');
INSERT INTO webdomain_ipaddr VALUES (1, NULL, 10, 1);
INSERT INTO letsencrypt_ssl VALUES (5, 'off', 'on', 'off', 'off'), (6, 'off', 'off', 'on', 'on');
INSERT INTO sslcert VALUES
  (1, NULL, 'a.uz_le1', 2, '2027-03-01', 0, 'a.uz www.a.uz', 5),
  (2, NULL, 'b.uz_le1', 3, '2026-12-01', 1, 'b.uz', 6),
  (3, NULL, 'a.uz', 2, '2036-01-01', 1, 'a.uz', NULL);
INSERT INTO emaildomain VALUES (20, 'a.uz', 2, 'on');
INSERT INTO email VALUES (30, 'info', 20, 'ENCRYPTED-BLOB', 1024, 3, 'on', 'main', 'on');
INSERT INTO email_alias VALUES (1, 'hello', 30);
INSERT INTO email_forward VALUES (1, 'boss@example.com', 30);
INSERT INTO db_server VALUES (1, 'MySQL', 'SERVER-SECRET'), (2, 'PostgreSQL', 'X');
INSERT INTO db_assign VALUES (1, 'uxsaaa1_wp', 2, 1), (2, 'uxsaaa_shop', 3, 2);
INSERT INTO db_users_password VALUES (1, 'uxsaaa1_wp', 'ENC', 1), (2, 'uxsaaa_admin', 'ENC', 1), (3, 'stray', 'ENC', 1);
INSERT INTO ftp_users VALUES (1, 'uxsaaa1_ftp', 2, '/var/www/uxsaaa1/data', 'on', 'HASH');
INSERT INTO domain VALUES (1, 'a.uz', 2, 'master');
`

func fixtureDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "isp.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(fixture); err != nil {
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
