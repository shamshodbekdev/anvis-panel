package ispfuncs

import (
	"context"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// Funcs holds what the functions need.
type Funcs struct {
	Store *store.Store
	PHP   *PHPInventory
	// Agent is the node's privileged agent; nil = read-only (writes answer an error).
	Agent NodeAgent
	// QuotaMount is the file system the account quotas live on (default "/"; "off" = none).
	QuotaMount string
	// Creds is the login cache shared with Auth; a password change forgets the old one.
	Creds *CredCache
	// Certs runs Let's Encrypt orders (nil: orders wait for a worker elsewhere).
	Certs interface{ Wake() }
	// SiteIP is the address new sites listen on ("" = the node's default).
	SiteIP string
	// HomeBase is the parent of the account directories (default /var/www).
	HomeBase string
	// NewInContainer: a new hosting account starts in its own container (anvis.container.move
	// at once), so it never runs on the node itself.
	NewInContainer bool
	// Spool is the directory files move through between the panel and the node's
	// agent (the editor, downloads, uploads); "" = file transfers are off.
	Spool string
	// DNS: the name servers new zones get.
	DNS DNSConfig
	// Now is the clock (tests); nil = time.Now.
	Now func() time.Time
}

// Register adds the implemented functions to srv.
func (f *Funcs) Register(srv *ispmgr.Server) {
	srv.Handle("user", f.userList)
	srv.Handle("preset", f.presetList)
	srv.Handle("preset.edit", f.presetEdit)
	srv.Handle("preset.delete", f.presetDelete)
	srv.Handle("webdomain.edit", f.webdomainEdit)
	srv.Handle("webdomain", f.webdomainList)
	srv.Handle("sslcert", f.sslcertList)
	srv.Handle("domain", f.domainList)
	srv.Handle("emaildomain", f.emaildomainList)
	srv.Handle("email", f.emailList)
	srv.Handle("db", f.dbList)
	srv.Handle("ftp.user", f.ftpList)
	srv.Handle("userstat", f.userstat)
	f.registerAccounts(srv)
	f.registerResellers(srv)
	f.registerDNS(srv)
	f.registerGuard(srv)
	f.registerBranding(srv)
	f.registerSetup(srv)
	f.registerMail(srv)
	f.registerFTP(srv)
	f.registerDB(srv)
	f.registerSessions(srv)
	f.registerCron(srv)
	f.registerApps(srv)
	f.registerFiles(srv)
	srv.Handle("journal", f.journal)
}

var s = ispmgr.S

func onOff(b bool) ispmgr.Scalar {
	if b {
		return s("on")
	}
	return s("off")
}

func num(f float64) ispmgr.Scalar { return s(strconv.FormatFloat(f, 'f', -1, 64)) }

func atoi(v string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(v))
	return n
}

func isAdmin(p ispmgr.Principal) bool    { return p.Level >= ispmgr.LevelAdmin }
func isReseller(p ispmgr.Principal) bool { return p.Level >= ispmgr.LevelReseller && !isAdmin(p) }

// ---- accounts and presets -------------------------------------------------------

