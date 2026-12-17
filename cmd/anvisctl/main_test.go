package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/release"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

var (
	testKey = ed25519.NewKeyFromSeed([]byte("anvisctl test release key 32 b!!"))
	testPub = testKey.Public().(ed25519.PublicKey)
)

// a fake installation in a temporary directory: an env file, a database, an ACME key and an
// anvisd that only tells its version
func fakeInstall(t *testing.T, ver string) install {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"etc/anvis", "var/lib/anvis", "usr/sbin"} {
		os.MkdirAll(filepath.Join(root, d), 0o755)
	}
	db := filepath.Join(root, "var/lib/anvis/anvis.db")
	env := filepath.Join(root, "etc/anvis/anvisd.env")
	os.WriteFile(env, []byte("# the panel\nANVIS_DB="+db+"\nANVIS_LISTEN='0.0.0.0:1600'\nANVIS_ACME_ACCOUNT_KEY=\""+
		filepath.Join(root, "var/lib/anvis/acme.key")+"\"\n"), 0o600)
	os.WriteFile(filepath.Join(root, "var/lib/anvis/acme.key"), []byte("acme key"), 0o600)
	writeAnvisd(t, filepath.Join(root, "usr/sbin/anvisd"), ver)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	st.SetMeta(context.Background(), "panel.name", "Original")
	st.Close()
	in, err := load(env, filepath.Join(root, "usr/sbin"))
	if err != nil {
		t.Fatal(err)
	}
	return in
}

func writeAnvisd(t *testing.T, path, ver string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho anvisd "+ver+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestLoad(t *testing.T) {
	in := fakeInstall(t, "1.0.0")
	if in.listen != "0.0.0.0:1600" || !strings.HasSuffix(in.acmeKey, "acme.key") || !strings.HasSuffix(in.db, "anvis.db") {
		t.Fatalf("%+v", in)
	}
	d, _ := load(filepath.Join(t.TempDir(), "missing.env"), "/usr/sbin")
	if d.db != "/var/lib/anvis/anvis.db" || d.listen != "127.0.0.1:1600" {
		t.Fatalf("defaults %+v", d)
	}
	if panelVersion(in) != "1.0.0" {
		t.Fatal(panelVersion(in))
	}
}

func TestBackupRoundTrip(t *testing.T) {
	in := fakeInstall(t, "1.0.0")
	dir := t.TempDir()
	path, err := backup(context.Background(), in, dir, 20)
	if err != nil {
		t.Fatal(err)
	}
	if !backupName.MatchString(filepath.Base(path)) || !strings.HasSuffix(path, "-1.0.0.tar.gz") {
		t.Fatalf("name %s", path)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	out := t.TempDir()
	m, err := readBackup(path, out)
	if err != nil {
		t.Fatal(err)
	}
	if m.Panel != "1.0.0" || m.Schema == "" || m.Files["acme-account.key"] == "" || m.Files["etc/anvisd.env"] == "" {
		t.Fatalf("manifest %+v", m)
	}
	st, err := store.Open(context.Background(), filepath.Join(out, "anvis.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.Meta(context.Background(), "panel.name") != "Original" {
		t.Fatal("the copy lost its data")
	}

	// putBack: the current database kept aside, the backup's in place
	s2, _ := store.Open(context.Background(), in.db)
	s2.SetMeta(context.Background(), "panel.name", "Changed")
	s2.Close()
	if err := putBack(in, out, m); err != nil {
		t.Fatal(err)
	}
	s3, _ := store.Open(context.Background(), in.db)
	defer s3.Close()
	if s3.Meta(context.Background(), "panel.name") != "Original" {
		t.Fatal("not restored")
	}
	if old, _ := filepath.Glob(in.db + ".pre-restore-*"); len(old) == 0 {
		t.Fatal("the replaced database was not kept")
	}
}

func TestBackupRefusesDamage(t *testing.T) {
	in := fakeInstall(t, "1.0.0")
	path, err := backup(context.Background(), in, t.TempDir(), 20)
	if err != nil {
		t.Fatal(err)
	}
	// rewrite the archive with one byte of the database changed
	entries := readTar(t, path)
	entries["anvis.db"] = append([]byte{entries["anvis.db"][0] ^ 1}, entries["anvis.db"][1:]...)
	bad := filepath.Join(t.TempDir(), "bad.tar.gz")
	writeTar(t, bad, entries)
	if _, err := readBackup(bad, t.TempDir()); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("a changed database was accepted: %v", err)
	}
	// a path out of the restore directory
	entries = readTar(t, path)
	entries["../evil"] = []byte("x")
	writeTar(t, bad, entries)
	if _, err := readBackup(bad, t.TempDir()); err == nil || !strings.Contains(err.Error(), "unexpected entry") {
		t.Fatalf("a path outside was accepted: %v", err)
	}
}

func TestPrune(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"anvis-20261201T000000Z-1.tar.gz", "anvis-20261202T000000Z-1.tar.gz",
		"anvis-20261203T000000Z-1.tar.gz", "notes.txt"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o600)
	}
	prune(dir, 2)
	ents, _ := os.ReadDir(dir)
	var left []string
	for _, e := range ents {
		left = append(left, e.Name())
	}
	if strings.Join(left, " ") != "anvis-20261202T000000Z-1.tar.gz anvis-20261203T000000Z-1.tar.gz notes.txt" {
		t.Fatalf("left %v", left)
	}
}

