// Package importer reads the hosting state of the panel AnvisPanel replaces and turns it
// into a store.Snapshot. It only reads: the source panel and the system stay untouched.
//
// Secrets are not imported. Panel logins are verified against the system's own password
// database, mail and database passwords against their daemons' own hashes; the encrypted
// copies the old panel keeps are left where they are.
package importer

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// ISPConfig is the old panel's database connection.
type ISPConfig struct {
	Host, User, Password, Name string
}

// ReadISPConfig reads DBHost/DBUser/DBPassword/DBName from ispmgr.conf and
// ispmgr.conf.d/* in dir (later files win, as in the panel itself).
func ReadISPConfig(dir string) (ISPConfig, error) {
	files := []string{filepath.Join(dir, "ispmgr.conf")}
	extra, _ := filepath.Glob(filepath.Join(dir, "ispmgr.conf.d", "*"))
	sort.Strings(extra)
	files = append(files, extra...)

	var c ISPConfig
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			key, val, ok := strings.Cut(strings.TrimSpace(sc.Text()), " ")
			if !ok {
				continue
			}
			val = strings.TrimSpace(val)
			switch key {
			case "DBHost":
				c.Host = val
			case "DBUser":
				c.User = val
			case "DBPassword":
				c.Password = val
			case "DBName":
				c.Name = val
			}
		}
		fh.Close()
	}
	if c.User == "" || c.Name == "" {
		return c, fmt.Errorf("no DBUser/DBName in %s", dir)
	}
	if c.Host == "" {
		c.Host = "localhost"
	}
	return c, nil
}

// DSN is the go-sql-driver/mysql connection string; a local host uses the socket.
func (c ISPConfig) DSN(socket string) string {
	addr := "tcp(" + c.Host + ":3306)"
	if (c.Host == "localhost" || c.Host == "127.0.0.1") && socket != "" {
		addr = "unix(" + socket + ")"
	}
	return fmt.Sprintf("%s:%s@%s/%s?readTimeout=30s&timeout=5s", c.User, c.Password, addr, c.Name)
}

// Quota is an account's disk usage and hard limit, in KiB.
type Quota struct{ UsedKB, HardKB int64 }

func on(s string) bool { return s == "on" }

// siteOptions are web-domain columns kept verbatim in Site.Options.
var siteOptions = []string{
	"charset", "dirindex", "ssl_port", "autosubdomain", "cgi", "cgi_ext", "suspend_by_admin",
	"log_access", "log_error", "rotation_period", "rotation_size", "rotation_count", "analyzer",
	"hsts", "ssi", "srv_gzip", "gzip_level", "srv_cache", "expire_period", "expire_times",
	"ddosshield", "nginx_limitrequest", "nginx_burstrequest", "redirect_www", "public_docroot",
	"basedir", "nginx_static_ext", "semantic_url", "python", "nodejs",
}