func (f *Funcs) userList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	var filter store.AccountFilter
	switch {
	case isAdmin(c.Acting):
		filter.MaxLevel = ispmgr.LevelAdmin
	case isReseller(c.Acting):
		owner := c.Acting.Name
		filter.Owner = &owner
		filter.MaxLevel = ispmgr.LevelReseller
	default:
		return nil, ispmgr.ErrAccess("user")
	}
	accounts, err := f.Store.Accounts(ctx, filter)
	if err != nil {
		return nil, err
	}
	presets, err := f.Store.Presets(ctx)
	if err != nil {
		return nil, err
	}
	traffic, err := f.Store.Traffic(ctx, f.trafficMonth())
	if err != nil {
		return nil, err
	}
	presetQuota := map[string]string{}
	for _, p := range presets {
		presetQuota[p.Name] = p.Limits["limit_quota"]
	}
	rows := make([]ispmgr.Elem, 0, len(accounts))
	for _, a := range accounts {
		owner := ispmgr.L("Administrators", "owner*admins")
		if a.Owner != "" {
			owner = s(a.Owner)
		}
		preset := s(a.Preset)
		if a.Preset == "" || a.Preset == "#custom" {
			preset = ispmgr.L("without template", "#custom")
		}
		row := ispmgr.Elem{{Key: "active", Val: onOff(a.Active)}, {Key: "fullname", Val: s(a.Fullname)}}
		for _, k := range userListLimits {
			if v, ok := a.Limits[k]; ok || k == "limit_php" {
				row = append(row, ispmgr.Field{Key: k, Val: s(v)})
			}
		}
		row = append(row,
			ispmgr.Field{Key: "name", Val: s(a.Name)},
			ispmgr.Field{Key: "owner", Val: owner},
			ispmgr.Field{Key: "preset", Val: preset},
		)
		// disk size: the account's own limit, else its preset's; no size, no quota columns
		total, set := a.Limits["limit_quota"]
		if set && total == "" {
			total = "0" // present but empty: unlimited
		}
		if total == "" {
			total = presetQuota[a.Preset]
		}
		if total == "" && a.QuotaTotalMB > 0 {
			total = strconv.FormatFloat(a.QuotaTotalMB, 'f', -1, 64) // the file-system hard limit
		}
		if total != "" {
			row = append(row,
				ispmgr.Field{Key: "quota_total", Val: s(total)},
				ispmgr.Field{Key: "quota_used", Val: num(math.Floor(a.QuotaUsedMB))})
		}
		row = append(row,
			ispmgr.Field{Key: "traff_total", Val: s("0")},
			ispmgr.Field{Key: "traff_used", Val: num(float64(traffic[a.Name] >> 20))}, // MiB this month
		)
		rows = append(rows, row)
	}
	return ispmgr.List("user", rows), nil
}

// userListLimits are the limit columns of the account list, as the panel sends them
// (limit_php is always empty there; limit_quota travels as quota_total).
var userListLimits = []string{
	"limit_aiwordpress", "limit_cgi", "limit_cl_cagefs", "limit_cl_cpu", "limit_cl_io",
	"limit_cl_maxentryprocs", "limit_cl_nproc", "limit_cl_pmem", "limit_cpu", "limit_db", "limit_db_users",
	"limit_dbsize", "limit_dirindex", "limit_domains", "limit_email_quota", "limit_emaildomains", "limit_emails",
	"limit_ftp_users", "limit_git", "limit_mailrate", "limit_memory", "limit_mysql_maxconn",
	"limit_mysql_maxuserconn", "limit_mysql_query", "limit_mysql_update", "limit_nginxlimitconn", "limit_nodejs",
	"limit_nodejs_version", "limit_php", "limit_php_apache_version", "limit_php_lsapi_version", "limit_php_mode",
	"limit_php_mode_cgi", "limit_php_mode_fcgi_apache", "limit_php_mode_fcgi_nginxfpm", "limit_php_mode_lsapi",
	"limit_php_mode_mod", "limit_process", "limit_python", "limit_python_version", "limit_scheduler", "limit_shell",
	"limit_ssl", "limit_techdomain", "limit_traff", "limit_webdomains",
}

// presetFormDefaults fill the limits a preset never stored, as the panel's form does.
// hosting-service sends these back with user.edit when it moves an account to a preset.
var presetFormDefaults = map[string]string{
	"limit_charset": "off", "limit_dirindex": "index.html", "limit_ipv4addrs": "", "limit_ipv6addrs": "",
	"limit_nodejs_version": "26.15.0", "limit_php_apache_version": "native", "limit_php_cgi_enable": "",
	"limit_php_lsapi_version": "8.4", "limit_php_mode": "php_mode_none", "limit_php_mode_cgi": "off",
	"limit_php_mode_fcgi_apache": "off", "limit_php_mode_fcgi_nginxfpm": "off", "limit_php_mode_lsapi": "off",
	"limit_php_mode_mod": "off", "limit_python_version": "3.14", "limit_resellertechdomain": "",
	"limit_techdomain": "#techdomain_none", "limit_users": "",
}

