// Package release signs and checks AnvisPanel's releases.
//
// A release is a set of files and a SHA256SUMS file listing them ("<hex>  <name>" lines, the
// format of sha256sum). SHA256SUMS.sig is an Ed25519 signature of SHA256SUMS, made by CI
// with the project's release key; anvisctl checks it with the public key built into it
// before it trusts any checksum, and every file against its checksum before using it.
package release

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

// PublicKey verifies the releases published by the project (the private half is a CI secret).
const PublicKey = "6gzYLzgKK6jFy9PR2cYiTaAp97buCfhMkDKAw+p6ywY="

// sigHeader starts a signature file, so a file of another kind is never read as one.
const sigHeader = "anvis-release-signature-v1"

// ErrSignature is any reason a release's signature is not accepted.
var ErrSignature = errors.New("release signature does not verify")

var fileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)

// ParseKey reads a base64 Ed25519 public key.
func ParseKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("not an Ed25519 public key")
	}
	return ed25519.PublicKey(b), nil
}

// ParsePrivateKey reads a base64 Ed25519 seed (32 bytes), as the CI secret holds it.
func ParsePrivateKey(s string) (ed25519.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil || len(b) != ed25519.SeedSize {
		return nil, errors.New("not an Ed25519 seed")
	}
	return ed25519.NewKeyFromSeed(b), nil
}

// Sign returns the signature file for a SHA256SUMS file.
func Sign(key ed25519.PrivateKey, sums []byte) []byte {
	sig := ed25519.Sign(key, sums)
	return []byte(sigHeader + "\n" + base64.StdEncoding.EncodeToString(sig) + "\n")
}

// Verify checks a signature file against SHA256SUMS and returns the listed files' checksums.
func Verify(key ed25519.PublicKey, sums, sigFile []byte) (map[string]string, error) {
	head, body, ok := strings.Cut(strings.TrimSpace(string(sigFile)), "\n")
	if !ok || head != sigHeader {
		return nil, ErrSignature
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, sums, sig) {
		return nil, ErrSignature
	}
	return ParseSums(sums)
}

// ParseSums reads a SHA256SUMS file: "<64 hex>  <name>" (or " *<name>") per line.
func ParseSums(sums []byte) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if line == "" {
			continue
		}
		sum, name, ok := strings.Cut(line, " ")
		name = strings.TrimPrefix(strings.TrimPrefix(name, " "), "*")
		if _, err := hex.DecodeString(sum); !ok || err != nil || len(sum) != 64 || !fileName.MatchString(name) {
			return nil, fmt.Errorf("SHA256SUMS line %d: not \"<sha256>  <name>\"", n)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("SHA256SUMS line %d: %s listed twice", n, name)
		}
		out[name] = strings.ToLower(sum)
	}
	if len(out) == 0 {
		return nil, errors.New("SHA256SUMS lists no files")
	}
	return out, sc.Err()
}

// Sums makes the SHA256SUMS file of the named files in dir, sorted by name.
func Sums(dir string, names []string) ([]byte, error) {
	names = append([]string(nil), names...)
	sort.Strings(names)
	var b bytes.Buffer
	for _, n := range names {
		if !fileName.MatchString(n) {
			return nil, fmt.Errorf("file name %q", n)
		}
		sum, err := FileSum(dir + "/" + n)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "%s  %s\n", sum, n)
	}
	return b.Bytes(), nil
}

// FileSum is the hex SHA-256 of a file.
func FileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ArchiveName is the name of a release's archive for linux/amd64.
func ArchiveName(version string) string { return "anvis-" + version + "-linux-amd64.tar.gz" }

// Binaries are the programs a release archive carries, by the name they are installed as.
var Binaries = []string{"anvisd", "anvis-agent", "anvisctl"}
