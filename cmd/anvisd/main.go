// Command anvisd is the AnvisPanel daemon: the panel's web UI, its REST API and the
// ISPmanager 6 compatible /ispmgr endpoint. It runs as an unprivileged user; privileged
// work goes through anvis-agent.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"net/netip"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/acme"
	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/certs"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/ext/xosting"
	"github.com/shamshodbekdev/anvis-panel/internal/guard"
	"github.com/shamshodbekdev/anvis-panel/internal/ispfuncs"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
	"github.com/shamshodbekdev/anvis-panel/internal/ui"
)

// set at build time: -ldflags "-X main.version=…"
var version = "dev"

type config struct {
	listen   string
	db       string
	logLevel slog.Level
	// the node agent (anvis-agent); "" = none, the panel is read-only
	agentSocket string
	quotaMount  string
	rehash      bool   // re-hash legacy md5-crypt passwords at sign-in (after cut-over only)
	siteIP      string // the address new sites listen on ("" = the node's default)
	// new hosting accounts start in their own container (ANVIS_NEW_IN_CONTAINER=1)
	newInContainer bool
	// Let's Encrypt: the CA's directory ("off" = no ordering), the challenge webroot nginx
	// serves at /.well-known/acme-challenge/, the account key file and contact
	acmeDir, acmeWebroot, acmeKey, acmeEmail string
	acmeInsecure                             bool   // a test CA's own TLS (Pebble); never in production
	acmeNoProbe                              bool   // skip the reachability probe (a test CA that checks nothing)
	homeBase                                 string // the parent of the account directories
	// phpMyAdmin's address for the sign-in form of /mancgi/dbadmin
	pmaURL string
	// where files move between the panel and the agent ("off": no file transfers)
	spool string
	// reverse proxies whose X-Real-IP names the caller (default: loopback)
	proxies []netip.Prefix
	// the reverse proxy's own unix socket ("" = none) and the user it runs as: on it, only
	// that user's X-Real-IP is believed, and TCP then believes no one's (default) — a local
	// program reaching the TCP port cannot name another address
	proxySocket string
	proxyUID    int
	// the name servers new DNS zones are delegated to (none: no zones are made)
	nameServers []string
	// AnvisGuard's usage sampler (observe mode); ANVIS_GUARD=off stops it
	guard bool
	// the sites' traffic, from nginx's traffic log every 5 minutes; ANVIS_TRAFFIC=off stops it
	traffic bool
	// the MySQL watchdog: accounts' statements running longer are stopped (0: off)
	mysqlQueryLimit int
	// xosting.net extension: enabled when plansFile is set
	xostingPlans, xostingResellers string
}