func (f *Funcs) presetList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if !isAdmin(c.Acting) {
		return nil, ispmgr.ErrAccess("preset")
	}
	presets, err := f.Store.Presets(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(presets))
	for _, p := range presets {
		rows = append(rows, ispmgr.Elem{{Key: "level", Val: s(strconv.Itoa(p.Level))}, {Key: "name", Val: s(p.Name)}})
	}
	return ispmgr.List("preset", rows), nil
}

func (f *Funcs) presetEdit(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if !isAdmin(c.Acting) {
		return nil, ispmgr.ErrAccess("preset")
	}
	if c.Req.Submit {
		return f.presetSave(ctx, c)
	}
	if c.Req.ElID == "" { // the form of a new preset
		return ispmgr.Form("preset.edit", ispmgr.Field{Key: "name"}, ispmgr.Field{Key: "level", Val: s("16")}), nil
	}
	p, err := f.Store.Preset(ctx, c.Req.ElID)
	if err == store.ErrNotFound {
		return nil, ispmgr.ErrBadElid(c.Req.ElID)
	}
	if err != nil {
		return nil, err
	}
	doc := ispmgr.Form("preset.edit", ispmgr.Field{Key: "elid", Val: s(p.Name)}, ispmgr.Field{Key: "name", Val: s(p.Name)})
	limits := map[string]string{}
	for k, v := range presetFormDefaults {
		limits[k] = v
	}
	for k, v := range p.Limits {
		limits[k] = v
	}
	for _, k := range sortedKeys(limits) {
		doc.Set(k, s(limits[k]))
	}
	return doc, nil
}

// ---- sites and certificates -----------------------------------------------------

func (f *Funcs) webdomainList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	account := c.Acting.Name
	admin := isAdmin(c.Acting)
	if admin {
		account = "" // an admin without su sees every site, with its owner
	}
	sites, err := f.Store.Sites(ctx, account)
	if err != nil {
		return nil, err
	}
	// an account sees paths relative to its home's data directory: /www/site.uz
	var dataDir string
	if !admin {
		if acc, err := f.Store.Account(ctx, c.Acting.Name); err == nil && acc.Home != "" {
			dataDir = strings.TrimRight(acc.Home, "/") // the panel's home is …/<account>/data
		}
	}
	// every certificate the listed sites can use, in one query (not one per account)
	certs := map[string]map[string]store.Certificate{} // account -> name -> cert
	all, err := f.Store.Certificates(ctx, account)
	if err != nil {
		return nil, err
	}
	for _, cert := range all {
		if certs[cert.Account] == nil {
			certs[cert.Account] = map[string]store.Certificate{}
		}
		certs[cert.Account][cert.Name] = cert
	}
	certsOf := func(acc string) map[string]store.Certificate { return certs[acc] }

	rows := make([]ispmgr.Elem, 0, len(sites))
	for _, st := range sites {
		docroot := st.Docroot
		if dataDir != "" && strings.HasPrefix(docroot, dataDir+"/") {
			docroot = strings.TrimPrefix(docroot, dataDir)
		}
		row := ispmgr.Elem{
			{Key: "active", Val: onOff(st.Active)},
			{Key: "aiwordpress"},
			{Key: "analyzer", Val: s("off")},
			{Key: "database", Val: ispmgr.L("Not used", "db_not_assigned")},
			{Key: "docroot", Val: s(docroot)},
		}
		if admin {
			row = append(row, ispmgr.Field{Key: "git", Val: s("on")})
		}
		if st.PHP {
			if p, ok := f.PHP.Get(st.PHPVersion); ok {
				row = append(row, ispmgr.Field{Key: "handler", Val: s(phpHandler(st.PHPMode) + " " + p.Label())})
			}
		}
		if id := st.Options["id"]; id != "" {
			row = append(row, ispmgr.Field{Key: "id", Val: s(id)})
		}
		row = append(row, ispmgr.Field{Key: "ipaddr", Val: s(st.IPAddr)}, ispmgr.Field{Key: "name", Val: s(st.Name)})
		if admin {
			row = append(row, ispmgr.Field{Key: "owner", Val: s(st.Account)})
		}
		if st.PHP {
			if p, ok := f.PHP.Get(st.PHPVersion); ok {
				row = append(row,
					ispmgr.Field{Key: "php", Val: s("Path to PHP: " + p.Binary + ".")},
					ispmgr.Field{Key: "php_mode", Val: s(st.PHPMode)},
					ispmgr.Field{Key: "php_version", Val: s(p.Label())})
			}
		}
		row = append(row, ispmgr.Field{Key: "public_docroot"})
		if st.Secure {
			row = append(row, ispmgr.Field{Key: "secure", Val: s("on")})
		}
		acc := certsOf(st.Account)
		// the certificate in use, unless it is a Let's Encrypt order that failed
		if cert, ok := acc[st.SSLCert]; ok && st.Secure && !(cert.LetsEncrypt && cert.LEState == "failed") {
			row = append(row, ispmgr.Field{Key: "ssl_issued_success", Val: s(cert.Name + " is valid until " + cert.NotAfter)})
		}
		if !st.Secure {
			row = append(row, ispmgr.Field{Key: "ssl_not_used"})
		}
		if failed := failedCertFor(acc, st); failed != "" {
			row = append(row, ispmgr.Field{Key: "ssl_status_le_issued_error", Val: s(failed)})
		}
		row = append(row, ispmgr.Field{Key: "webscript_status"})
		rows = append(rows, row)
	}
	return ispmgr.List("webdomain", rows), nil
}

