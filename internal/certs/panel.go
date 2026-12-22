package certs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/acme"
	"github.com/shamshodbekdev/anvis-panel/internal/agent"
)

// PanelNode is the node's side of the panel's own certificate (the agent).
type PanelNode interface {
	PanelCertInfo(ctx context.Context, withinDays int) (agent.PanelCert, error)
	InstallPanelCert(ctx context.Context, cert, chain, key []byte) (bool, error)
}

// PanelRenewer keeps the panel's own certificate (copied from the previous panel at the
// switch) valid: once it ends within RenewDays it orders a new one for the same names and puts
// it in place. Each name is probed first, so a name that does not reach this node costs no
// failed validation at the CA.
type PanelRenewer struct {
	Node   PanelNode
	Issuer Issuer
	Probe  func(ctx context.Context, name string) error
	Log    *slog.Logger

	RenewDays int           // default 30
	Every     time.Duration // between checks (default 12 h)
	Retry     time.Duration // after a failure (default 3 h)
}

func (p *PanelRenewer) defaults() {
	if p.RenewDays == 0 {
		p.RenewDays = 30
	}
	if p.Every == 0 {
		p.Every = 12 * time.Hour
	}
	if p.Retry == 0 {
		p.Retry = 3 * time.Hour
	}
	if p.Log == nil {
		p.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
}

// Check renews the certificate when it is due; it tells whether it did.
func (p *PanelRenewer) Check(ctx context.Context) (bool, error) {
	p.defaults()
	info, err := p.Node.PanelCertInfo(ctx, p.RenewDays)
	if err != nil {
		return false, err
	}
	if !info.Present || !info.Due {
		return false, nil
	}
	if len(info.Names) == 0 {
		return false, errors.New("the panel's certificate names no host")
	}
	if p.Probe != nil {
		for _, n := range info.Names {
			if err := p.Probe(ctx, n); err != nil {
				return false, err
			}
		}
	}
	c, err := p.Issuer.Issue(ctx, info.Names, 2048)
	if err != nil {
		return false, err
	}
	changed, err := p.Node.InstallPanelCert(ctx, c.Cert, c.Chain, c.Key)
	if err == nil {
		p.Log.Info("panel certificate renewed", "names", info.Names, "not_after", c.NotAfter)
	}
	return changed, err
}

// Run checks now and then every Every (Retry after a failure) until ctx ends.
func (p *PanelRenewer) Run(ctx context.Context) {
	p.defaults()
	for {
		wait := p.Every
		if _, err := p.Check(ctx); err != nil {
			wait = p.Retry
			var ae *acme.Error
			if errors.As(err, &ae) {
				wait = 4 * p.Retry // the CA refused: asking soon again will not help
			}
			p.Log.Warn("panel certificate", "err", err, "next", wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
