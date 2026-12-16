package ispfuncs

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// CertAgent is what the certificate functions need from the node agent.
type CertAgent interface {
	InstallCert(ctx context.Context, account, name string, cert, chain, key []byte) (bool, error)
	DeleteCert(ctx context.Context, account, name string) (bool, error)
}

func (f *Funcs) certAgent() (CertAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	ca, ok := f.Agent.(CertAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot manage certificates"}
	}
	return ca, nil
}

// sslcertSetcrt uploads an existing certificate: crtname, crt, key and the chain in
// cacrt. The names and the end date are read from the certificate itself.
func (f *Funcs) sslcertSetcrt(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	name := strings.TrimSpace(p.Get("crtname"))
	defer func() { f.audit(ctx, c, "sslcert.setcrt", name, nil, err) }() // never the key
	if !c.Req.Submit {
		return ispmgr.Form("sslcert.setcrt", ispmgr.Field{Key: "crtname", Val: s("")}), nil
	}
	ca, err := f.certAgent()
	if err != nil {
		return nil, err
	}
	if !validCertName(name) {
		return nil, ispmgr.ErrValueAs("crtname", "Certificate name", name, "")
	}
	certs, err := f.Store.Certificates(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(certs, func(x store.Certificate) bool { return x.Name == name }) {
		return nil, ispmgr.ErrExistsAs("crtname", "SSL certificate", name)
	}
	crt, chain, key := []byte(strings.TrimSpace(p.Get("crt"))), []byte(strings.TrimSpace(p.Get("cacrt"))), []byte(strings.TrimSpace(p.Get("key")))
	blk, _ := pem.Decode(crt)
	if blk == nil || blk.Type != "CERTIFICATE" {
		return nil, ispmgr.ErrValueAs("crt", "Certificate", "", "")
	}
	leaf, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return nil, ispmgr.ErrValueAs("crt", "Certificate", "", "")
	}
	names := leaf.DNSNames
	if len(names) == 0 && leaf.Subject.CommonName != "" {
		names = []string{leaf.Subject.CommonName}
	}
	if _, err := ca.InstallCert(ctx, c.Acting.Name, name, crt, chain, key); err != nil {
		// the agent checks the PEM and that the key belongs to the certificate
		return nil, agentError(err, "key", "")
	}
	err = f.Store.PutCertificate(ctx, store.Certificate{Account: c.Acting.Name, Name: name, Kind: "ssl_existing",
		Names: strings.Join(names, " "), NotAfter: leaf.NotAfter.UTC().Format("2006-01-02")})
	if err != nil {
		return nil, err
	}
	return ispmgr.Done("sslcert.setcrt").Set("elid", s(name)), nil
}

// sslcertDelete removes certificates. One a site still uses is refused (the panel's
// clients put another on the site first); unknown names are fine.
func (f *Funcs) sslcertDelete(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	defer func() { f.audit(ctx, c, "sslcert.delete", c.Req.ElID, nil, err) }()
	ca, err := f.certAgent()
	if err != nil {
		return nil, err
	}
	certs, err := f.Store.Certificates(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	sites, err := f.Store.Sites(ctx, c.Acting.Name)
	if err != nil {
		return nil, err
	}
	names := elids(c)
	for _, n := range names { // all or nothing: every name first
		for _, st := range sites {
			if st.Secure && st.SSLCert == n {
				return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "sslcert", Value: n,
					Msg: fmt.Sprintf("The certificate %s is used by the site %s", n, st.Name)}
			}
		}
	}
	for _, n := range names {
		if !slices.ContainsFunc(certs, func(x store.Certificate) bool { return x.Name == n }) {
			continue
		}
		if _, err := ca.DeleteCert(ctx, c.Acting.Name, n); err != nil {
			var ae *agent.Error
			if errors.As(err, &ae) && ae.Code == agent.CodeRefused {
				return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "sslcert", Value: n,
					Msg: fmt.Sprintf("The certificate %s is in use", n)}
			}
			return nil, agentError(err, "elid", n)
		}
		if err := f.Store.DeleteCertificate(ctx, c.Acting.Name, n); err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("sslcert.delete"), nil
}
