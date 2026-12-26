package agent

import (
	"context"
	"time"
)

// The account's mail, FTP and MySQL objects on its node. Only password hashes travel
// (internal/pwhash makes them); every name is checked again by the agent.

// MailDomain is a mail domain's line in the mail server's files.
type MailDomain struct {
	Account   string `json:"account"`
	Name      string `json:"name"`
	Catchall  string `json:"catchall"` // "/dev/null" (drop), "" (refuse) or an address
	IP        string `json:"ip,omitempty"`
	Suspended bool   `json:"suspended,omitempty"`
}

// Mailbox is a mailbox's lines: password, quota, forwards and aliases.
type Mailbox struct {
	Account   string   `json:"account"`
	Address   string   `json:"address"`
	Hash      string   `json:"hash"` // {CRAM-MD5}…
	QuotaMB   uint64   `json:"quota_mb"`
	Suspended bool     `json:"suspended,omitempty"`
	Forwards  []string `json:"forwards,omitempty"`
	Keep      bool     `json:"keep"`
	Aliases   []string `json:"aliases,omitempty"` // local parts in the same domain
}

// FTPUser is an FTP user's line.
type FTPUser struct {
	Account   string `json:"account"`
	Name      string `json:"name"`
	Hash      string `json:"hash"` // crypt(3) $6$…
	Home      string `json:"home"` // inside the account's home: "/www/site.uz"
	Suspended bool   `json:"suspended,omitempty"`
}

// DKIM is a domain's DKIM record: publish TXT at <Selector>._domainkey.<domain>.
type DKIM struct {
	Selector string `json:"selector"`
	TXT      string `json:"txt"`
}

func (c *Client) SetMailDomain(ctx context.Context, d MailDomain) error {
	return c.Call(ctx, "mail.domain.set", d, nil)
}

func (c *Client) RemoveMailDomain(ctx context.Context, account, name string) error {
	return c.Call(ctx, "mail.domain.remove", map[string]any{"account": account, "name": name}, nil)
}

func (c *Client) SetMailbox(ctx context.Context, b Mailbox) error {
	return c.Call(ctx, "mail.box.set", b, nil)
}

func (c *Client) RemoveMailbox(ctx context.Context, account, address string) error {
	return c.Call(ctx, "mail.box.remove", map[string]any{"account": account, "address": address}, nil)
}

// MailDKIM makes the domain's key unless it has one, and returns its record.
func (c *Client) MailDKIM(ctx context.Context, domain string, bits int) (DKIM, error) {
	var out DKIM
	err := c.Call(ctx, "mail.dkim", map[string]any{"name": domain, "bits": bits}, &out)
	return out, err
}

func (c *Client) SetFTPUser(ctx context.Context, u FTPUser) error {
	return c.Call(ctx, "ftp.user.set", u, nil)
}

func (c *Client) RemoveFTPUser(ctx context.Context, account, name string) error {
	return c.Call(ctx, "ftp.user.remove", map[string]any{"account": account, "name": name}, nil)
}

// CreateDB makes an empty database; charset "" is utf8mb4.
func (c *Client) CreateDB(ctx context.Context, account, name, charset string) error {
	a := map[string]any{"account": account, "name": name}
	if charset != "" {
		a["charset"] = charset
	}
	return c.Call(ctx, "db.create", a, nil)
}

func (c *Client) DropDB(ctx context.Context, account, name string) error {
	return c.Call(ctx, "db.drop", map[string]any{"account": account, "name": name}, nil)
}

// SetDBUser creates the user (hash required) or changes its password (hash may be
// empty), and grants it every privilege on the databases in grant.
func (c *Client) SetDBUser(ctx context.Context, account, name, hash string, grant []string) error {
	a := map[string]any{"account": account, "name": name, "grant": grant}
	if hash != "" {
		a["hash"] = hash
	}
	if grant == nil {
		a["grant"] = []string{}
	}
	return c.Call(ctx, "db.user.set", a, nil)
}

func (c *Client) DropDBUser(ctx context.Context, account, name string) error {
	return c.Call(ctx, "db.user.drop", map[string]any{"account": account, "name": name}, nil)
}

// SuspendDBs moves the account's database users out of reach (or back).
func (c *Client) SuspendDBs(ctx context.Context, account string, suspended bool) error {
	return c.Call(ctx, "db.suspend", map[string]any{"account": account, "suspended": suspended}, nil)
}

// DBRelease is what releasing an account's MySQL connections did.
type DBRelease struct {
	Users    []string `json:"mysql_users"`
	Killed   int      `json:"killed"`
	Governor bool     `json:"governor"`
}

func (c *Client) ReleaseDBs(ctx context.Context, account string) (DBRelease, error) {
	var out DBRelease
	err := c.Call(ctx, "db.release", map[string]any{"account": account}, &out)
	return out, err
}

