package importer

import (
	"bufio"
	"io"
	"strings"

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
// grant table, as `mysql -N -B -e "SELECT Db, User FROM mysql.db"` prints it (names
// with MySQL's \_ and \% escapes). Only databases and users of the snapshot count, so
// grants made outside the panel stay out.
func ApplyMySQLGrants(sn *store.Snapshot, r io.Reader) (int, error) {
	dbs := map[string]string{} // name -> server
	for _, d := range sn.Databases {
		dbs[d.Name] = d.Server
	}
	users := map[string]string{} // name -> account
	for _, u := range sn.DBUsers {
		users[u.Name] = u.Account
	}
	owner := map[string]string{}
	for _, d := range sn.Databases {
		owner[d.Name] = d.Account
	}
	seen := map[store.DBGrant]bool{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		db, user, ok := strings.Cut(sc.Text(), "\t")
		if !ok {
			continue
		}
		db = strings.NewReplacer(`\_`, "_", `\%`, "%").Replace(db)
		server, known := dbs[db]
		// one account's user never gets another account's database
		if !known || users[user] == "" || users[user] != owner[db] {
			continue
		}
		g := store.DBGrant{Server: server, DB: db, User: user}
		if !seen[g] {
			seen[g] = true
			sn.DBGrants = append(sn.DBGrants, g)
		}
	}
	return len(sn.DBGrants), sc.Err()
}
