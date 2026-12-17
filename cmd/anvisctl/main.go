// Command anvisctl looks after an AnvisPanel installation: the panel's own backups and
// updates to a signed release.
//
//	anvisctl version
//	anvisctl backup  [-dir /var/lib/anvis/backups] [-keep 20]
//	anvisctl restore <backup.tar.gz>
//	anvisctl update  [-check] [-version vX.Y.Z] [-url <release dir>] [-pubkey <base64>]
//
// The installation is read from /etc/anvis/anvisd.env (the panel's systemd environment):
// ANVIS_DB, ANVIS_LISTEN, ANVIS_ACME_ACCOUNT_KEY. Binaries live in /usr/sbin, the services
// are anvis-agent.service and anvisd.service. Hosted sites, mail and databases are never
// touched: nginx, Apache and the other servers keep running through an update.
package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/release"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

var version = "dev"

const releases = "https://github.com/shamshodbekdev/anvis-panel/releases"

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "anvisctl:", err)
		os.Exit(1)
	}
}

// install is where the panel lives on this server.
type install struct {
	envFile string
	binDir  string
	db      string
	listen  string
	acmeKey string
	etcDir  string
	varDir  string
}

func load(envFile, binDir string) (install, error) {
	in := install{envFile: envFile, binDir: binDir, etcDir: filepath.Dir(envFile),
		db: "/var/lib/anvis/anvis.db", listen: "127.0.0.1:1600", acmeKey: "/var/lib/anvis/acme-account.key"}
	env, err := readEnv(envFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return in, err
	}
	for k, p := range map[string]*string{"ANVIS_DB": &in.db, "ANVIS_LISTEN": &in.listen, "ANVIS_ACME_ACCOUNT_KEY": &in.acmeKey} {
		if v := env[k]; v != "" {
			*p = v
		}
	}
	in.varDir = filepath.Dir(in.db)
	return in, nil
}

// readEnv reads a systemd EnvironmentFile: KEY=VALUE lines, optional quotes, # comments.
func readEnv(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		out[strings.TrimSpace(k)] = v
	}
	return out, nil
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: anvisctl version|backup|restore|update|release-sign|release-verify|release-key")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	envFile := fs.String("env", "/etc/anvis/anvisd.env", "the panel's environment file")
	binDir := fs.String("bin-dir", "/usr/sbin", "where the panel's programs are installed")
	switch args[0] {
	case "version", "-version", "--version":
		fmt.Fprintln(out, "anvisctl", version)
		return nil
	case "backup":
		dir := fs.String("dir", "", "where backups are kept (default <data dir>/backups)")
		keep := fs.Int("keep", 20, "backups to keep; older ones are removed")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		in, err := load(*envFile, *binDir)
		if err != nil {
			return err
		}
		if *dir == "" {
			*dir = filepath.Join(in.varDir, "backups")
		}
		path, err := backup(ctx, in, *dir, *keep)
		if err == nil {
			fmt.Fprintln(out, "backup:", path)
		}
		return err
	case "restore":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("usage: anvisctl restore <backup.tar.gz>")
		}
		in, err := load(*envFile, *binDir)
		if err != nil {
			return err
		}
		return restore(ctx, in, fs.Arg(0), out)
	case "update":
		check := fs.Bool("check", false, "only tell whether a newer release exists")
		want := fs.String("version", "latest", "the release to install (vX.Y.Z or latest)")
		base := fs.String("url", "", "where the release's files are (default: the project's GitHub releases)")
		pubkey := fs.String("pubkey", release.PublicKey, "the release key (base64 Ed25519)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		in, err := load(*envFile, *binDir)
		if err != nil {
			return err
		}
		key, err := release.ParseKey(*pubkey)
		if err != nil {
			return err
		}
		if *base == "" {
			*base = releases + "/latest/download/"
			if *want != "latest" {
				*base = releases + "/download/" + *want + "/"
			}
		}
		return update(ctx, in, *base, key, *check, out)
	case "release-sign":
		// CI: sign <dir>/SHA256SUMS with the key in ANVIS_RELEASE_KEY
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 1 {
			return errors.New("usage: ANVIS_RELEASE_KEY=<seed> anvisctl release-sign <dir>")
		}
		key, err := release.ParsePrivateKey(os.Getenv("ANVIS_RELEASE_KEY"))
		if err != nil {
			return err
		}
		sums, err := os.ReadFile(filepath.Join(fs.Arg(0), "SHA256SUMS"))
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(fs.Arg(0), "SHA256SUMS.sig"), release.Sign(key, sums), 0o644)
	case "release-key":
		// the public key of the seed in ANVIS_RELEASE_KEY (to check a key, or for tests)
		key, err := release.ParsePrivateKey(os.Getenv("ANVIS_RELEASE_KEY"))
		if err != nil {
			return err
		}
		fmt.Fprintln(out, base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
		return nil
	case "release-verify":
		pubkey := fs.String("pubkey", release.PublicKey, "the release key (base64 Ed25519)")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() != 1 {
			return errors.New("usage: anvisctl release-verify [-pubkey <base64>] <dir>")
		}
		key, err := release.ParseKey(*pubkey)
		if err != nil {
			return err
		}
		return verifyDir(fs.Arg(0), key, out)
	}
	return fmt.Errorf("unknown command %q", args[0])
}