// a release served over HTTP: archive, SHA256SUMS and its signature
func serveRelease(t *testing.T, ver string, key ed25519.PrivateKey, tamper func(map[string][]byte)) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	files := map[string][]byte{}
	for _, b := range release.Binaries {
		files[b] = []byte("#!/bin/sh\necho " + b + " " + ver + "\n")
	}
	name := release.ArchiveName(ver)
	writeTar(t, filepath.Join(dir, name), files)
	sums, err := release.Sums(dir, []string{name})
	if err != nil {
		t.Fatal(err)
	}
	served := map[string][]byte{"SHA256SUMS": sums, "SHA256SUMS.sig": release.Sign(key, sums)}
	served[name], _ = os.ReadFile(filepath.Join(dir, name))
	if tamper != nil {
		tamper(served)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := served[strings.TrimPrefix(r.URL.Path, "/rel/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestUpdateRefusesWhatIsNotSigned(t *testing.T) {
	other := ed25519.NewKeyFromSeed([]byte("someone else's key, 32 bytes!!!!"))
	for name, c := range map[string]struct {
		key    ed25519.PrivateKey
		tamper func(map[string][]byte)
		want   string
	}{
		"another key": {other, nil, "signature"},
		"changed list": {testKey, func(s map[string][]byte) {
			s["SHA256SUMS"] = bytes.Replace(s["SHA256SUMS"], []byte("2.0.0"), []byte("2.0.1"), 1)
		}, "signature"},
		"changed archive": {testKey, func(s map[string][]byte) {
			a := s[release.ArchiveName("2.0.0")]
			s[release.ArchiveName("2.0.0")] = append(a[:len(a)-1:len(a)-1], a[len(a)-1]^1)
		}, "checksum"},
		"no signature": {testKey, func(s map[string][]byte) { delete(s, "SHA256SUMS.sig") }, "404"},
	} {
		in := fakeInstall(t, "1.0.0")
		srv := serveRelease(t, "2.0.0", c.key, c.tamper)
		var out bytes.Buffer
		err := update(context.Background(), in, srv.URL+"/rel/", testPub, false, &out)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if panelVersion(in) != "1.0.0" {
			t.Errorf("%s: the installed panel changed", name)
		}
		if b, _ := filepath.Glob(filepath.Join(in.varDir, "backups", "*")); len(b) != 0 {
			t.Errorf("%s: nothing should have started (backup %v)", name, b)
		}
	}
}

func TestUpdateCheckAndUpToDate(t *testing.T) {
	in := fakeInstall(t, "2.0.0")
	srv := serveRelease(t, "2.0.0", testKey, nil)
	var out bytes.Buffer
	if err := update(context.Background(), in, srv.URL+"/rel", testPub, false, &out); err != nil || !strings.Contains(out.String(), "up to date") {
		t.Fatalf("%v %s", err, out.String())
	}
	in = fakeInstall(t, "1.0.0")
	out.Reset()
	if err := update(context.Background(), in, srv.URL+"/rel/", testPub, true, &out); err != nil ||
		!strings.Contains(out.String(), "update available: 1.0.0 -> 2.0.0") || panelVersion(in) != "1.0.0" {
		t.Fatalf("%v %s", err, out.String())
	}
}

func TestUnpackRelease(t *testing.T) {
	dir := t.TempDir()
	good := map[string][]byte{"anvisd": []byte("a"), "anvis-agent": []byte("b"), "anvisctl": []byte("c")}
	writeTar(t, filepath.Join(dir, "ok.tar.gz"), good)
	if err := unpackRelease(filepath.Join(dir, "ok.tar.gz"), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for name, files := range map[string]map[string][]byte{
		"a stranger":  {"anvisd": nil, "anvis-agent": nil, "anvisctl": nil, "../../etc/cron.d/x": nil},
		"one missing": {"anvisd": nil, "anvis-agent": nil},
	} {
		p := filepath.Join(dir, "bad.tar.gz")
		writeTar(t, p, files)
		if err := unpackRelease(p, t.TempDir()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReleaseSignAndVerifyCommands(t *testing.T) {
	dir := t.TempDir()
	writeTar(t, filepath.Join(dir, release.ArchiveName("3.1.0")), map[string][]byte{"anvisd": []byte("x")})
	sums, _ := release.Sums(dir, []string{release.ArchiveName("3.1.0")})
	os.WriteFile(filepath.Join(dir, "SHA256SUMS"), sums, 0o644)
	t.Setenv("ANVIS_RELEASE_KEY", base64.StdEncoding.EncodeToString(testKey.Seed()))
	if err := run(context.Background(), []string{"release-sign", dir}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"release-key"}, &out); err != nil || strings.TrimSpace(out.String()) != base64.StdEncoding.EncodeToString(testPub) {
		t.Fatalf("release-key: %v %q", err, out.String())
	}
	out.Reset()
	pub := "-pubkey=" + base64.StdEncoding.EncodeToString(testPub)
	if err := run(context.Background(), []string{"release-verify", pub, dir}, &out); err != nil || !strings.Contains(out.String(), "3.1.0 verified") {
		t.Fatalf("%v %s", err, out.String())
	}
	if err := run(context.Background(), []string{"release-verify", dir}, &out); err == nil {
		t.Fatal("verified with the project's key although signed with the test key")
	}
}

// ---- helpers ---------------------------------------------------------------------------

func readTar(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, _ := os.Open(path)
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	out := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err != nil {
			return out
		}
		var b bytes.Buffer
		b.ReadFrom(tr)
		out[h.Name] = b.Bytes()
	}
}

func writeTar(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for n, data := range files {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(data)), Typeflag: tar.TypeReg})
		tw.Write(data)
	}
	tw.Close()
	gz.Close()
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
