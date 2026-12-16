// Package acme orders certificates from an ACME CA (Let's Encrypt) with the HTTP-01
// challenge. The answers are files in a webroot that nginx serves at
// /.well-known/acme-challenge/ for every site, so ordering needs no privileges: only
// installing the finished certificate goes through the node agent.
package acme

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"golang.org/x/crypto/acme"
)

// LetsEncrypt is the production directory.
const LetsEncrypt = acme.LetsEncryptURL

// Challenges publishes HTTP-01 answers.
type Challenges interface {
	Put(token, keyAuth string) error
	Delete(token string)
}

var tokenRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

// Webroot writes answers as files <Dir>/<token>; nginx maps
// /.well-known/acme-challenge/ to Dir.
type Webroot struct{ Dir string }

func (w Webroot) Put(token, keyAuth string) error {
	if !tokenRE.MatchString(token) {
		return fmt.Errorf("acme: unexpected token %q", token)
	}
	tmp, err := os.CreateTemp(w.Dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(keyAuth); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil { // nginx reads it as "other"
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(w.Dir, token))
}

func (w Webroot) Delete(token string) {
	if tokenRE.MatchString(token) {
		_ = os.Remove(filepath.Join(w.Dir, token))
	}
}

// Issuer orders certificates for one ACME account.
type Issuer struct {
	Directory  string // ACME directory URL
	AccountKey string // file of the account key (created on first use, 0600)
	Email      string // contact for the account ("" = none)
	Challenges Challenges
	HTTP       *http.Client // nil = default

	mu     sync.Mutex
	client *acme.Client
}

// Certificate is an issued certificate in PEM.
type Certificate struct {
	Cert, Chain, Key []byte // leaf, intermediates, private key
	NotAfter         time.Time
}

// Error is a refusal from the CA (bad names, rate limits, failed validation): asking
// again at once will not help. Other errors (network) are worth a retry.
type Error struct {
	Msg string
}

func (e *Error) Error() string { return "acme: " + e.Msg }

func (i *Issuer) account(ctx context.Context) (*acme.Client, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.client != nil {
		return i.client, nil
	}
	key, err := loadOrCreateKey(i.AccountKey)
	if err != nil {
		return nil, err
	}
	c := &acme.Client{Key: key, DirectoryURL: i.Directory, HTTPClient: i.HTTP, UserAgent: "anvis-panel"}
	acct := &acme.Account{}
	if i.Email != "" {
		acct.Contact = []string{"mailto:" + i.Email}
	}
	if _, err := c.Register(ctx, acct, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, caError(fmt.Errorf("account: %w", err))
	}
	i.client = c
	return c, nil
}

func loadOrCreateKey(path string) (crypto.Signer, error) {
	if b, err := os.ReadFile(path); err == nil {
		blk, _ := pem.Decode(b)
		if blk == nil {
			return nil, fmt.Errorf("acme: %s holds no PEM key", path)
		}
		k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
		if err != nil {
			return nil, fmt.Errorf("acme: %s: %w", path, err)
		}
		s, ok := k.(crypto.Signer)
		if !ok {
			return nil, fmt.Errorf("acme: %s: not a signing key", path)
		}
		return s, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	// the key appears whole or not at all, and the first of several processes starting
	// together wins: link() fails if the name exists
	tmp, err := os.CreateTemp(filepath.Dir(path), ".account-key-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if err := pem.Encode(tmp, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil { // CreateTemp makes it 0600
		return nil, err
	}
	if err := os.Link(tmp.Name(), path); errors.Is(err, os.ErrExist) {
		return loadOrCreateKey(path)
	} else if err != nil {
		return nil, err
	}
	return k, nil
}

// Issue orders a certificate for names (the first is the subject) with a new RSA key of
// keyBits (2048 or 4096), answering the HTTP-01 challenges through Challenges.
func (i *Issuer) Issue(ctx context.Context, names []string, keyBits int) (*Certificate, error) {
	if len(names) == 0 {
		return nil, errors.New("acme: no names")
	}
	if keyBits != 2048 && keyBits != 4096 {
		keyBits = 2048
	}
	c, err := i.account(ctx)
	if err != nil {
		return nil, err
	}
	order, err := c.AuthorizeOrder(ctx, acme.DomainIDs(names...))
	if err != nil {
		return nil, caError(fmt.Errorf("new order: %w", err))
	}
	for _, u := range order.AuthzURLs {
		if err := i.authorize(ctx, c, u); err != nil {
			return nil, err
		}
	}
	if order, err = c.WaitOrder(ctx, order.URI); err != nil {
		return nil, caError(fmt.Errorf("order: %w", err))
	}
	key, err := rsa.GenerateKey(rand.Reader, keyBits)
	if err != nil {
		return nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: names[0]}, DNSNames: names}, key)
	if err != nil {
		return nil, err
	}
	// with the order (not only its finalize URL), so a CA that answers "processing" is
	// waited for at the order's own URL
	ders, _, err := c.CreateCertFromOrder(ctx, order, csr, true)
	if err != nil {
		return nil, caError(fmt.Errorf("finalize: %w", err))
	}
	if len(ders) == 0 {
		return nil, &Error{Msg: "the CA returned no certificate"}
	}
	leaf, err := x509.ParseCertificate(ders[0])
	if err != nil {
		return nil, fmt.Errorf("acme: certificate: %w", err)
	}
	out := &Certificate{NotAfter: leaf.NotAfter,
		Cert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ders[0]}),
		Key:  pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})}
	for _, d := range ders[1:] {
		out.Chain = append(out.Chain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: d})...)
	}
	return out, nil
}

func (i *Issuer) authorize(ctx context.Context, c *acme.Client, url string) error {
	z, err := c.GetAuthorization(ctx, url)
	if err != nil {
		return caError(fmt.Errorf("authorization: %w", err))
	}
	if z.Status == acme.StatusValid {
		return nil // validated by an earlier order
	}
	var ch *acme.Challenge
	for _, x := range z.Challenges {
		if x.Type == "http-01" {
			ch = x
		}
	}
	if ch == nil {
		return &Error{Msg: fmt.Sprintf("%s: the CA offers no http-01 challenge (a wildcard needs DNS)", z.Identifier.Value)}
	}
	ka, err := c.HTTP01ChallengeResponse(ch.Token)
	if err != nil {
		return err
	}
	if err := i.Challenges.Put(ch.Token, ka); err != nil {
		return err
	}
	defer i.Challenges.Delete(ch.Token)
	if _, err := c.Accept(ctx, ch); err != nil {
		return caError(fmt.Errorf("%s: accept: %w", z.Identifier.Value, err))
	}
	if _, err := c.WaitAuthorization(ctx, url); err != nil {
		return caError(fmt.Errorf("%s: %w", z.Identifier.Value, err))
	}
	return nil
}

// caError marks what the CA refused (as opposed to a transport failure).
func caError(err error) error {
	var ae *acme.Error
	var oe *acme.OrderError
	var ze *acme.AuthorizationError
	if errors.As(err, &ae) || errors.As(err, &oe) || errors.As(err, &ze) {
		return &Error{Msg: err.Error()}
	}
	return err
}