// validHost: a name server's name (letters, digits, '-', at least two labels).
func validHost(h string) bool {
	labels := strings.Split(h, ".")
	if len(h) > 253 || len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return false
		}
		for _, r := range l {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func loadConfig() (config, error) {
	c := config{listen: env("ANVIS_LISTEN", "127.0.0.1:1600"), db: env("ANVIS_DB", defaultDB),
		agentSocket: os.Getenv("ANVIS_AGENT_SOCKET"), quotaMount: env("ANVIS_QUOTA_MOUNT", "/"),
		rehash: os.Getenv("ANVIS_REHASH_LEGACY_PASSWORDS") == "1",
		siteIP: os.Getenv("ANVIS_SITE_IP"), homeBase: env("ANVIS_HOME_BASE", "/var/www"),
		newInContainer: os.Getenv("ANVIS_NEW_IN_CONTAINER") == "1",
		acmeDir:        env("ANVIS_ACME_DIRECTORY", acme.LetsEncrypt),
		acmeWebroot:    env("ANVIS_ACME_WEBROOT", "/var/lib/anvis/acme-challenge"),
		acmeKey:        env("ANVIS_ACME_ACCOUNT_KEY", "/var/lib/anvis/acme-account.key"),
		acmeEmail:      os.Getenv("ANVIS_ACME_EMAIL"), acmeInsecure: os.Getenv("ANVIS_ACME_INSECURE") == "1",
		acmeNoProbe: os.Getenv("ANVIS_ACME_PROBE") == "off", pmaURL: os.Getenv("ANVIS_PHPMYADMIN_URL"),
		spool: env("ANVIS_SPOOL", "/var/lib/anvis/spool"), guard: os.Getenv("ANVIS_GUARD") != "off",
		traffic:      os.Getenv("ANVIS_TRAFFIC") != "off",
		xostingPlans: os.Getenv("ANVIS_XOSTING_PLANS"), xostingResellers: os.Getenv("ANVIS_XOSTING_RESELLERS")}
	if v := os.Getenv("ANVIS_MYSQL_QUERY_LIMIT"); v != "" && v != "off" && v != "0" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 10 || n > 86400 {
			return c, fmt.Errorf("ANVIS_MYSQL_QUERY_LIMIT: %q must be seconds, 10-86400 (or off)", v)
		}
		c.mysqlQueryLimit = n
	}
	if c.siteIP != "" && net.ParseIP(c.siteIP) == nil {
		return c, fmt.Errorf("ANVIS_SITE_IP: %q is not an IP address", c.siteIP)
	}
	if !strings.HasPrefix(c.homeBase, "/") || strings.Contains(c.homeBase, "..") {
		return c, fmt.Errorf("ANVIS_HOME_BASE: %q must be an absolute path", c.homeBase)
	}
	c.homeBase = strings.TrimSuffix(c.homeBase, "/")
	if c.acmeDir != "off" && !strings.HasPrefix(c.acmeDir, "https://") {
		return c, fmt.Errorf("ANVIS_ACME_DIRECTORY: %q must be an https URL or off", c.acmeDir)
	}
	c.proxies = ispmgr.LoopbackProxies
	if v := os.Getenv("ANVIS_TRUSTED_PROXIES"); v != "" {
		p, err := ispmgr.ParseProxies(v)
		if err != nil {
			return c, fmt.Errorf("ANVIS_TRUSTED_PROXIES: %w", err)
		}
		c.proxies = p
	}
	if v := os.Getenv("ANVIS_PROXY_SOCKET"); v != "" {
		if !strings.HasPrefix(v, "/") || strings.Contains(v, "..") {
			return c, fmt.Errorf("ANVIS_PROXY_SOCKET: %q must be an absolute path", v)
		}
		name := env("ANVIS_PROXY_USER", "nginx")
		uid, err := lookupUID(name)
		if err != nil {
			return c, fmt.Errorf("ANVIS_PROXY_USER: %w", err)
		}
		c.proxySocket, c.proxyUID = v, uid
		if os.Getenv("ANVIS_TRUSTED_PROXIES") == "" {
			c.proxies = []netip.Prefix{}
		}
	}
	for _, ns := range strings.FieldsFunc(os.Getenv("ANVIS_DNS_NS"), func(r rune) bool { return r == ',' || r == ' ' }) {
		ns = strings.TrimSuffix(strings.ToLower(ns), ".")
		if !validHost(ns) {
			return c, fmt.Errorf("ANVIS_DNS_NS: %q is not a host name", ns)
		}
		c.nameServers = append(c.nameServers, ns)
	}
	if c.spool != "off" && (!strings.HasPrefix(c.spool, "/") || strings.Contains(c.spool, "..")) {
		return c, fmt.Errorf("ANVIS_SPOOL: %q must be an absolute path or off", c.spool)
	}
	for k, v := range map[string]string{"ANVIS_ACME_WEBROOT": c.acmeWebroot, "ANVIS_ACME_ACCOUNT_KEY": c.acmeKey} {
		if !strings.HasPrefix(v, "/") {
			return c, fmt.Errorf("%s: %q must be an absolute path", k, v)
		}
	}
	if err := c.logLevel.UnmarshalText([]byte(env("ANVIS_LOG_LEVEL", "info"))); err != nil {
		return c, fmt.Errorf("ANVIS_LOG_LEVEL: %w", err)
	}
	host, _, err := net.SplitHostPort(c.listen)
	if err != nil {
		return c, fmt.Errorf("ANVIS_LISTEN: %w", err)
	}
	// The panel sits behind nginx; listening beyond loopback must be a conscious choice.
	if ip := net.ParseIP(host); (ip == nil || !ip.IsLoopback()) && os.Getenv("ANVIS_ALLOW_PUBLIC_LISTEN") != "1" {
		return c, fmt.Errorf("ANVIS_LISTEN=%s is not a loopback address (set ANVIS_ALLOW_PUBLIC_LISTEN=1 to allow)", c.listen)
	}
	return c, nil
}

