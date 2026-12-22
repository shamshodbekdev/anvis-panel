package release

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// a fixed seed: the tests do not depend on chance
var testSeed = base64.StdEncoding.EncodeToString([]byte("anvis release test key 32 bytes!"))

func TestSignAndVerify(t *testing.T) {
	key, err := ParsePrivateKey(testSeed)
	if err != nil {
		t.Fatal(err)
	}
	pub := key.Public().(ed25519.PublicKey)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "b.tar.gz"), []byte("archive"), 0o644)
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("notes"), 0o644)
	sums, err := Sums(dir, []string{"b.tar.gz", "a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Index(string(sums), "a.txt") > strings.Index(string(sums), "b.tar.gz") {
		t.Fatalf("not sorted: %s", sums)
	}
	sig := Sign(key, sums)
	got, err := Verify(pub, sums, sig)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := FileSum(filepath.Join(dir, "b.tar.gz"))
	if got["b.tar.gz"] != want || len(got) != 2 {
		t.Fatalf("checksums %v", got)
	}

	// a changed list, another key, a damaged or foreign signature file: all refused
	other := ed25519.NewKeyFromSeed([]byte("another key of exactly 32 bytes!"))
	for name, c := range map[string]struct{ sums, sig []byte }{
		"changed list":  {[]byte(strings.Replace(string(sums), "a.txt", "c.txt", 1)), sig},
		"other key":     {sums, Sign(other, sums)},
		"no header":     {sums, []byte(strings.SplitN(string(sig), "\n", 2)[1])},
		"cut signature": {sums, sig[:len(sig)-10]},
		"empty":         {sums, nil},
	} {
		if _, err := Verify(pub, c.sums, c.sig); err != ErrSignature {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestParseSums(t *testing.T) {
	h := strings.Repeat("ab", 32)
	if m, err := ParseSums([]byte(h + "  x.tar.gz\n" + h + " *y.bin\n")); err != nil || m["x.tar.gz"] != h || m["y.bin"] != h {
		t.Fatalf("%v %v", m, err)
	}
	for _, bad := range []string{"", h + "  ../etc/passwd\n", h + "  x\n" + h + "  x\n", "abc  x\n", h + "x\n"} {
		if _, err := ParseSums([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestKeys(t *testing.T) {
	if _, err := ParseKey(PublicKey); err != nil {
		t.Fatalf("the built-in key: %v", err)
	}
	if _, err := ParseKey("c2hvcnQ="); err == nil {
		t.Fatal("a short key was accepted")
	}
	if _, err := ParsePrivateKey(PublicKey + "x"); err == nil {
		t.Fatal("a broken seed was accepted")
	}
	if ArchiveName("1.2.3") != "anvis-1.2.3-linux-amd64.tar.gz" {
		t.Fatal(ArchiveName("1.2.3"))
	}
}

// The cut-over tool checks a release with openssl before any AnvisPanel program exists on
// the server, so it carries the public key itself: it must be this one.
// (So does the installer, deploy/install.sh.)
func TestCutoverToolCarriesTheReleaseKey(t *testing.T) {
	for _, f := range []string{"deploy/cutover/anvis-cutover", "deploy/install.sh"} {
		b, err := os.ReadFile("../../" + f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "\nRELEASE_KEY="+PublicKey+"\n") {
			t.Errorf("%s: RELEASE_KEY differs from release.PublicKey", f)
		}
	}
}