// failedCertFor names the site's newest Let's Encrypt order when that order failed
// (an older failure followed by a success is history, not an error).
func failedCertFor(certs map[string]store.Certificate, st store.Site) string {
	var newest store.Certificate
	found := false
	for _, c := range certs {
		if !c.LetsEncrypt || !covers(c.Names, st.Name) {
			continue
		}
		if !found || certSerial(c.Name) > certSerial(newest.Name) {
			newest, found = c, true
		}
	}
	if found && newest.LEState == "failed" {
		return newest.Name
	}
	return ""
}

func covers(names, site string) bool {
	for _, n := range strings.Fields(names) {
		if n == site {
			return true
		}
	}
	return false
}

// certSerial: "site.uz_le12" -> 12 (order of Let's Encrypt attempts).
func certSerial(name string) int {
	i := strings.LastIndex(name, "_le")
	if i < 0 {
		return 0
	}
	return atoi(name[i+3:])
}

func phpHandler(mode string) string {
	switch mode {
	case "php_mode_lsapi":
		return "PHP LSAPI"
	case "php_mode_fcgi_nginxfpm":
		return "PHP FastCGI (Nginx + PHP-FPM)"
	case "php_mode_cgi":
		return "PHP CGI"
	case "php_mode_mod":
		return "PHP Apache module"
	}
	return "PHP"
}