// DBSizes is the size in bytes of each of the account's databases.
func (c *Client) DBSizes(ctx context.Context, account string) (map[string]uint64, error) {
	out := map[string]uint64{}
	err := c.Call(ctx, "db.sizes", map[string]any{"account": account}, &out)
	return out, err
}

// DBVersion is the MySQL server's version as it reports it ("8.0.46-cll-lve").
func (c *Client) DBVersion(ctx context.Context) (string, error) {
	var out struct {
		Version string `json:"version"`
	}
	err := c.Call(ctx, "db.version", map[string]any{}, &out)
	return out.Version, err
}

// OpenDBSession makes a short-lived MySQL user for phpMyAdmin: name is
// <account>_S + the expiry (8 upper-case hex, Unix seconds) + 4 random hex digits,
// hash the mysql_native_password hash of a one-time password.
func (c *Client) OpenDBSession(ctx context.Context, account, name, hash, db string) error {
	return c.Call(ctx, "db.session.open", map[string]any{"account": account, "name": name, "hash": hash, "db": db}, nil)
}

// SweepDBSessions drops the session users that expired before the given time.
func (c *Client) SweepDBSessions(ctx context.Context, before time.Time) ([]string, error) {
	var out struct {
		Dropped []string `json:"dropped"`
	}
	err := c.Call(ctx, "db.session.sweep", map[string]any{"before": before.Unix()}, &out)
	return out.Dropped, err
}

// CronJob is one line of an account's crontab.
type CronJob struct {
	Schedule    string `json:"schedule"` // five crontab fields, or @daily, @reboot, …
	Command     string `json:"command"`
	Description string `json:"description,omitempty"`
	Active      bool   `json:"active"`
}

// SetCron writes the account's whole crontab; a suspended account's jobs are kept
// commented out. An account in its container (inContainer) has every job run there.
func (c *Client) SetCron(ctx context.Context, account string, jobs []CronJob, suspended, inContainer bool) error {
	if jobs == nil {
		jobs = []CronJob{}
	}
	return c.Call(ctx, "cron.set", map[string]any{"account": account, "jobs": jobs, "suspended": suspended,
		"container": inContainer}, nil)
}

// RemoveCron removes the account's crontab.
func (c *Client) RemoveCron(ctx context.Context, account string) error {
	return c.Call(ctx, "cron.remove", map[string]any{"account": account}, nil)
}

// FileEntry is one entry of a directory listing.
type FileEntry struct {
	Name   string `json:"name"`
	Type   string `json:"type"` // dir, file, link, other
	Size   int64  `json:"size"`
	Mode   uint32 `json:"mode"`
	MTime  int64  `json:"mtime"` // unix seconds
	Target string `json:"target,omitempty"`
}

// The file manager: every job runs on the node as the account, paths as the panel
// shows them ("/www/site.uz", inside the account's home).

// ListFiles lists a directory; truncated when it holds more than the node returns.
func (c *Client) ListFiles(ctx context.Context, account, path string) (items []FileEntry, truncated bool, err error) {
	var out struct {
		Items     []FileEntry `json:"items"`
		Truncated bool        `json:"truncated"`
	}
	err = c.Call(ctx, "file.list", map[string]any{"account": account, "path": path}, &out)
	return out.Items, out.Truncated, err
}

func (c *Client) MakeDir(ctx context.Context, account, path string) error {
	return c.Call(ctx, "file.mkdir", map[string]any{"account": account, "path": path}, nil)
}

// CreateFile makes an empty file (0644) as the account; it never replaces one that is there.
func (c *Client) CreateFile(ctx context.Context, account, path string) error {
	return c.Call(ctx, "file.touch", map[string]any{"account": account, "path": path}, nil)
}

// RenameFile moves from to to; it never replaces what is at to.
func (c *Client) RenameFile(ctx context.Context, account, from, to string) error {
	return c.Call(ctx, "file.rename", map[string]any{"account": account, "from": from, "to": to}, nil)
}

// CopyFile copies a file or a whole directory; it never replaces what is at to.
func (c *Client) CopyFile(ctx context.Context, account, from, to string) error {
	return c.Call(ctx, "file.copy", map[string]any{"account": account, "from": from, "to": to}, nil)
}

// Chmod sets the permission bits (at most 0777).
func (c *Client) Chmod(ctx context.Context, account, path string, mode uint32) error {
	return c.Call(ctx, "file.chmod", map[string]any{"account": account, "path": path, "mode": mode}, nil)
}

// DeleteFiles removes files and directories (a link goes, not what it points to).
func (c *Client) DeleteFiles(ctx context.Context, account string, paths []string) (int, error) {
	var out struct {
		Deleted int `json:"deleted"`
	}
	err := c.Call(ctx, "file.delete", map[string]any{"account": account, "paths": paths}, &out)
	return out.Deleted, err
}

