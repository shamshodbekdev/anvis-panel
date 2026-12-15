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
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/ispfuncs"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// set at build time: -ldflags "-X main.version=…"
var version = "dev"

type config struct {
	listen   string
	db       string
	logLevel slog.Level
}

func loadConfig() (config, error) {
	c := config{listen: env("ANVIS_LISTEN", "127.0.0.1:1600"), db: env("ANVIS_DB", defaultDB)}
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

func newMux(log *slog.Logger, st *store.Store, php *ispfuncs.PHPInventory) *http.ServeMux {
	compat := ispmgr.NewServer(&ispfuncs.Auth{Store: st}, log.With("component", "ispmgr"))
	(&ispfuncs.Funcs{Store: st, PHP: php}).Register(compat)

	mux := http.NewServeMux()
	mux.Handle("/ispmgr", compat)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		fmt.Fprintf(w, `{"status":"ok","version":%q}`+"\n", version)
	})
	return mux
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
		default:
			err = fmt.Errorf("unknown command %q (commands: import, staff)", args[0])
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

	srv := &http.Server{
		Addr:              cfg.listen,
		Handler:           newMux(log, st, php),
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