func (f *Funcs) sslcertList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	certs, err := f.Store.Certificates(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	sites, err := f.Store.Sites(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	failing, err := f.Store.RetryingCertOrders(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	usedBy := map[string][]string{}
	for _, st := range sites {
		if st.Secure && st.SSLCert != "" {
			usedBy[st.SSLCert] = append(usedBy[st.SSLCert], st.Name)
		}
	}
	rows := make([]ispmgr.Elem, 0, len(certs))
	for _, cert := range certs {
		users := usedBy[cert.Name]
		row := ispmgr.Elem{{Key: "active", Val: onOff(len(users) > 0)}}
		if cert.Kind == "ssl_selfsigned" && !cert.LetsEncrypt {
			row = append(row, ispmgr.Field{Key: "cert_type", Val: s("ssl_selfsigned")})
		}
		row = append(row, ispmgr.Field{Key: "info", Val: s(cert.Names)})
		if cert.LetsEncrypt {
			row = append(row, ispmgr.Field{Key: "is_letsencrypt", Val: s("on")})
		}
		row = append(row, ispmgr.Field{Key: "key", Val: s(cert.Name)})
		if cert.LetsEncrypt {
			switch cert.LEState {
			case "issued":
				row = append(row, ispmgr.Field{Key: "letsencrypt", Val: s("on")})
			case "failed":
				row = append(row, ispmgr.Field{Key: "letsencrypt_failed", Val: s("on")})
			case "processing":
				row = append(row, ispmgr.Field{Key: "letsencrypt_processing", Val: s("on")})
				if failing[cert.Name] {
					row = append(row, ispmgr.Field{Key: "letsencrypt_has_error", Val: s("on")})
				}
			case "verifying":
				row = append(row, ispmgr.Field{Key: "letsencrypt_verifying", Val: s("on")})
			}
		}
		kind := ispmgr.L("Self-signed", "ssl_selfsigned")
		if cert.Kind == "ssl_existing" {
			kind = ispmgr.L("Existing ", "ssl_existing")
		}
		row = append(row, ispmgr.Field{Key: "name", Val: s(cert.Name)}, ispmgr.Field{Key: "type", Val: kind},
			ispmgr.Field{Key: "valid_after", Val: s(cert.NotAfter)})
		if len(users) > 0 {
			row = append(row, ispmgr.Field{Key: "webdomains", Val: s(strings.Join(users, ", "))})
		}
		rows = append(rows, row)
	}
	return ispmgr.List("sslcert", rows), nil
}

// ---- DNS, mail, databases, FTP --------------------------------------------------

func (f *Funcs) domainList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	zones, err := f.Store.DNSDomains(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(zones))
	for _, z := range zones {
		rows = append(rows, ispmgr.Elem{
			{Key: "displayname", Val: s(z.Name)}, {Key: "dnssecstatus", Val: s("off")},
			{Key: "dtype", Val: s(z.DType)}, {Key: "name", Val: s(z.Name)}, {Key: "state_0"},
		})
	}
	return ispmgr.List("domain", rows), nil
}

func (f *Funcs) emaildomainList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	domains, err := f.Store.MailDomains(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(domains))
	for _, d := range domains {
		rows = append(rows, ispmgr.Elem{{Key: "active", Val: onOff(d.Active)}, {Key: "name", Val: s(d.Name)},
			{Key: "owner", Val: s(d.Account)}})
	}
	return ispmgr.List("emaildomain", rows), nil
}

func (f *Funcs) emailList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	boxes, err := f.Store.Mailboxes(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(boxes))
	for _, b := range boxes {
		// the live panel's columns (the mobile panel reads size_used, size_total and
		// aliases) and the older ones (domain, maxsize, used, note)
		rows = append(rows, ispmgr.Elem{
			{Key: "active", Val: onOff(b.Active)}, {Key: "aliases", Val: s(strconv.Itoa(len(b.Aliases)))},
			{Key: "domain", Val: s(b.Domain)}, {Key: "dontsave", Val: onOff(!b.Keep && len(b.Forwards) > 0)},
			{Key: "forward", Val: s(strings.Join(b.Forwards, ", "))},
			{Key: "maxsize", Val: num(b.MaxSizeMB)}, {Key: "name", Val: s(b.Name + "@" + b.Domain)},
			{Key: "note", Val: s(b.Note)}, {Key: "responder", Val: s("off")},
			{Key: "size_total", Val: num(b.MaxSizeMB)}, {Key: "size_used", Val: num(b.UsedMB)},
			{Key: "used", Val: num(b.UsedMB)},
		})
	}
	return ispmgr.List("email", rows), nil
}