// Zip packs paths into a new .zip file.
func (c *Client) Zip(ctx context.Context, account string, paths []string, to string) error {
	return c.Call(ctx, "file.zip", map[string]any{"account": account, "paths": paths, "to": to}, nil)
}

// Extract unpacks a .zip or .tar(.gz/.bz2/.xz) archive into a directory, never
// overwriting a file.
func (c *Client) Extract(ctx context.Context, account, path, to string) error {
	return c.Call(ctx, "file.extract", map[string]any{"account": account, "path": path, "to": to}, nil)
}

// Download copies the file into the control plane's spool as spool (a new name) and
// returns its size.
func (c *Client) Download(ctx context.Context, account, path, spool string) (int64, error) {
	var out struct {
		Size int64 `json:"size"`
	}
	err := c.Call(ctx, "file.download", map[string]any{"account": account, "path": path, "spool": spool}, &out)
	return out.Size, err
}

// Upload puts the spool's file spool in place of path (at once) and spends it.
func (c *Client) Upload(ctx context.Context, account, path, spool string) (int64, error) {
	var out struct {
		Size int64 `json:"size"`
	}
	err := c.Call(ctx, "file.upload", map[string]any{"account": account, "path": path, "spool": spool}, &out)
	return out.Size, err
}

// DNSRecord is one record of a zone in PowerDNS.
type DNSRecord struct {
	ID      uint64 `json:"id,omitempty"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
	TTL     uint32 `json:"ttl"`
	Prio    uint16 `json:"prio"`
}

// DNSZone returns a zone's records (the SOA included).
func (c *Client) DNSZone(ctx context.Context, zone string) ([]DNSRecord, error) {
	var out struct {
		Records []DNSRecord `json:"records"`
	}
	err := c.Call(ctx, "dns.zone.get", map[string]any{"zone": zone}, &out)
	return out.Records, err
}

// CreateDNSZone makes a zone with its SOA (primary name server, the responsible mailbox
// as a name, the first serial) and records.
func (c *Client) CreateDNSZone(ctx context.Context, zone, primary, hostmaster string, serial uint32, records []DNSRecord) error {
	if records == nil {
		records = []DNSRecord{}
	}
	for i := range records {
		records[i].ID = 0
	}
	return c.Call(ctx, "dns.zone.create", map[string]any{"zone": zone, "primary": primary, "hostmaster": hostmaster,
		"serial": serial, "records": records}, nil)
}

// RemoveDNSZone removes a zone and its records (none: nothing to do).
func (c *Client) RemoveDNSZone(ctx context.Context, zone string) error {
	return c.Call(ctx, "dns.zone.remove", map[string]any{"zone": zone}, nil)
}

// SetDNSRecord adds a record (id 0) or changes one; it returns the record's id.
func (c *Client) SetDNSRecord(ctx context.Context, zone string, id uint64, r DNSRecord) (uint64, error) {
	args := map[string]any{"zone": zone, "record": map[string]any{"name": r.Name, "type": r.Type,
		"content": r.Content, "ttl": r.TTL, "prio": r.Prio}}
	if id != 0 {
		args["id"] = id
	}
	var out struct {
		ID uint64 `json:"id"`
	}
	err := c.Call(ctx, "dns.record.set", args, &out)
	return out.ID, err
}

// DeleteDNSRecord removes one record of a zone.
func (c *Client) DeleteDNSRecord(ctx context.Context, zone string, id uint64) error {
	return c.Call(ctx, "dns.record.delete", map[string]any{"zone": zone, "id": id}, nil)
}

// GuardCounters are an account's process counters at one moment (AnvisGuard).
type GuardCounters struct {
	Procs      uint64 `json:"procs"`
	RSSKB      uint64 `json:"rss_kb"`
	Ticks      uint64 `json:"ticks"`
	ReadBytes  uint64 `json:"read_bytes"`
	WriteBytes uint64 `json:"write_bytes"`
}

// GuardUsage is what guard.usage answers.
type GuardUsage struct {
	ClockTicks uint64                   `json:"clk_tck"`
	Accounts   map[string]GuardCounters `json:"accounts"`
	Missing    []string                 `json:"missing"`
}

// GuardUsage reads the accounts' process counters.
func (c *Client) GuardUsage(ctx context.Context, accounts []string) (GuardUsage, error) {
	var out GuardUsage
	if accounts == nil {
		accounts = []string{}
	}
	err := c.Call(ctx, "guard.usage", map[string]any{"accounts": accounts}, &out)
	return out, err
}

// PostgreSQL (agent/src/pg.rs): an account's databases and roles; verifiers only.

// PGCreateDB makes a database closed to everyone but the roles given it.
func (c *Client) PGCreateDB(ctx context.Context, account, name string) error {
	return c.Call(ctx, "pg.db.create", map[string]any{"account": account, "name": name}, nil)
}

// PGDropDB drops a database, ending its sessions.
func (c *Client) PGDropDB(ctx context.Context, account, name string) error {
	return c.Call(ctx, "pg.db.drop", map[string]any{"account": account, "name": name}, nil)
}

// PGSetUser makes or changes a role: its SCRAM verifier ("" keeps the password), the
// databases it gets, its connection limit (0: the agent's default).
func (c *Client) PGSetUser(ctx context.Context, account, name, hash string, grant []string, connLimit int) error {
	a := map[string]any{"account": account, "name": name, "grant": nonNil(grant)}
	if hash != "" {
		a["hash"] = hash
	}
	if connLimit > 0 {
		a["conn_limit"] = connLimit
	}
	return c.Call(ctx, "pg.user.set", a, nil)
}

// PGDropUser drops a role; what it owns in databases goes to the server first.
func (c *Client) PGDropUser(ctx context.Context, account, name string, databases []string) error {
	return c.Call(ctx, "pg.user.drop", map[string]any{"account": account, "name": name, "databases": nonNil(databases)}, nil)
}

// PGSuspend lets the account's roles log in, or not.
func (c *Client) PGSuspend(ctx context.Context, account string, suspended bool) error {
	return c.Call(ctx, "pg.suspend", map[string]any{"account": account, "suspended": suspended}, nil)
}

// PGSizes are the sizes (bytes) of the account's databases.
func (c *Client) PGSizes(ctx context.Context, account string) (map[string]uint64, error) {
	var out struct {
		Sizes map[string]uint64 `json:"sizes"`
	}
	err := c.Call(ctx, "pg.sizes", map[string]any{"account": account}, &out)
	return out.Sizes, err
}

// DBLimits are MySQL's own per-user limits (0: none).
type DBLimits struct {
	MaxUserConnections    int `json:"max_user_connections"`
	MaxQueriesPerHour     int `json:"max_queries_per_hour"`
	MaxUpdatesPerHour     int `json:"max_updates_per_hour"`
	MaxConnectionsPerHour int `json:"max_connections_per_hour"`
}

// SetDBLimits puts the limits on every MySQL user of the account.
func (c *Client) SetDBLimits(ctx context.Context, account string, l DBLimits) error {
	return c.Call(ctx, "db.limits", map[string]any{"account": account, "limits": l}, nil)
}

// Stopped is a statement the MySQL watchdog stopped.
type Stopped struct {
	Account string `json:"account"`
	User    string `json:"user"`
	Seconds int    `json:"seconds"`
}

// DBWatchdog stops the accounts' statements that run longer than maxSeconds.
func (c *Client) DBWatchdog(ctx context.Context, maxSeconds int) ([]Stopped, error) {
	var out struct {
		Stopped []Stopped `json:"stopped"`
	}
	err := c.Call(ctx, "db.watchdog", map[string]any{"max_seconds": maxSeconds}, &out)
	return out.Stopped, err
}

// PanelCert is the panel's own certificate as the node has it.
type PanelCert struct {
	Present bool     `json:"present"`
	Due     bool     `json:"due"` // ends within the days asked about
	Names   []string `json:"names"`
}

// PanelCertInfo: is the panel's certificate there, and does it end within withinDays?
func (c *Client) PanelCertInfo(ctx context.Context, withinDays int) (PanelCert, error) {
	var out PanelCert
	err := c.Call(ctx, "panel.cert.info", map[string]any{"within_days": withinDays}, &out)
	return out, err
}

// InstallPanelCert puts a new certificate for the panel in place (nginx reloaded).
func (c *Client) InstallPanelCert(ctx context.Context, cert, chain, key []byte) (bool, error) {
	var out struct {
		Changed bool `json:"changed"`
	}
	err := c.Call(ctx, "panel.cert.install", map[string]any{"cert": string(cert), "chain": string(chain), "key": string(key)}, &out)
	return out.Changed, err
}

// Traffic is web.traffic's answer: bytes (request plus response) per server name, logged
// before the previous call.
type Traffic struct {
	Hosts   map[string]int64 `json:"hosts"`
	Lines   int64            `json:"lines"`
	Skipped int64            `json:"skipped"`
	Pending bool             `json:"pending"`
	// the log could not be set aside (what was counted is still here)
	RotateError string `json:"rotate_error,omitempty"`
}

// WebTraffic collects the sites' traffic from nginx's traffic log.
func (c *Client) WebTraffic(ctx context.Context) (Traffic, error) {
	var out Traffic
	err := c.Call(ctx, "web.traffic", map[string]any{}, &out)
	return out, err
}
