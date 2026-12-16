// Command anvisd is the AnvisPanel daemon: the panel's web UI, its REST API and the
// ISPmanager 6 compatible /ispmgr endpoint. It runs as an unprivileged user; privileged
// work goes through anvis-agent.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/ext/xosting"
	"github.com/shamshodbekdev/anvis-panel/internal/ispfuncs"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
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
	homeBase    string // the parent of the account directories
	// xosting.net extension: enabled when plansFile is set
	xostingPlans, xostingResellers string
}

func loadConfig() (config, error) {
	c := config{listen: env("ANVIS_LISTEN", "127.0.0.1:1600"), db: env("ANVIS_DB", defaultDB),
		agentSocket: os.Getenv("ANVIS_AGENT_SOCKET"), quotaMount: env("ANVIS_QUOTA_MOUNT", "/"),
		rehash: os.Getenv("ANVIS_REHASH_LEGACY_PASSWORDS") == "1",
		siteIP: os.Getenv("ANVIS_SITE_IP"), homeBase: env("ANVIS_HOME_BASE", "/var/www"),
		xostingPlans: os.Getenv("ANVIS_XOSTING_PLANS"), xostingResellers: os.Getenv("ANVIS_XOSTING_RESELLERS")}
	if c.siteIP != "" && net.ParseIP(c.siteIP) == nil {
		return c, fmt.Errorf("ANVIS_SITE_IP: %q is not an IP address", c.siteIP)
	}
	if !strings.HasPrefix(c.homeBase, "/") || strings.Contains(c.homeBase, "..") {
		return c, fmt.Errorf("ANVIS_HOME_BASE: %q must be an absolute path", c.homeBase)
	}
	c.homeBase = strings.TrimSuffix(c.homeBase, "/")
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
	auth := &ispfuncs.Auth{Store: st, Creds: creds}
	funcs := &ispfuncs.Funcs{Store: st, PHP: php, QuotaMount: o.quotaMount, Creds: creds,
		SiteIP: o.siteIP, HomeBase: o.homeBase}
	if o.agent != nil {
		funcs.Agent = o.agent
		auth.Accounts = &ispfuncs.AgentPasswords{Agent: o.agent, Rehash: o.rehash}
	}
	compat := ispmgr.NewServer(auth, log.With("component", "ispmgr"))
	funcs.Register(compat)
	if o.xosting != nil {
		o.xosting.Store, o.xosting.Agent, o.xosting.QuotaMount = st, funcs.Agent, o.quotaMount
		o.xosting.Register(compat)
	}

	mux := http.NewServeMux()
	mux.Handle("/ispmgr", compat)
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
	agent      ispfuncs.NodeAgent
	quotaMount string
	rehash     bool
	siteIP     string
	homeBase   string
	xosting    *xosting.Ext
}

type muxOption func(*muxOptions)

func withAgent(a ispfuncs.NodeAgent, quotaMount string, rehash bool) muxOption {
	return func(o *muxOptions) { o.agent, o.quotaMount, o.rehash = a, quotaMount, rehash }
}

func withSites(ip, homeBase string) muxOption {
	return func(o *muxOptions) { o.siteIP, o.homeBase = ip, homeBase }
}

func withXosting(x *xosting.Ext) muxOption { return func(o *muxOptions) { o.xosting = x } }

// options turns the configuration into mux options (the agent client, extensions).
func (c config) options() ([]muxOption, func(), error) {
	opts := []muxOption{withSites(c.siteIP, c.homeBase)}
	cleanup := func() {}
	if c.agentSocket != "" {
		cl := &agent.Client{Socket: c.agentSocket}
		opts = append(opts, withAgent(cl, c.quotaMount, c.rehash))
		cleanup = cl.Close
	}
	if c.xostingPlans != "" {
		plans, err := xosting.LoadTSVFile(c.xostingPlans)
		if err != nil {
			return nil, cleanup, fmt.Errorf("xosting plans: %w", err)
		}
		per, err := xosting.LoadTSVFile(c.xostingResellers)
		if err != nil {
			return nil, cleanup, fmt.Errorf("xosting resellers: %w", err)
		}
		opts = append(opts, withXosting(&xosting.Ext{Inodes: plans, PerGB: per}))
	}
	return opts, cleanup, nil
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

	st, err := store.Open(context.Background(), cfg.db)
	if err != nil {
		log.Error("open store", "path", cfg.db, "err", err)
		os.Exit(1)
	}
	defer st.Close()
	php := ispfuncs.DiscoverPHP(context.Background())
	log.Info("php builds", "count", len(php.List()))
	opts, cleanup, err := cfg.options()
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

	errc := make(chan error, 1)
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