// ---- backup and restore ------------------------------------------------------------------

type manifest struct {
	Format  int               `json:"format"`
	Created string            `json:"created"`
	Panel   string            `json:"panel"`  // anvisd's version
	Schema  string            `json:"schema"` // newest migration in the copy
	Files   map[string]string `json:"files"`  // name in the archive -> sha256
}

var backupName = regexp.MustCompile(`^anvis-\d{8}T\d{6}Z(-[A-Za-z0-9._+-]+)?\.tar\.gz$`)

// backup writes <dir>/anvis-<time>-<panel version>.tar.gz (0600): a consistent copy of the
// database, the panel's configuration and its ACME account key, with a manifest of checksums.
func backup(ctx context.Context, in install, dir string, keep int) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, ".backup-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	files := map[string]string{} // archive name -> file on disk
	db := filepath.Join(tmp, "anvis.db")
	schema, err := store.SnapshotFile(ctx, in.db, db)
	if err != nil {
		return "", err
	}
	files["anvis.db"] = db
	if fi, err := os.Stat(in.acmeKey); err == nil && fi.Mode().IsRegular() {
		files["acme-account.key"] = in.acmeKey
	}
	if ents, err := os.ReadDir(in.etcDir); err == nil {
		for _, e := range ents {
			if e.Type().IsRegular() {
				files["etc/"+e.Name()] = filepath.Join(in.etcDir, e.Name())
			}
		}
	}
	m := manifest{Format: 1, Created: time.Now().UTC().Format(time.RFC3339), Panel: panelVersion(in), Schema: schema,
		Files: map[string]string{}}
	for name, p := range files {
		if m.Files[name], err = release.FileSum(p); err != nil {
			return "", err
		}
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	name := "anvis-" + stamp + ".tar.gz"
	if v := m.Panel; v != "" && regexp.MustCompile(`^[A-Za-z0-9._+-]+$`).MatchString(v) {
		name = "anvis-" + stamp + "-" + v + ".tar.gz"
	}
	final := filepath.Join(dir, name)
	part := filepath.Join(tmp, name)
	if err := writeArchive(part, files, m); err != nil {
		return "", err
	}
	if err := os.Rename(part, final); err != nil {
		return "", err
	}
	prune(dir, keep)
	return final, nil
}

func writeArchive(path string, files map[string]string, m manifest) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	mb, _ := json.MarshalIndent(m, "", "  ")
	add := func(name string, r io.Reader, size int64) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: size, ModTime: time.Now(), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		_, err := io.Copy(tw, r)
		return err
	}
	if err := add("MANIFEST.json", strings.NewReader(string(mb)), int64(len(mb))); err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		src, err := os.Open(files[n])
		if err != nil {
			return err
		}
		fi, err := src.Stat()
		if err == nil {
			err = add(n, src, fi.Size())
		}
		src.Close()
		if err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return f.Sync()
}

