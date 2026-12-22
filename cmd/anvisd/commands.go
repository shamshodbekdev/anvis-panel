package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/importer"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
	"github.com/shamshodbekdev/anvis-panel/internal/web"
)

const defaultDB = "/var/lib/anvis/anvis.db"

// runImport: anvisd import [-db PATH] [-ispmgr-dir DIR] [-socket PATH] [-quota-mount /]
// [-dovecot-passwd F] [-ftp-passwd F] [-mysql-defaults F] [-cron-spool D] [-dry-run]
func runImport(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	dbPath := fs.String("db", env("ANVIS_DB", defaultDB), "AnvisPanel database")
	dir := fs.String("ispmgr-dir", "/usr/local/mgr5/etc", "configuration directory of the old panel")
	socket := fs.String("socket", "/var/lib/mysql/mysql.sock", "MySQL socket")
	mount := fs.String("quota-mount", "/", "file system with the user quotas (empty: skip)")
	dovecot := fs.String("dovecot-passwd", "/etc/dovecot/dovecot.passwd", "mailbox password hashes (empty: skip)")
	ftp := fs.String("ftp-passwd", "/etc/proftpd.passwd", "FTP password hashes (empty: skip)")
	mysqlDefaults := fs.String("mysql-defaults", "/root/.my.cnf", "mysql client options to read the grant table (empty: skip)")
	cronSpool := fs.String("cron-spool", "/var/spool/cron", "the accounts' crontabs (empty: skip)")
	cronOff := fs.String("cron-disabled", "/usr/local/mgr5/var/disabledcron", "the jobs the previous panel switched off (empty: skip)")
	dry := fs.Bool("dry-run", false, "read and report, write nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	cfg, err := importer.ReadISPConfig(*dir)
	if err != nil {
		return err
	}
	src, err := sql.Open("mysql", cfg.DSN(*socket))
	if err != nil {
		return err
	}
	defer src.Close()
	if err := src.PingContext(ctx); err != nil {
		return fmt.Errorf("connect to the old panel's database: %w", err)
	}

	var quotas map[int]importer.Quota
	if *mount != "" {
		if quotas, err = importer.ReadXFSQuota(ctx, *mount); err != nil {
			return err
		}
	}
	sn, err := importer.FromISPmanager(ctx, src, quotas)
	if err != nil {
		return err
	}
	if err := nodeSecrets(ctx, sn, *dovecot, *ftp, *mysqlDefaults, out); err != nil {
		return err
	}
	if err := cronJobs(sn, *cronSpool, *cronOff, out); err != nil {
		return err
	}
	printCounts(out, sn.Counts())
	if *dry {
		fmt.Fprintln(out, "dry run: nothing written")
		return nil
	}
	st, err := store.Open(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.ReplaceSnapshot(ctx, sn); err != nil {
		return err
	}
	fmt.Fprintf(out, "imported into %s\n", *dbPath)
	return nil
}

// nodeSecrets adds what only the node's own files and MySQL hold: password hashes and
// database grants. Only counts are printed, never a hash.
func nodeSecrets(ctx context.Context, sn *store.Snapshot, dovecot, ftp, defaults string, out io.Writer) error {
	readFile := func(path string, apply func(*store.Snapshot, io.Reader) (int, error), what string, of int) error {
		if path == "" {
			return nil
		}
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(out, "%s: %s not found, skipped\n", what, path)
			return nil
		} else if err != nil {
			return err
		}
		defer f.Close()
		n, err := apply(sn, f)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		fmt.Fprintf(out, "%-14s %d of %d\n", what, n, of)
		return nil
	}
	if err := readFile(dovecot, importer.ApplyDovecotHashes, "mail hashes", len(sn.Mailboxes)); err != nil {
		return err
	}
	if err := readFile(ftp, importer.ApplyFTPHashes, "ftp hashes", len(sn.FTPUsers)); err != nil {
		return err
	}
	if defaults == "" || len(sn.Databases) == 0 {
		return nil
	}
	cmd := exec.CommandContext(ctx, "mysql", "--defaults-file="+defaults, "-N", "-B", "-r", "-e", "SELECT Db, User FROM mysql.db")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("read MySQL grants: %w", err)
	}
	_, err := importer.ApplyMySQLGrants(sn, &stdout)
	return err
}