// FromISPmanager reads the old panel's database (and the quotas measured on the system).
func FromISPmanager(ctx context.Context, db *sql.DB, quotas map[int]Quota) (*store.Snapshot, error) {
	r := &reader{ctx: ctx, db: db}
	sn := &store.Snapshot{Source: "ispmanager"}

	// presets
	presetIDs := map[string]string{}
	r.each(`SELECT id, name, COALESCE(level, 16), COALESCE(comment, '') FROM preset`, func(c []string) {
		presetIDs[c[0]] = c[1]
		sn.Presets = append(sn.Presets, store.Preset{Name: c[1], Level: atoi(c[2]), Comment: c[3], Limits: store.Limits{}})
	})
	presetIdx := map[string]int{}
	for i, p := range sn.Presets {
		presetIdx[p.Name] = i
	}
	r.each(`SELECT preset, name, COALESCE(value, '') FROM preset_props`, func(c []string) {
		if i, ok := presetIdx[presetIDs[c[0]]]; ok {
			sn.Presets[i].Limits[c[1]] = c[2]
		}
	})

	// accounts
	userNames := map[string]string{} // id -> name
	type acc struct {
		id, ownerID string
		a           store.Account
	}
	var accs []acc
	r.each(`SELECT id, name, COALESCE(active, 'on'), COALESCE(level, 16), COALESCE(home, ''),
		COALESCE(fullname, ''), COALESCE(uid, 0), COALESCE(gid, 0), COALESCE(shell, ''),
		COALESCE(users, ''), COALESCE(preset, ''), COALESCE(create_time, ''), COALESCE(comment, '')
		FROM users`, func(c []string) {
		userNames[c[0]] = c[1]
		accs = append(accs, acc{id: c[0], ownerID: c[9], a: store.Account{
			Name: c[1], Active: on(c[2]), Level: atoi(c[3]), Home: c[4], Fullname: c[5],
			UID: atoi(c[6]), GID: atoi(c[7]), Shell: c[8], Preset: c[10], CreatedAt: c[11],
			Comment: c[12], Limits: store.Limits{},
		}})
	})
	accIdx := map[string]int{}
	for i, x := range accs {
		accIdx[x.id] = i
	}
	r.each(`SELECT users, name, COALESCE(value, '') FROM userprops WHERE name LIKE 'limit!_%' ESCAPE '!'`,
		func(c []string) {
			if i, ok := accIdx[c[0]]; ok {
				accs[i].a.Limits[c[1]] = c[2]
			}
		})
	for _, x := range accs {
		a := x.a
		a.Owner = userNames[x.ownerID]
		// the plan's size is the account's limit_quota (what the panel reports as
		// quota_total); the file-system hard limit only when the plan has none
		a.QuotaTotalMB = float64(atoi(a.Limits["limit_quota"]))
		if q, ok := quotas[a.UID]; ok && a.UID > 0 {
			a.QuotaUsedMB = float64(q.UsedKB) / 1024
			if a.QuotaTotalMB == 0 && q.HardKB > 0 {
				a.QuotaTotalMB = float64(q.HardKB) / 1024
			}
		}
		sn.Accounts = append(sn.Accounts, a)
	}

	// sites
	siteNames := map[string]string{} // id -> name
	siteIdx := map[string]int{}
	cols := "id, name, COALESCE(name_idn, ''), users, COALESCE(docroot, ''), COALESCE(email, ''), " +
		"COALESCE(php, 'off'), COALESCE(php_mode, ''), COALESCE(php_cgi_version, ''), COALESCE(secure, 'off'), " +
		"COALESCE(ssl_cert, ''), COALESCE(redirect_http, 'off'), COALESCE(active, 'on')"
	for _, o := range siteOptions {
		cols += ", COALESCE(CAST(" + o + " AS CHAR), '')"
	}
	r.each(`SELECT `+cols+` FROM webdomain`, func(c []string) {
		st := store.Site{
			Name: c[1], NameIDN: c[2], Account: userNames[c[3]], Docroot: c[4], Email: c[5],
			PHP: on(c[6]), PHPMode: c[7], PHPVersion: c[8], Secure: on(c[9]), SSLCert: c[10],
			RedirectHTTP: on(c[11]), Active: on(c[12]), Options: map[string]string{},
		}
		st.Options["id"] = c[0] // the old panel's id: clients may show it
		for i, o := range siteOptions {
			if v := c[13+i]; v != "" {
				st.Options[o] = v
			}
		}
		siteNames[c[0]] = st.Name
		siteIdx[c[0]] = len(sn.Sites)
		sn.Sites = append(sn.Sites, st)
	})
	r.each(`SELECT webdomain, name FROM webdomain_alias ORDER BY name`, func(c []string) {
		if i, ok := siteIdx[c[0]]; ok {
			sn.Sites[i].Aliases = append(sn.Sites[i].Aliases, c[1])
		}
	})
	r.each(`SELECT x.webdomain, i.name FROM webdomain_ipaddr x JOIN ipaddr i ON i.id = x.ipaddr`, func(c []string) {
		if i, ok := siteIdx[c[0]]; ok && sn.Sites[i].IPAddr == "" {
			sn.Sites[i].IPAddr = c[1]
		}
	})

	r.siteApps(sn, siteIdx)

	// certificates: type 0 = issued by a CA, 1 = self-signed (checked against the panel's API)
	r.each(`SELECT s.users, s.name, COALESCE(s.type, 1), COALESCE(s.info, ''), COALESCE(s.valid_after, ''),
		COALESCE(CAST(s.letsencrypt AS CHAR), ''), COALESCE(l.processing, 'off'), COALESCE(l.verified, 'off'),
		COALESCE(l.failed, 'off')
		FROM sslcert s LEFT JOIN letsencrypt_ssl l ON l.id = s.letsencrypt`, func(c []string) {
		cert := store.Certificate{Account: userNames[c[0]], Name: c[1], Kind: "ssl_selfsigned",
			Names: c[3], NotAfter: c[4], LetsEncrypt: c[5] != ""}
		if c[2] == "0" {
			cert.Kind = "ssl_existing"
		}
		if cert.LetsEncrypt {
			switch {
			case on(c[6]):
				cert.LEState = "processing"
			case on(c[8]):
				cert.LEState = "failed"
			case on(c[7]):
				cert.LEState = "issued"
			}
		}
		sn.Certificates = append(sn.Certificates, cert)
	})

	// mail
	mailDomains := map[string]string{} // id -> name
	r.each(`SELECT id, name, users, COALESCE(active, 'on') FROM emaildomain`, func(c []string) {
		mailDomains[c[0]] = c[1]
		sn.MailDomains = append(sn.MailDomains, store.MailDomain{Name: c[1], Account: userNames[c[2]],
			Active: on(c[3]), Options: map[string]string{}})
	})
	boxIdx := map[string]int{}
	r.each(`SELECT id, name, domain, COALESCE(maxsize, 0), COALESCE(used, 0), COALESCE(active, 'on'),
		COALESCE(note, ''), COALESCE(dontsave, 'off') FROM email`, func(c []string) {
		boxIdx[c[0]] = len(sn.Mailboxes)
		sn.Mailboxes = append(sn.Mailboxes, store.Mailbox{Domain: mailDomains[c[2]], Name: c[1],
			MaxSizeMB: atof(c[3]), UsedMB: atof(c[4]), Active: on(c[5]), Note: c[6], Keep: !on(c[7])})
	})
	r.each(`SELECT email, name FROM email_alias ORDER BY name`, func(c []string) {
		if i, ok := boxIdx[c[0]]; ok {
			sn.Mailboxes[i].Aliases = append(sn.Mailboxes[i].Aliases, c[1])
		}
	})
	r.each(`SELECT email, name FROM email_forward ORDER BY name`, func(c []string) {
		if i, ok := boxIdx[c[0]]; ok {
			sn.Mailboxes[i].Forwards = append(sn.Mailboxes[i].Forwards, c[1])
		}
	})

	// databases
	dbServers := map[string]string{}
	r.each(`SELECT id, name FROM db_server`, func(c []string) { dbServers[c[0]] = c[1] })
	r.each(`SELECT name, users, db_server FROM db_assign`, func(c []string) {
		sn.Databases = append(sn.Databases, store.Database{Server: dbServers[c[2]], Name: c[0], Account: userNames[c[1]]})
	})
	r.each(`SELECT name, db_server FROM db_users_password`, func(c []string) {
		sn.DBUsers = append(sn.DBUsers, store.DBUser{Server: dbServers[c[1]], Name: c[0],
			Account: ownerByPrefix(c[0], sn.Accounts)})
	})

	// FTP and DNS
	r.each(`SELECT name, users, COALESCE(home, ''), COALESCE(active, 'on') FROM ftp_users`, func(c []string) {
		sn.FTPUsers = append(sn.FTPUsers, store.FTPUser{Name: c[0], Account: userNames[c[1]], Home: c[2], Active: on(c[3])})
	})
	r.each(`SELECT name, users, COALESCE(dtype, 'master') FROM domain`, func(c []string) {
		sn.DNSDomains = append(sn.DNSDomains, store.DNSDomain{Name: c[0], Account: userNames[c[1]], DType: c[2]})
	})

	if r.err != nil {
		return nil, r.err
	}
	return sn, nil
}