// lookupUID: a user's id, from its name or as a number.
func lookupUID(name string) (int, error) {
	if n, err := strconv.Atoi(name); err == nil && n >= 0 {
		return n, nil
	}
	u, err := user.Lookup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(u.Uid)
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func newMux(log *slog.Logger, st *store.Store, php *ispfuncs.PHPInventory, opts ...muxOption) *http.ServeMux {
	var o muxOptions
	for _, f := range opts {
		f(&o)
	}
	creds := ispfuncs.NewCredCache(time.Minute, 0)
	auth := &ispfuncs.Auth{Store: st, Creds: creds, Throttle: ispfuncs.NewThrottle(), Log: log.With("component", "auth")}
	funcs := &ispfuncs.Funcs{Store: st, PHP: php, QuotaMount: o.quotaMount, Creds: creds,
		SiteIP: o.siteIP, HomeBase: o.homeBase, Spool: o.spool, DNS: ispfuncs.DNSConfig{NameServers: o.nameServers},
		NewInContainer: o.newInContainer}
	if o.agent != nil {
		funcs.Agent = o.agent
		auth.Accounts = &ispfuncs.AgentPasswords{Agent: o.agent, Rehash: o.rehash}
	}
	compat := ispmgr.NewServer(auth, log.With("component", "ispmgr"))
	if o.proxies != nil {
		compat.TrustedProxies = o.proxies
	}
	funcs.Register(compat)
	auth.Register(compat)
	if o.certs != nil {
		o.certs.Store, o.certs.UseOnSite, o.certs.Log = st, funcs.UseCertificate, log.With("component", "certs")
		funcs.Certs = o.certs
	}
	if o.xosting != nil {
		o.xosting.Store, o.xosting.Agent, o.xosting.QuotaMount = st, funcs.Agent, o.quotaMount
		o.xosting.Register(compat)
	}

	mux := http.NewServeMux()
	mux.Handle("/ispmgr", compat)
	// the previous panel's phpMyAdmin sign-in (the mobile panel's database page)
	mux.Handle("/mancgi/dbadmin", &ispfuncs.DBAdmin{Funcs: funcs, PMAURL: o.pmaURL, Log: log.With("component", "dbadmin")})
	mux.Handle("/", ui.Handler()) // the panel's own pages
	brand := &ispfuncs.BrandHTTP{Store: st}
	mux.Handle("GET /brand.json", brand)
	mux.Handle("GET /brand/logo", brand)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintf(w, `{"status":"ok","version":%q}`+"\n", version)
	})
	return mux
}

// servePprof exposes the Go profiler, on a loopback address only.
func servePprof(log *slog.Logger, addr string) {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		log.Error("ANVIS_PPROF must be a loopback address", "addr", addr)
		return
	}
	m := http.NewServeMux()
	m.HandleFunc("/debug/pprof/", pprof.Index)
	m.HandleFunc("/debug/pprof/profile", pprof.Profile)
	m.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	m.HandleFunc("/debug/pprof/trace", pprof.Trace)
	srv := &http.Server{Addr: addr, Handler: m, ReadHeaderTimeout: 5 * time.Second}
	log.Info("pprof", "addr", addr, "err", srv.ListenAndServe())
}

type muxOptions struct {
	agent          ispfuncs.NodeAgent
	quotaMount     string
	rehash         bool
	certs          *certs.Worker
	siteIP         string
	newInContainer bool
	homeBase       string
	xosting        *xosting.Ext
	pmaURL         string
	spool          string
	proxies        []netip.Prefix
	nameServers    []string
}

type muxOption func(*muxOptions)

func withAgent(a ispfuncs.NodeAgent, quotaMount string, rehash bool) muxOption {
	return func(o *muxOptions) { o.agent, o.quotaMount, o.rehash = a, quotaMount, rehash }
}

func withSites(ip, homeBase string) muxOption {
	return func(o *muxOptions) { o.siteIP, o.homeBase = ip, homeBase }
}

func withCerts(w *certs.Worker) muxOption { return func(o *muxOptions) { o.certs = w } }

func withXosting(x *xosting.Ext) muxOption { return func(o *muxOptions) { o.xosting = x } }

func withPhpMyAdmin(url string) muxOption { return func(o *muxOptions) { o.pmaURL = url } }

func withProxies(p []netip.Prefix) muxOption { return func(o *muxOptions) { o.proxies = p } }

func withNameServers(ns []string) muxOption { return func(o *muxOptions) { o.nameServers = ns } }

func withSpool(dir string) muxOption { return func(o *muxOptions) { o.spool = dir } }

func withNewInContainer(on bool) muxOption { return func(o *muxOptions) { o.newInContainer = on } }

// SpoolMaxAge is how long a file may stay in the spool: transfers take minutes, so an
// older one was left behind by a failure.
const SpoolMaxAge = time.Hour

