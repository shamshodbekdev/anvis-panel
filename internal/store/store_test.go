package store

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func sample() *Snapshot {
	return &Snapshot{
		Source:  "test",
		Presets: []Preset{{Name: "nano", Level: 16, Limits: Limits{"limit_quota": "1024", "limit_webdomains": "1"}}},
		Accounts: []Account{
			{Name: "uxs1", Level: 16, Preset: "nano", UID: 1001, Active: true, Home: "/var/www/uxs1",
				Limits: Limits{"limit_quota": "1024"}, QuotaUsedMB: 12.5, QuotaTotalMB: 1024},
			{Name: "uxs2", Level: 16, Owner: "res1", Active: false},
			{Name: "res1", Level: 24},
		},
		Sites: []Site{{Name: "a.uz", Account: "uxs1", PHP: true, PHPMode: "php_mode_lsapi", PHPVersion: "8.2",
			Secure: true, SSLCert: "a.uz_le1", RedirectHTTP: true, Active: true,
			Options: map[string]string{"srv_gzip": "on"}, Aliases: []string{"www.a.uz"}}},
		Certificates: []Certificate{{Account: "uxs1", Name: "a.uz_le1", Kind: "ssl_existing",
			Names: "a.uz www.a.uz", NotAfter: "2027-03-01", LetsEncrypt: true, LEState: "issued"}},
		MailDomains: []MailDomain{{Name: "a.uz", Account: "uxs1", Active: true}},
		Mailboxes: []Mailbox{{Domain: "a.uz", Name: "info", MaxSizeMB: 500, Active: true, Aliases: []string{"hi"},
			Hash: "{CRAM-MD5}ab", Keep: true}},
		Databases:  []Database{{"MySQL", "uxs1_wp", "uxs1"}},
		DBUsers:    []DBUser{{"MySQL", "uxs1_wp", "uxs1"}},
		DBGrants:   []DBGrant{{"MySQL", "uxs1_wp", "uxs1_wp"}},
		FTPUsers:   []FTPUser{{Name: "uxs1_ftp", Account: "uxs1", Home: "/var/www/uxs1/data", Active: true, Hash: "$1$x$y"}},
		DNSDomains: []DNSDomain{{"a.uz", "uxs1", "master"}},
	}
}

func TestMigrationsAreIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "anvis.db")
	for i := 0; i < 2; i++ {
		s, err := Open(context.Background(), path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		files, _ := fs.Glob(schemaFS, "schema/*.sql")
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil || n != len(files) {
			t.Fatalf("%d migrations recorded for %d files (%v)", n, len(files), err)
		}
		s.Close()
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	sn := sample()
	if err := s.ReplaceSnapshot(ctx, sn); err != nil {
		t.Fatal(err)
	}

	a, err := s.Account(ctx, "uxs1")
	if err != nil || !reflect.DeepEqual(a, sn.Accounts[0]) {
		t.Fatalf("account\n got %+v (%v)\nwant %+v", a, err, sn.Accounts[0])
	}
	if _, err := s.Account(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}
	owner := "res1"
	clients, _ := s.Accounts(ctx, AccountFilter{Owner: &owner})
	if len(clients) != 1 || clients[0].Name != "uxs2" || clients[0].Active {
		t.Fatalf("clients %+v", clients)
	}
	users, _ := s.Accounts(ctx, AccountFilter{MaxLevel: 24})
	if len(users) != 2 {
		t.Fatalf("users below reseller level: %d", len(users))
	}

	sites, err := s.Sites(ctx, "uxs1")
	if err != nil || len(sites) != 1 || !reflect.DeepEqual(sites[0], sn.Sites[0]) {
		t.Fatalf("sites\n got %+v (%v)\nwant %+v", sites, err, sn.Sites[0])
	}
	for _, name := range []string{"a.uz", "www.a.uz"} {
		if o, err := s.SiteOwner(ctx, name); o != "uxs1" || err != nil {
			t.Errorf("owner of %s = %q %v", name, o, err)
		}
	}
	if _, err := s.SiteOwner(ctx, "b.uz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("b.uz owner: %v", err)
	}

	certs, _ := s.Certificates(ctx, "uxs1")
	if !reflect.DeepEqual(certs, sn.Certificates) {
		t.Fatalf("certs %+v", certs)
	}
	boxes, _ := s.Mailboxes(ctx, "uxs1")
	if len(boxes) != 1 || boxes[0].Aliases[0] != "hi" || boxes[0].Forwards == nil {
		t.Fatalf("mailboxes %+v", boxes)
	}
	dbs, _ := s.Databases(ctx, "uxs1")
	dus, _ := s.DBUsers(ctx, "uxs1")
	ftp, _ := s.FTPUsers(ctx, "uxs1")
	dns, _ := s.DNSDomains(ctx, "uxs1")
	md, _ := s.MailDomains(ctx, "uxs1")
	if len(dbs) != 1 || len(dus) != 1 || len(ftp) != 1 || len(dns) != 1 || len(md) != 1 {
		t.Fatalf("dbs %v dbusers %v ftp %v dns %v mail %v", dbs, dus, ftp, dns, md)
	}
	// the kept hashes and grants (the agent rewrites the node's files from them)
	if boxes[0].Hash != "{CRAM-MD5}ab" || !boxes[0].Keep || ftp[0].Hash != "$1$x$y" {
		t.Fatalf("hashes: %+v %+v", boxes[0], ftp[0])
	}
	if g, _ := s.DBGrants(ctx, "MySQL", "uxs1"); len(g["uxs1_wp"]) != 1 {
		t.Fatalf("grants %v", g)
	}
	if p, err := s.Preset(ctx, "nano"); err != nil || p.Limits["limit_quota"] != "1024" {
		t.Fatalf("preset %+v %v", p, err)
	}
	if s.Meta(ctx, "imported_from") != "test" || s.Meta(ctx, "imported_at") == "" {
		t.Fatal("import metadata missing")
	}
}

func TestReplaceSnapshotReplaces(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.ReplaceSnapshot(ctx, sample())
	next := &Snapshot{Source: "test2", Accounts: []Account{{Name: "uxs9", Level: 16, Active: true}}}
	if err := s.ReplaceSnapshot(ctx, next); err != nil {
		t.Fatal(err)
	}
	all, _ := s.Accounts(ctx, AccountFilter{})
	if len(all) != 1 || all[0].Name != "uxs9" {
		t.Fatalf("old state survived: %+v", all)
	}
	if sites, _ := s.Sites(ctx, ""); len(sites) != 0 {
		t.Fatalf("old sites survived: %+v", sites)
	}
}

func TestFailedSnapshotLeavesOldState(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	_ = s.ReplaceSnapshot(ctx, sample())
	bad := sample()
	bad.Accounts = append(bad.Accounts, bad.Accounts[0]) // duplicate primary key
	if err := s.ReplaceSnapshot(ctx, bad); err == nil {
		t.Fatal("duplicate account accepted")
	}
	if all, _ := s.Accounts(ctx, AccountFilter{}); len(all) != 3 {
		t.Fatalf("a failed import changed the state: %d accounts", len(all))
	}
}

func TestStaffPasswords(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	if err := s.SetStaff(ctx, "billing", 30, "short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := s.SetStaff(ctx, "billing", 30, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	st, err := s.AuthenticateStaff(ctx, "billing", "correct horse battery")
	if err != nil || st.Level != 30 {
		t.Fatalf("%+v %v", st, err)
	}
	for _, c := range [][2]string{{"billing", "wrong password!!"}, {"ghost", "correct horse battery"}, {"billing", ""}} {
		if _, err := s.AuthenticateStaff(ctx, c[0], c[1]); !errors.Is(err, ErrBadCredentials) {
			t.Errorf("%v: %v", c, err)
		}
	}
	var hash string
	_ = s.db.QueryRow(`SELECT password_hash FROM staff`).Scan(&hash)
	if !strings.HasPrefix(hash, "$argon2id$v=19$") || strings.Contains(hash, "horse") {
		t.Fatalf("stored hash %q", hash)
	}
	if err := s.DeleteStaff(ctx, "billing"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteStaff(ctx, "billing"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}

func TestVerifyPasswordRejectsTamperedHashes(t *testing.T) {
	good, _ := HashPassword("x")
	for _, h := range []string{
		"", "plain", "$argon2i$v=19$m=65536,t=3,p=2$c2FsdA$a2V5",
		"$argon2id$v=19$m=99999999,t=3,p=2$c2FsdHNhbHQ$a2V5a2V5", // memory bomb
		"$argon2id$v=19$m=65536,t=99,p=2$c2FsdHNhbHQ$a2V5a2V5",
		strings.Replace(good, "v=19", "v=16", 1),
	} {
		if VerifyPassword(h, "x") {
			t.Errorf("accepted %q", h)
		}
	}
	if !VerifyPassword(good, "x") || VerifyPassword(good, "y") {
		t.Fatal("verify broken")
	}
}