// cronJobs adds the accounts' cron jobs from cronie's spool, and those the previous panel
// switched off from its own directory (imported off); only counts are printed.
func cronJobs(sn *store.Snapshot, spool, disabled string, out io.Writer) error {
	for _, src := range []struct {
		dir   string
		apply func(*store.Snapshot, fs.FS) (int, int, error)
		what  string
	}{{spool, importer.ApplyCrontabs, "cron jobs"}, {disabled, importer.ApplyDisabledCrontabs, "switched-off cron jobs"}} {
		if src.dir == "" {
			continue
		}
		if _, err := os.Stat(src.dir); errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(out, "%s: %s not found, skipped\n", src.what, src.dir)
			continue
		}
		_, skipped, err := src.apply(sn, os.DirFS(src.dir))
		if err != nil {
			return fmt.Errorf("%s: %w", src.what, err)
		}
		if skipped > 0 {
			fmt.Fprintf(out, "%s: %d line(s) the node would refuse were not imported\n", src.what, skipped)
		}
	}
	return nil
}

func printCounts(out io.Writer, c map[string]int) {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(out, "%-14s %d\n", k, c[k])
	}
}

// runStaff: anvisd staff set NAME [-level 30] (password on stdin) | anvisd staff delete NAME
func runStaff(args []string, stdin io.Reader, out io.Writer) error {
	if len(args) < 2 {
		return errors.New("usage: anvisd staff set|delete NAME [-db PATH] [-level 30]")
	}
	verb, name := args[0], args[1]
	fs := flag.NewFlagSet("staff", flag.ContinueOnError)
	dbPath := fs.String("db", env("ANVIS_DB", defaultDB), "AnvisPanel database")
	level := fs.Int("level", ispmgr.LevelAdmin, "access level (30 admin)")
	if err := fs.Parse(args[2:]); err != nil {
		return err
	}
	if !ispmgr.ValidAccount(name) {
		return fmt.Errorf("invalid name %q", name)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	switch verb {
	case "set":
		// the password is read from stdin, never from the command line (ps, shell history)
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if err := st.SetStaff(ctx, name, *level, strings.TrimRight(line, "\r\n")); err != nil {
			return err
		}
		fmt.Fprintf(out, "staff %s saved (level %d)\n", name, *level)
	case "delete":
		if err := st.DeleteStaff(ctx, name); err != nil {
			return err
		}
		fmt.Fprintf(out, "staff %s deleted\n", name)
	default:
		return fmt.Errorf("unknown staff command %q", verb)
	}
	return nil
}

// runWebSpec prints the agent's description of sites (all, or those named) as a JSON
// array, the input of `anvis-agent render`. Sites that cannot be described are reported
// in the "skipped" map instead of failing the whole run.
func runWebSpec(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("web-spec", flag.ContinueOnError)
	dbPath := fs.String("db", env("ANVIS_DB", defaultDB), "AnvisPanel database")
	home := fs.String("home-base", "/var/www", "parent of the account directories")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	st, err := store.Open(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	sites, err := st.Sites(ctx, "")
	if err != nil {
		return err
	}
	certs, err := st.Certificates(ctx, "")
	if err != nil {
		return err
	}
	byName := map[string]*store.Certificate{}
	for i := range certs {
		byName[certs[i].Account+"/"+certs[i].Name] = &certs[i]
	}
	want := map[string]bool{}
	for _, n := range fs.Args() {
		want[n] = true
	}
	result := struct {
		Sites   []web.Site        `json:"sites"`
		Skipped map[string]string `json:"skipped"`
	}{Sites: []web.Site{}, Skipped: map[string]string{}}
	for _, s := range sites {
		if len(want) > 0 && !want[s.Name] {
			continue
		}
		sp, err := web.SpecFor(s, byName[s.Account+"/"+s.SSLCert], web.Node{HomeBase: *home})
		if err != nil {
			result.Skipped[s.Name] = err.Error()
			continue
		}
		result.Sites = append(result.Sites, sp)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", " ")
	return enc.Encode(result)
}