// ownerByPrefix: database users are named <account>_<name>; the longest matching
// account wins (an account name may be a prefix of another).
func ownerByPrefix(name string, accounts []store.Account) string {
	best := ""
	for _, a := range accounts {
		if strings.HasPrefix(name, a.Name+"_") && len(a.Name) > len(best) {
			best = a.Name
		}
	}
	return best
}

type reader struct {
	ctx context.Context
	db  *sql.DB
	err error
}

// each runs q and calls fn with every row as strings (NULL -> ""). The first error
// stops all later queries.
func (r *reader) each(q string, fn func([]string)) {
	if r.err != nil {
		return
	}
	rows, err := r.db.QueryContext(r.ctx, q)
	if err != nil {
		r.err = fmt.Errorf("%s: %w", firstWords(q), err)
		return
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	raw := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			r.err = fmt.Errorf("%s: %w", firstWords(q), err)
			return
		}
		out := make([]string, len(cols))
		for i, v := range raw {
			out[i] = v.String
		}
		fn(out)
	}
	if err := rows.Err(); err != nil {
		r.err = err
	}
}

func firstWords(q string) string {
	f := strings.Fields(q)
	for i, w := range f {
		if strings.EqualFold(w, "FROM") && i+1 < len(f) {
			return "read " + f[i+1]
		}
	}
	return "query"
}

func atoi(s string) int {
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func atof(s string) float64 {
	var f float64
	fmt.Sscanf(strings.TrimSpace(s), "%g", &f)
	return f
}
