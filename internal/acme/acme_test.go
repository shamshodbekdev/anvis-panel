package acme

import (
	"context"
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWebroot(t *testing.T) {
	dir := t.TempDir()
	w := Webroot{Dir: dir}
	if err := w.Put("tok_EN-1", "tok_EN-1.thumb"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "tok_EN-1"))
	if err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("%v %v", fi, err)
	}
	for _, bad := range []string{"../x", "a/b", "", ".hidden", "a b"} {
		if w.Put(bad, "x") == nil {
			t.Errorf("token %q accepted", bad)
		}
	}
	w.Delete("tok_EN-1")
	w.Delete("../../etc/passwd") // ignored
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("left %v", ents)
	}
}

func TestAccountKeyIsCreatedOnceAndPrivate(t *testing.T) {
	p := filepath.Join(t.TempDir(), "account.key")
	var wg sync.WaitGroup
	keys := make([]any, 8)
	for i := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k, err := loadOrCreateKey(p)
			if err != nil {
				t.Error(err)
				return
			}
			keys[i] = k.Public()
		}()
	}
	wg.Wait()
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	k, err := loadOrCreateKey(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range keys {
		if x == nil || !k.Public().(interface{ Equal(crypto.PublicKey) bool }).Equal(x) {
			t.Fatal("concurrent starts made different account keys")
		}
	}
}

// TestPebble orders real certificates from Pebble (Let's Encrypt's test CA), which
// validates every HTTP-01 challenge by fetching it from this process on port 5002:
//
//	make acme-it   (or ANVIS_PEBBLE=https://pebble:14000/dir with a name resolving here)
func TestPebble(t *testing.T) {
	dirURL, host := os.Getenv("ANVIS_PEBBLE"), os.Getenv("ANVIS_PEBBLE_HOST")
	if dirURL == "" || host == "" {
		t.Skip("ANVIS_PEBBLE / ANVIS_PEBBLE_HOST not set")
	}
	root := t.TempDir()
	ln, err := net.Listen("tcp", ":5002")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.StripPrefix("/.well-known/acme-challenge/", http.FileServer(http.Dir(root)))}
	go srv.Serve(ln)
	defer srv.Close()

	iss := &Issuer{Directory: dirURL, AccountKey: filepath.Join(t.TempDir(), "account.key"),
		Email: "admin@" + host, Challenges: Webroot{Dir: root},
		HTTP: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}} // Pebble's own test TLS
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	names := []string{host, "www." + host}
	c, err := iss.Issue(ctx, names, 2048)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(c.Cert)
	leaf, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(leaf.DNSNames, " ") != strings.Join(names, " ") && strings.Join(leaf.DNSNames, " ") != names[1]+" "+names[0] {
		t.Errorf("names %v", leaf.DNSNames)
	}
	if len(c.Chain) == 0 || !time.Now().Before(c.NotAfter) {
		t.Errorf("chain %d bytes, not after %v", len(c.Chain), c.NotAfter)
	}
	if _, err := tls.X509KeyPair(append(c.Cert, c.Chain...), c.Key); err != nil {
		t.Errorf("key does not match: %v", err)
	}
	if ents, _ := os.ReadDir(root); len(ents) != 0 {
		t.Errorf("challenge files left: %d", len(ents))
	}
	// the same account orders again (key reused, registration not repeated)
	if _, err := iss.Issue(ctx, []string{host}, 4096); err != nil {
		t.Fatal("second order:", err)
	}
	// a name that does not resolve here fails as a CA refusal, not a transport error
	_, err = iss.Issue(ctx, []string{"nowhere.invalid-anvis.test"}, 2048)
	if _, ok := err.(*Error); !ok {
		t.Errorf("unreachable name: %T %v", err, err)
	}
}