// prepareSpool makes the spool directory (0700, the panel's own) if it is missing.
func prepareSpool(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	return os.Chmod(dir, 0o700)
}

// sweepSpool removes files left in the spool for longer than SpoolMaxAge, now and every
// ten minutes.
func sweepSpool(dir string, log *slog.Logger) func(context.Context) {
	return func(ctx context.Context) {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			if n := cleanSpool(dir, time.Now().Add(-SpoolMaxAge)); n > 0 {
				log.Info("spool files left behind removed", "count", n)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}
}

func cleanSpool(dir string, before time.Time) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && info.ModTime().Before(before) &&
			os.Remove(filepath.Join(dir, e.Name())) == nil {
			n++
		}
	}
	return n
}

// sweepDBSessions drops expired phpMyAdmin users now and every ten minutes.
func sweepDBSessions(cl *agent.Client, log *slog.Logger) func(context.Context) {
	return func(ctx context.Context) {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for {
			if dropped, err := cl.SweepDBSessions(ctx, time.Now()); err != nil {
				log.Warn("phpMyAdmin session sweep", "err", err)
			} else if len(dropped) > 0 {
				log.Info("phpMyAdmin sessions ended", "count", len(dropped))
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}
}

// mysqlWatchdog stops the accounts' MySQL statements that run longer than limit seconds,
// checking every 15 seconds (so a statement is stopped at most 15 s late).
func mysqlWatchdog(f *ispfuncs.Funcs, limit int, log *slog.Logger) func(context.Context) {
	return func(ctx context.Context) {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			stopped, err := f.MySQLWatchdog(ctx, limit)
			if err != nil {
				log.Warn("MySQL watchdog", "err", err)
			}
			for _, s := range stopped {
				log.Info("long MySQL statement stopped", "account", s.Account, "user", s.User, "seconds", s.Seconds)
			}
		}
	}
}

// trafficCollector adds the sites' traffic to their accounts every 5 minutes.
func trafficCollector(f *ispfuncs.Funcs, log *slog.Logger) func(context.Context) {
	return func(ctx context.Context) {
		t := time.NewTicker(5 * time.Minute)
		defer t.Stop()
		warned := map[string]bool{}
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			unknown, err := f.CollectTraffic(ctx)
			if err != nil {
				log.Warn("traffic", "err", err)
			}
			for _, n := range unknown {
				if !warned[n] && len(warned) < 1000 {
					warned[n] = true
					log.Info("traffic of a name that is no site", "name", n)
				}
			}
		}
	}
}

// options turns the configuration into mux options (the agent client, extensions) and
// the background work to run with the server.
func (c config) options(st *store.Store) ([]muxOption, []func(context.Context), func(), error) {
	opts := []muxOption{withSites(c.siteIP, c.homeBase), withPhpMyAdmin(c.pmaURL), withProxies(c.proxies), withNameServers(c.nameServers), withNewInContainer(c.newInContainer)}
	var background []func(context.Context)
	cleanup := func() {}
	if c.agentSocket != "" {
		cl := &agent.Client{Socket: c.agentSocket}
		opts = append(opts, withAgent(cl, c.quotaMount, c.rehash))
		cleanup = cl.Close
		background = append(background, sweepDBSessions(cl, slog.Default().With("component", "dbadmin")))
		if c.mysqlQueryLimit > 0 {
			f := &ispfuncs.Funcs{Store: st, Agent: cl}
			background = append(background, mysqlWatchdog(f, c.mysqlQueryLimit, slog.Default().With("component", "mysql-watchdog")))
		}
		if c.traffic {
			f := &ispfuncs.Funcs{Store: st, Agent: cl}
			background = append(background, trafficCollector(f, slog.Default().With("component", "traffic")))
		}
		if c.guard {
			// AnvisGuard, observe mode: a sample of every account a minute
			s := &guard.Sampler{Store: st, Agent: cl, Log: slog.Default().With("component", "anvisguard")}
			background = append(background, func(ctx context.Context) { s.Run(ctx, time.Minute) })
		}
		if c.spool != "off" {
			if err := prepareSpool(c.spool); err != nil {
				return nil, nil, cleanup, fmt.Errorf("ANVIS_SPOOL: %w", err)
			}
			opts = append(opts, withSpool(c.spool))
			background = append(background, sweepSpool(c.spool, slog.Default().With("component", "spool")))
		}
		if c.acmeDir != "off" {
			w, err := c.certWorker(cl)
			if err != nil {
				return nil, nil, cleanup, err
			}
			opts = append(opts, withCerts(w))
			background = append(background, w.Run)
			// the panel's own certificate, ordered the same way (ANVIS_PANEL_CERT_RENEW=off: not)
			if os.Getenv("ANVIS_PANEL_CERT_RENEW") != "off" {
				pr := &certs.PanelRenewer{Node: cl, Issuer: w.Issuer, Probe: w.Probe,
					Log: slog.Default().With("component", "panel-cert")}
				background = append(background, pr.Run)
			}
		}
	}
	if c.xostingPlans != "" {
		plans, err := xosting.LoadTSVFile(c.xostingPlans)
		if err != nil {
			return nil, nil, cleanup, fmt.Errorf("xosting plans: %w", err)
		}
		per, err := xosting.LoadTSVFile(c.xostingResellers)
		if err != nil {
			return nil, nil, cleanup, fmt.Errorf("xosting resellers: %w", err)
		}
		opts = append(opts, withXosting(&xosting.Ext{Inodes: plans, PerGB: per}))
	}
	return opts, background, cleanup, nil
}