// prune keeps the newest keep backups in dir.
func prune(dir string, keep int) {
	ents, _ := os.ReadDir(dir)
	var names []string
	for _, e := range ents {
		if backupName.MatchString(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // the time stamp sorts them
	for i := 0; i < len(names)-keep; i++ {
		os.Remove(filepath.Join(dir, names[i]))
	}
}

// readBackup unpacks a backup into dir and checks every file against the manifest.
func readBackup(path, dir string) (manifest, error) {
	var m manifest
	f, err := os.Open(path)
	if err != nil {
		return m, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return m, fmt.Errorf("%s: not a backup: %w", path, err)
	}
	tr := tar.NewReader(gz)
	got := map[string]bool{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return m, fmt.Errorf("%s: %w", path, err)
		}
		name := h.Name
		ok := name == "MANIFEST.json" || name == "anvis.db" || name == "acme-account.key" ||
			(strings.HasPrefix(name, "etc/") && !strings.Contains(name[4:], "/") && name[4:] != "" && name[4:] != "." && name[4:] != "..")
		if !ok || h.Typeflag != tar.TypeReg || got[name] {
			return m, fmt.Errorf("%s: unexpected entry %q", path, name)
		}
		got[name] = true
		dest := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return m, err
		}
		w, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return m, err
		}
		_, err = io.Copy(w, io.LimitReader(tr, 8<<30))
		w.Close()
		if err != nil {
			return m, err
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "MANIFEST.json"))
	if err != nil {
		return m, fmt.Errorf("%s: no manifest", path)
	}
	if err := json.Unmarshal(b, &m); err != nil || m.Format != 1 {
		return m, fmt.Errorf("%s: unknown manifest", path)
	}
	if m.Files["anvis.db"] == "" {
		return m, fmt.Errorf("%s: no database in the backup", path)
	}
	for name := range got {
		if name != "MANIFEST.json" && m.Files[name] == "" {
			return m, fmt.Errorf("%s: %s is not in the manifest", path, name)
		}
	}
	for name, sum := range m.Files {
		have, err := release.FileSum(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || have != sum {
			return m, fmt.Errorf("%s: %s does not match its checksum", path, name)
		}
	}
	return m, nil
}

// restore puts a backup back: the panel is stopped, the current database kept next to it as
// <db>.pre-restore-<time>, the backup's files written with the owners the old ones had.
func restore(ctx context.Context, in install, path string, out io.Writer) error {
	tmp, err := os.MkdirTemp(in.varDir, ".restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	m, err := readBackup(path, tmp)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "restoring the backup of %s (panel %s, schema %s)\n", m.Created, m.Panel, m.Schema)
	if err := systemctl("stop", "anvisd.service"); err != nil {
		return err
	}
	if err := putBack(in, tmp, m); err != nil {
		_ = systemctl("start", "anvisd.service")
		return err
	}
	if err := systemctl("start", "anvisd.service"); err != nil {
		return err
	}
	v, err := waitHealthy(ctx, in, "", 60*time.Second)
	if err != nil {
		return fmt.Errorf("the panel did not come back after the restore: %w", err)
	}
	fmt.Fprintln(out, "restored; the panel answers, version", v)
	return nil
}

// putBack writes an unpacked backup's files in place (the panel must be stopped).
func putBack(in install, dir string, m manifest) error {
	stamp := time.Now().UTC().Format("20060102T150405Z")
	for _, ext := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(in.db + ext); err == nil {
			if err := os.Rename(in.db+ext, in.db+".pre-restore-"+stamp+ext); err != nil {
				return err
			}
		}
	}
	place := func(name, dest string, mode os.FileMode, like string) error {
		uid, gid := owner(like, dest)
		if err := copyFile(filepath.Join(dir, filepath.FromSlash(name)), dest+".restore", mode); err != nil {
			return err
		}
		if err := os.Chown(dest+".restore", uid, gid); err != nil {
			return err
		}
		return os.Rename(dest+".restore", dest)
	}
	if err := place("anvis.db", in.db, 0o600, in.db+".pre-restore-"+stamp); err != nil {
		return err
	}
	for name := range m.Files {
		switch {
		case name == "acme-account.key":
			if err := place(name, in.acmeKey, 0o600, in.acmeKey); err != nil {
				return err
			}
		case strings.HasPrefix(name, "etc/"):
			if err := place(name, filepath.Join(in.etcDir, name[4:]), 0o600, filepath.Join(in.etcDir, name[4:])); err != nil {
				return err
			}
		}
	}
	return nil
}

// owner is the owner of like (else of dest's directory): files keep the user the panel runs as.
func owner(like, dest string) (int, int) {
	for _, p := range []string{like, filepath.Dir(dest)} {
		if fi, err := os.Stat(p); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				return int(st.Uid), int(st.Gid)
			}
		}
	}
	return 0, 0
}