func (f *Funcs) dbList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if isAdmin(c.Acting) {
		// the administrator sees every account's databases, with their owner (as the
		// previous panel lists them: the MySQL Governor map is built from it)
		all, err := f.Store.AllDatabases(ctx)
		if err != nil {
			return nil, err
		}
		rows := make([]ispmgr.Elem, 0, len(all))
		for _, d := range all {
			rows = append(rows, ispmgr.Elem{{Key: "name", Val: s(d.Name)}, {Key: "owner", Val: s(d.Account)},
				{Key: "pair", Val: s(d.Name + "->" + d.Server)}, {Key: "server", Val: s(d.Server)},
				{Key: "server_host", Val: s("localhost")}})
		}
		return ispmgr.List("db", rows), nil
	}
	dbs, err := f.Store.Databases(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	grants, err := f.Store.DBGrants(ctx, mysqlServer, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	// sizes come from the server itself; without the node the list still answers
	var sizes map[string]uint64
	version := ""
	pgUsers, pgGrants := false, map[string][]string{}
	for _, d := range dbs {
		pgUsers = pgUsers || d.Server == pgServer
	}
	if pgUsers {
		if pgGrants, err = f.Store.DBGrants(ctx, pgServer, c.Acting.Name); err != nil {
			return nil, err
		}
	}
	pgSizes := map[string]uint64{}
	if pa, ok := f.Agent.(PGAgent); ok && f.Agent != nil && pgUsers {
		if sz, err := pa.PGSizes(ctx, c.Acting.Name); err == nil {
			pgSizes = sz
		}
	}
	if da, err := f.dbAgent(); err == nil && len(dbs) > 0 {
		sizes, _ = da.DBSizes(ctx, c.Acting.Name)
		// as the live panel shows it: "mysql-8.0.46" for the server's "8.0.46-cll-lve"
		if v, err := da.DBVersion(ctx); err == nil && v != "" {
			version = "mysql-" + strings.SplitN(v, "-", 2)[0]
		}
	}
	rows := make([]ispmgr.Elem, 0, len(dbs))
	for _, d := range dbs {
		size, users, port := sizes[d.Name], len(grants[d.Name]), "127.0.0.1:3306"
		if d.Server == pgServer {
			size, users, port = pgSizes[d.Name], len(pgGrants[d.Name]), "127.0.0.1:5432"
		}
		row := ispmgr.Elem{
			{Key: "name", Val: s(d.Name)}, {Key: "pair", Val: s(d.Name + "->" + d.Server)},
			{Key: "server", Val: s(d.Server)}, {Key: "server_host", Val: s("localhost")},
			{Key: "server_hostandport", Val: s(port)},
			{Key: "size", Val: num(float64(size) / (1 << 20))},
			{Key: "user_count", Val: s(strconv.Itoa(users))},
		}
		if version != "" && d.Server == mysqlServer {
			row = append(row, ispmgr.Field{Key: "version", Val: s(version)})
		}
		rows = append(rows, row)
	}
	return ispmgr.List("db", rows), nil
}

func (f *Funcs) ftpList(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	users, err := f.Store.FTPUsers(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(users))
	for _, u := range users {
		rows = append(rows, ispmgr.Elem{{Key: "active", Val: onOff(u.Active)}, {Key: "home", Val: s(u.Home)},
			{Key: "name", Val: s(u.Name)}})
	}
	return ispmgr.List("ftp.user", rows), nil
}

// ---- usage ----------------------------------------------------------------------

type usageRow struct{ key, label, unit, unitOrig string }

// The rows the panel shows on an account's usage page, in its order.
var usageRows = []usageRow{
	{"limit_cpu", "CPU time", "pcs.", "nondim_units"},
	{"limit_scheduler", "Cron jobs", "pcs.", "unit"},
	{"limit_dbsize", "Database size", "MiB", "mib"},
	{"limit_db_users", "Database users", "pcs.", "unit"},
	{"limit_db", "Databases", "pcs.", "unit"},
	{"limit_quota", "Disk", "MiB", "mib"},
	{"limit_domains", "Domain name", "pcs.", "unit"},
	{"limit_mailrate", "Email limit ", "from each user's mailbox per hour ", "emails_per_hour"},
	{"limit_ftp_users", "FTP users", "pcs.", "unit"},
	{"limit_emaildomains", "Mail domains", "pcs.", "unit"},
	{"limit_email_quota", "Mailbox maximum size", "MiB", "mib"},
	{"limit_emails", "Mailboxes", "pcs.", "unit"},
	{"limit_mysql_update", "MySQL UPDATE queries", "per MySQL-user per hour", "mysql_user_per_hour"},
	{"limit_mysql_query", "MySQL queries", "per MySQL-user per hour", "mysql_user_per_hour"},
	{"limit_mysql_maxconn", "MySQL-connections", "per MySQL-user per hour", "mysql_user_per_hour"},
	{"limit_memory", "RAM", "MiB", "mib"},
	{"limit_mysql_maxuserconn", "Simultaneous MySQL-connections", "per MySQL user", "per_mysql_user"},
	{"limit_nginxlimitconn", "Simultaneous connections per session", "one IP address", "from_ip"},
	{"limit_traff", "Traffic", "MiB per calendar month ", "mib_per_month"},
	{"limit_process", "User processes", "pcs.", "unit"},
	{"limit_webdomains", "Websites", "pcs.", "unit"},
	{"limit_aiwordpress", "limit_aiwordpress", "pcs.", "unit"},
	{"limit_cl_cpu", "limit_cl_cpu", "pcs.", "unit"},
	{"limit_cl_io", "limit_cl_io", "pcs.", "unit"},
	{"limit_cl_maxentryprocs", "limit_cl_maxentryprocs", "pcs.", "unit"},
	{"limit_cl_nproc", "limit_cl_nproc", "pcs.", "unit"},
	{"limit_cl_pmem", "limit_cl_pmem", "pcs.", "unit"},
}

func (f *Funcs) userstat(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	acc, err := f.Store.Account(ctx, c.Acting.Name)
	if err == store.ErrNotFound {
		return ispmgr.List("userstat", nil), nil // staff have no hosting usage
	}
	if err != nil {
		return nil, err
	}
	name := acc.Name
	count := func(n int, err error) float64 {
		if err != nil {
			return 0
		}
		return float64(n)
	}
	sites, e1 := f.Store.Sites(ctx, name)
	dbs, e2 := f.Store.Databases(ctx, name)
	dbUsers, e3 := f.Store.DBUsers(ctx, name)
	zones, e4 := f.Store.DNSDomains(ctx, name)
	mailDomains, e5 := f.Store.MailDomains(ctx, name)
	boxes, e6 := f.Store.Mailboxes(ctx, name)
	ftp, e7 := f.Store.FTPUsers(ctx, name)
	cron, e8 := f.Store.CountCronJobs(ctx, name)
	used := map[string]float64{
		"limit_quota":        math.Floor(acc.QuotaUsedMB),
		"limit_webdomains":   count(len(sites), e1),
		"limit_db":           count(len(dbs), e2),
		"limit_db_users":     count(len(dbUsers), e3),
		"limit_domains":      count(len(zones), e4),
		"limit_emaildomains": count(len(mailDomains), e5),
		"limit_emails":       count(len(boxes), e6),
		"limit_ftp_users":    count(len(ftp), e7),
		"limit_scheduler":    count(cron, e8),
	}
	if tr, err := f.Store.Traffic(ctx, f.trafficMonth()); err == nil {
		used["limit_traff"] = float64(tr[name] >> 20) // MiB this month, as the user list
	}
	f.guardUsed(ctx, name, used)
	rows := make([]ispmgr.Elem, 0, len(usageRows))
	for _, u := range usageRows {
		name := ispmgr.L(u.label, u.key)
		if u.label == u.key { // no translation: the panel sends the bare key
			name = s(u.key)
		}
		total := acc.Limits[u.key]
		if total == "" {
			total = "0" // unlimited
		}
		rows = append(rows, ispmgr.Elem{
			{Key: "name", Val: name},
			{Key: "units", Val: ispmgr.L(u.unit, u.unitOrig)},
			{Key: "usages_total", Val: s(total)},
			{Key: "usages_used", Val: num(used[u.key])},
		})
	}
	return ispmgr.List("userstat", rows), nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