// certWorker: the Let's Encrypt worker, ordering through the challenge webroot and
// installing through the agent.
func (c config) certWorker(node certs.Node) (*certs.Worker, error) {
	if fi, err := os.Stat(c.acmeWebroot); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("ANVIS_ACME_WEBROOT %s: not a directory (create it, writable by anvisd, readable by nginx)", c.acmeWebroot)
	}
	webroot := acme.Webroot{Dir: c.acmeWebroot}
	httpc := &http.Client{Timeout: time.Minute}
	if c.acmeInsecure {
		httpc.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}
	w := &certs.Worker{
		Issuer: &acme.Issuer{Directory: c.acmeDir, AccountKey: c.acmeKey, Email: c.acmeEmail, Challenges: webroot, HTTP: httpc},
		Node:   node,
		Probe:  certs.HTTPProbe(webroot, nil),
	}
	if c.acmeNoProbe {
		w.Probe = nil
	}
	return w, nil
}

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("anvisd", version)
		return
	}
	if args := flag.Args(); len(args) > 0 {
		var err error
		switch args[0] {
		case "import":
			err = runImport(args[1:], os.Stdout)
		case "staff":
			err = runStaff(args[1:], os.Stdin, os.Stdout)
		case "web-spec":
			err = runWebSpec(args[1:], os.Stdout)
		default:
			err = fmt.Errorf("unknown command %q (commands: import, staff, web-spec)", args[0])
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "anvisd:", err)
			os.Exit(1)
		}
		return
	}

	cfg, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "anvisd:", err)
		os.Exit(2)
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.logLevel}))
	slog.SetDefault(log)

	st, err := store.Open(context.Background(), cfg.db)
	if err != nil {
		log.Error("open store", "path", cfg.db, "err", err)
		os.Exit(1)
	}
	defer st.Close()
	php := ispfuncs.DiscoverPHP(context.Background())
	log.Info("php builds", "count", len(php.List()))
	opts, background, cleanup, err := cfg.options(st)
	if err != nil {
		log.Error("configuration", "err", err)
		os.Exit(2)
	}
	defer cleanup()
	log.Info("node agent", "socket", cfg.agentSocket, "xosting_extension", cfg.xostingPlans != "")
	if addr := os.Getenv("ANVIS_PPROF"); addr != "" {
		go servePprof(log, addr)
	}

	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           newMux(log, st, php, opts...),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	for _, run := range background {
		go run(ctx)
	}

	errc := make(chan error, 2)
	if cfg.proxySocket != "" {
		_ = os.Remove(cfg.proxySocket)
		l, err := net.Listen("unix", cfg.proxySocket)
		if err != nil {
			log.Error("proxy socket", "err", err)
			os.Exit(1)
		}
		// anyone may connect: the kernel says who the peer is, and only the proxy's user
		// is believed about the caller's address
		if err := os.Chmod(cfg.proxySocket, 0o666); err != nil {
			log.Error("proxy socket", "err", err)
			os.Exit(1)
		}
		srv.ConnContext = ispmgr.ProxyConnContext(cfg.proxyUID)
		go func() {
			log.Info("anvisd proxy socket", "path", cfg.proxySocket, "proxy_uid", cfg.proxyUID)
			errc <- srv.Serve(l)
		}()
	}
	go func() {
		log.Info("anvisd listening", "addr", cfg.listen, "version", version)
		errc <- srv.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Error("shutdown failed", "err", err)
			os.Exit(1)
		}
	}
}
