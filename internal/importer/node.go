package importer

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/crontab"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// The old panel keeps mailbox and FTP passwords encrypted with its own key, so they
// cannot be carried over; the mail and FTP servers' own files hold the hashes they
// check, and those are what the agent writes back.

// ApplyDovecotHashes takes each mailbox's hash from /etc/dovecot/dovecot.passwd
// ("addr:{SCHEME}hash:uid:gid::home:::…"). A suspended mailbox has no line there: it
// keeps no hash and needs a new password to be used again.
func ApplyDovecotHashes(sn *store.Snapshot, r io.Reader) (int, error) {
	hashes, err := colonFile(r, func(f []string) (string, string, bool) {
		if len(f) < 2 || !strings.HasPrefix(f[1], "{") {
			return "", "", false
		}
		return strings.ToLower(f[0]), f[1], true
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for i, b := range sn.Mailboxes {
		if h, ok := hashes[strings.ToLower(b.Name+"@"+b.Domain)]; ok {
			sn.Mailboxes[i].Hash = h
			n++
		}
	}
	return n, nil
}

// ApplyFTPHashes takes each FTP user's crypt(3) hash from /etc/proftpd.passwd
// ("name:$1$…:uid:gid::home:shell").
func ApplyFTPHashes(sn *store.Snapshot, r io.Reader) (int, error) {
	hashes, err := colonFile(r, func(f []string) (string, string, bool) {
		if len(f) < 2 || !strings.HasPrefix(f[1], "$") {
			return "", "", false
		}
		return f[0], f[1], true
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for i, u := range sn.FTPUsers {
		if h, ok := hashes[u.Name]; ok {
			sn.FTPUsers[i].Hash = h
			n++
		}
	}
	return n, nil
}

func colonFile(r io.Reader, pick func([]string) (string, string, bool)) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := pick(strings.Split(line, ":")); ok {
			out[k] = v
		}
	}
	return out, sc.Err()
}

// ApplyMySQLGrants records which user may use which database from the server's own
// grant table, as `mysql -N -B -r -e "SELECT Db, User FROM mysql.db"` prints it (raw:
// -B alone doubles backslashes; names keep MySQL's \_ and \% escapes). Only databases
// and users of the snapshot count, so grants made outside the panel stay out, and a
// user never gets another account's database.
//
// A user the previous panel named without an account's prefix has no owner yet: it
// becomes the account's whose databases hold all its grants (the node agent's rule for
// such users), and stays unowned if any grant is elsewhere.
func ApplyMySQLGrants(sn *store.Snapshot, r io.Reader) (int, error) {
	dbs := map[string]store.Database{}
	for _, d := range sn.Databases {
		dbs[d.Name] = d
	}
	userIdx := map[string]int{}
	for i, u := range sn.DBUsers {
		userIdx[u.Name] = i
	}
	type row struct{ db, user string }
	var rows []row
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		db, user, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			continue
		}
		rows = append(rows, row{strings.NewReplacer(`\_`, "_", `\%`, "%").Replace(db), user})
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}
	// owners for the panel's users that have none
	owners := map[string]string{} // user -> account, "" once it is not one account's
	for _, x := range rows {
		i, known := userIdx[x.user]
		if !known || sn.DBUsers[i].Account != "" {
			continue
		}
		acct := dbs[x.db].Account // "" for a database outside the panel
		if prev, seen := owners[x.user]; seen && prev != acct {
			acct = ""
		}
		owners[x.user] = acct
	}
	for u, a := range owners {
		if a != "" {
			sn.DBUsers[userIdx[u]].Account = a
		}
	}
	seen := map[store.DBGrant]bool{}
	for _, x := range rows {
		d, known := dbs[x.db]
		i, isUser := userIdx[x.user]
		if !known || !isUser || sn.DBUsers[i].Account == "" || sn.DBUsers[i].Account != d.Account {
			continue
		}
		g := store.DBGrant{Server: d.Server, DB: x.db, User: x.user}
		if !seen[g] {
			seen[g] = true
			sn.DBGrants = append(sn.DBGrants, g)
		}
	}
	return len(sn.DBGrants), nil
}

// ApplyCrontabs takes each hosting account's jobs from its crontab in cronie's spool
// (/var/spool/cron/<account>). Only user-level accounts are read: root's and the
// panel's own jobs are the system's, not an account's. It returns how many jobs it
// took and how many lines it skipped because the node would refuse them.
func ApplyCrontabs(sn *store.Snapshot, spool fs.FS) (jobs, skipped int, err error) {
	return applyCrontabs(sn, spool, true)
}

// ApplyDisabledCrontabs takes the jobs the previous panel switched off: it moves them out of
// the account's crontab into a file of the same name and format of its own
// (/usr/local/mgr5/var/disabledcron/<account>). They are imported switched off.
func ApplyDisabledCrontabs(sn *store.Snapshot, dir fs.FS) (jobs, skipped int, err error) {
	return applyCrontabs(sn, dir, false)
}

func applyCrontabs(sn *store.Snapshot, spool fs.FS, active bool) (jobs, skipped int, err error) {
	for _, a := range sn.Accounts {
		if a.Level != ispmgr.LevelUser {
			continue
		}
		f, err := spool.Open(a.Name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return jobs, skipped, err
		}
		list, bad, err := crontab.Parse(f)
		f.Close()
		if err != nil {
			return jobs, skipped, fmt.Errorf("%s: %w", a.Name, err)
		}
		for _, j := range list {
			sn.CronJobs = append(sn.CronJobs, store.CronJob{Account: a.Name, Schedule: j.Schedule,
				Command: j.Command, Description: j.Description, Active: j.Active && active})
		}
		jobs += len(list)
		skipped += bad
	}
	return jobs, skipped, nil
}