func copyFile(src, dest string, mode os.FileMode) error {
	r, err := os.Open(src)
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, r); err != nil {
		w.Close()
		return err
	}
	if err := w.Sync(); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}

// ---- update ----------------------------------------------------------------------------

var archiveRE = regexp.MustCompile(`^anvis-([0-9A-Za-z][0-9A-Za-z.+-]{0,63})-linux-amd64\.tar\.gz$`)

var httpClient = &http.Client{Timeout: 10 * time.Minute}

func fetch(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "anvisctl/"+version)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s: larger than %d bytes", url, limit)
	}
	return b, err
}

// pick finds the release's one archive among the signed checksums.
func pick(sums map[string]string) (name, ver string, err error) {
	for n := range sums {
		if m := archiveRE.FindStringSubmatch(n); m != nil {
			if name != "" {
				return "", "", errors.New("the release lists more than one archive")
			}
			name, ver = n, m[1]
		}
	}
	if name == "" {
		return "", "", errors.New("the release has no linux-amd64 archive")
	}
	return name, ver, nil
}

func update(ctx context.Context, in install, base string, key ed25519.PublicKey, check bool, out io.Writer) error {
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	sums, err := fetch(ctx, base+"SHA256SUMS", 1<<20)
	if err != nil {
		return err
	}
	sig, err := fetch(ctx, base+"SHA256SUMS.sig", 4<<10)
	if err != nil {
		return err
	}
	list, err := release.Verify(key, sums, sig)
	if err != nil {
		return err
	}
	name, newVer, err := pick(list)
	if err != nil {
		return err
	}
	cur := panelVersion(in)
	if cur == newVer {
		fmt.Fprintf(out, "AnvisPanel %s is installed: up to date\n", cur)
		return nil
	}
	if check {
		fmt.Fprintf(out, "update available: %s -> %s\n", orUnknown(cur), newVer)
		return nil
	}
	fmt.Fprintf(out, "updating %s -> %s\n", orUnknown(cur), newVer)

	stage, err := os.MkdirTemp(in.varDir, ".update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	arch, err := fetch(ctx, base+name, 512<<20)
	if err != nil {
		return err
	}
	archPath := filepath.Join(stage, name)
	if err := os.WriteFile(archPath, arch, 0o600); err != nil {
		return err
	}
	if sum, _ := release.FileSum(archPath); sum != list[name] {
		return fmt.Errorf("%s does not match its signed checksum", name)
	}
	if err := unpackRelease(archPath, stage); err != nil {
		return err
	}
	if v := programVersion(filepath.Join(stage, "anvisd"), "-version"); v != newVer {
		return fmt.Errorf("the release's anvisd says it is %q, not %s", v, newVer)
	}

	bk, err := backup(ctx, in, filepath.Join(in.varDir, "backups"), 20)
	if err != nil {
		return fmt.Errorf("backup before the update: %w", err)
	}
	fmt.Fprintln(out, "backup:", bk)
	if err := swapIn(in, stage); err != nil {
		rollBack(ctx, in, bk, out)
		return err
	}
	if err := restartPanel(); err == nil {
		var v string
		if v, err = waitHealthy(ctx, in, newVer, 90*time.Second); err == nil {
			fmt.Fprintf(out, "AnvisPanel %s is running (previous programs kept as *.prev)\n", v)
			return nil
		}
	}
	fmt.Fprintln(out, "the new release did not start:", err)
	rollBack(ctx, in, bk, out)
	return fmt.Errorf("update to %s failed and was rolled back: %w", newVer, err)
}

func orUnknown(v string) string {
	if v == "" {
		return "(unknown)"
	}
	return v
}

// unpackRelease takes the programs out of a release archive, nothing else.
func unpackRelease(path, dir string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	got := map[string]bool{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(h.Name, "./")
		if h.Typeflag == tar.TypeDir {
			continue
		}
		known := false
		for _, b := range release.Binaries {
			known = known || name == b
		}
		if !known || h.Typeflag != tar.TypeReg || got[name] {
			return fmt.Errorf("unexpected entry %q in the release", h.Name)
		}
		got[name] = true
		w, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, io.LimitReader(tr, 256<<20))
		w.Close()
		if err != nil {
			return err
		}
	}
	for _, b := range release.Binaries {
		if !got[b] {
			return fmt.Errorf("the release has no %s", b)
		}
	}
	return nil
}

