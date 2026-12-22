package importer

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func nodeSnapshot() *store.Snapshot {
	return &store.Snapshot{
		Mailboxes: []store.Mailbox{{Domain: "a.uz", Name: "info"}, {Domain: "a.uz", Name: "off"}},
		FTPUsers:  []store.FTPUser{{Name: "deploy", Account: "u1"}, {Name: "gone", Account: "u1"}},
		Databases: []store.Database{{Server: "MySQL", Name: "u1_wp", Account: "u1"},
			{Server: "MySQL", Name: "u2_shop", Account: "u2"}},
		DBUsers: []store.DBUser{{Server: "MySQL", Name: "u1_wp", Account: "u1"},
			{Server: "MySQL", Name: "u2_shop", Account: "u2"},
			{Server: "MySQL", Name: "bob"}, {Server: "MySQL", Name: "eve"}},
	}
}

// The files' layouts as recorded from the live panel (docs/ISPMGR-COMPAT.md).
func TestNodeHashes(t *testing.T) {
	sn := nodeSnapshot()
	dovecot := "# managed\nInfo@A.uz:{CRAM-MD5}cd3b:1001:1001::/var/www/u1/data/email/a.uz/info:::maildir:~/.maildir userdb_quota_rule=*:bytes=500M\n" +
		"other@b.uz:{CRAM-MD5}ff:1002:1002::/x:::\nbroken line\n"
	if n, err := ApplyDovecotHashes(sn, strings.NewReader(dovecot)); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if sn.Mailboxes[0].Hash != "{CRAM-MD5}cd3b" || sn.Mailboxes[1].Hash != "" {
		t.Errorf("%+v", sn.Mailboxes)
	}
	ftp := "deploy:$1$salt$hash:1001:1001::/var/www/u1/data/www:/bin/false\nx:*:1:1::/:/bin/false\n"
	if n, err := ApplyFTPHashes(sn, strings.NewReader(ftp)); err != nil || n != 1 {
		t.Fatalf("%d %v", n, err)
	}
	if sn.FTPUsers[0].Hash != "$1$salt$hash" || sn.FTPUsers[1].Hash != "" {
		t.Errorf("%+v", sn.FTPUsers)
	}
}

func TestMySQLGrants(t *testing.T) {
	sn := nodeSnapshot()
	grants := "u1\\_wp\tu1_wp\nu1\\_wp\tu1_wp\nu2\\_shop\tu1_wp\nu2\\_shop\tu2_shop\nmysql\troot\nnoline\n" +
		"u1\\_wp\tbob\nu1\\_wp\teve\nu2\\_shop\teve\n"
	if n, err := ApplyMySQLGrants(sn, strings.NewReader(grants)); err != nil || n != 3 {
		t.Fatalf("%d %v %v", n, err, sn.DBGrants)
	}
	// bob (no prefix, only u1's database) becomes u1's; eve (two accounts') stays unowned
	if sn.DBUsers[2].Account != "u1" || sn.DBUsers[3].Account != "" {
		t.Errorf("owners %+v", sn.DBUsers)
	}
	want := []store.DBGrant{{Server: "MySQL", DB: "u1_wp", User: "u1_wp"}, {Server: "MySQL", DB: "u2_shop", User: "u2_shop"},
		{Server: "MySQL", DB: "u1_wp", User: "bob"}}
	for i, g := range want {
		if sn.DBGrants[i] != g {
			t.Errorf("%v", sn.DBGrants)
		}
	}
}

func TestApplyCrontabs(t *testing.T) {
	sn := &store.Snapshot{Accounts: []store.Account{{Name: "u1", Level: 16}, {Name: "u2", Level: 16}, {Name: "u3", Level: 16},
		{Name: "root", Level: 30}, {Name: "res1", Level: 24}}}
	spool := fstest.MapFS{
		"res1": {Data: []byte("* * * * *\treseller\n")},
		"u1":   {Data: []byte("MAILTO=\"\"\n## weekly scan\n0 0 * * 1\tscan /var/www/u1\n#@daily\ttrue\n5/10 * * * *\tbad\n")},
		"u2":   {Data: []byte("")},
		"root": {Data: []byte("* * * * *\troot-only\n")}, // the system's, never read
	}
	jobs, skipped, err := ApplyCrontabs(sn, spool)
	if err != nil || jobs != 2 || skipped != 1 {
		t.Fatal(jobs, skipped, err)
	}
	want := []store.CronJob{
		{Account: "u1", Schedule: "0 0 * * 1", Command: "scan /var/www/u1", Description: "weekly scan", Active: true},
		{Account: "u1", Schedule: "@daily", Command: "true"},
	}
	if len(sn.CronJobs) != 2 || sn.CronJobs[0] != want[0] || sn.CronJobs[1] != want[1] {
		t.Fatalf("%+v", sn.CronJobs)
	}
	// the previous panel's switched-off jobs: the same format, every job off
	off := fstest.MapFS{"u2": {Data: []byte("MAILTO=\"\"\n## queue\n* * * * *\tqueue run\n")}, "root": {Data: []byte("* * * * *\tx\n")}}
	jobs, skipped, err = ApplyDisabledCrontabs(sn, off)
	if err != nil || jobs != 1 || skipped != 0 {
		t.Fatal(jobs, skipped, err)
	}
	if got := sn.CronJobs[2]; got != (store.CronJob{Account: "u2", Schedule: "* * * * *", Command: "queue run", Description: "queue"}) {
		t.Fatalf("%+v", got)
	}
}