// swapIn installs the staged programs: each current one is kept as <name>.prev and the new
// one renamed into place (atomic on the same file system).
func swapIn(in install, stage string) error {
	for _, b := range release.Binaries {
		dest := filepath.Join(in.binDir, b)
		if _, err := os.Stat(dest); err == nil {
			if err := copyFile(dest, dest+".prev", 0o755); err != nil {
				return err
			}
		}
		if err := copyFile(filepath.Join(stage, b), dest+".new", 0o755); err != nil {
			return err
		}
		if err := os.Rename(dest+".new", dest); err != nil {
			return err
		}
	}
	return nil
}

// rollBack puts the previous programs and the database from before the update back.
func rollBack(ctx context.Context, in install, bk string, out io.Writer) {
	for _, b := range release.Binaries {
		dest := filepath.Join(in.binDir, b)
		if _, err := os.Stat(dest + ".prev"); err == nil {
			if err := os.Rename(dest+".prev", dest); err != nil {
				fmt.Fprintln(out, "rollback:", err)
			}
		}
	}
	tmp, err := os.MkdirTemp(in.varDir, ".rollback-")
	if err == nil {
		defer os.RemoveAll(tmp)
		var m manifest
		if m, err = readBackup(bk, tmp); err == nil {
			_ = systemctl("stop", "anvisd.service")
			err = putBack(in, tmp, m)
		}
	}
	if err != nil {
		fmt.Fprintln(out, "rollback of the database:", err)
	}
	if err := restartPanel(); err != nil {
		fmt.Fprintln(out, "rollback restart:", err)
	}
	if v, err := waitHealthy(ctx, in, "", 60*time.Second); err == nil {
		fmt.Fprintln(out, "rolled back; the panel answers, version", v)
	} else {
		fmt.Fprintln(out, "rolled back, but the panel does not answer:", err)
	}
}

// restartPanel restarts the agent, then the panel (which waits for the agent's socket).
func restartPanel() error {
	if err := systemctl("restart", "anvis-agent.service"); err != nil {
		return err
	}
	return systemctl("restart", "anvisd.service")
}

func systemctl(args ...string) error {
	out, err := exec.Command("systemctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// panelVersion is the installed anvisd's version ("" when it cannot tell).
func panelVersion(in install) string {
	return programVersion(filepath.Join(in.binDir, "anvisd"), "-version")
}

func programVersion(bin, flagName string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, bin, flagName).Output()
	if err != nil {
		return ""
	}
	f := strings.Fields(string(b))
	if len(f) != 2 {
		return ""
	}
	return f[1]
}

// waitHealthy polls the panel's /healthz until it answers (with want as its version, when given).
func waitHealthy(ctx context.Context, in install, want string, limit time.Duration) (string, error) {
	addr := in.listen
	if host, port, ok := strings.Cut(addr, ":"); ok && (host == "" || host == "0.0.0.0" || host == "[::]") {
		addr = "127.0.0.1:" + port
	}
	deadline := time.Now().Add(limit)
	last := errors.New("no answer")
	for time.Now().Before(deadline) {
		b, err := fetch(ctx, "http://"+addr+"/healthz", 4<<10)
		if err == nil {
			var h struct{ Status, Version string }
			if json.Unmarshal(b, &h) == nil && h.Status == "ok" {
				if want == "" || h.Version == want {
					return h.Version, nil
				}
				last = fmt.Errorf("version %s answers, not %s", h.Version, want)
			}
		} else {
			last = err
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return "", last
}

// verifyDir checks a release directory as anvisctl update would (CI, before publishing).
func verifyDir(dir string, key ed25519.PublicKey, out io.Writer) error {
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS.sig"))
	if err != nil {
		return err
	}
	list, err := release.Verify(key, sums, sig)
	if err != nil {
		return err
	}
	for n, sum := range list {
		if have, err := release.FileSum(filepath.Join(dir, n)); err != nil || have != sum {
			return fmt.Errorf("%s does not match its checksum", n)
		}
	}
	name, ver, err := pick(list)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "release %s verified: %s and %d file(s)\n", ver, name, len(list)-1)
	return nil
}
