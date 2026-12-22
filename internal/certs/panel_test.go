package certs

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/acme"
	"github.com/shamshodbekdev/anvis-panel/internal/agent"
)

type fakePanelNode struct {
	info      agent.PanelCert
	installed [][]byte
	asked     int
}

func (f *fakePanelNode) PanelCertInfo(_ context.Context, days int) (agent.PanelCert, error) {
	f.asked = days
	return f.info, nil
}

func (f *fakePanelNode) InstallPanelCert(_ context.Context, cert, chain, key []byte) (bool, error) {
	f.installed = append(f.installed, cert, chain, key)
	f.info.Due = false
	return true, nil
}

type fakePanelIssuer struct{ names []string }

func (f *fakePanelIssuer) Issue(_ context.Context, names []string, _ int) (*acme.Certificate, error) {
	f.names = names
	return &acme.Certificate{Cert: []byte("C"), Chain: []byte("I"), Key: []byte("K")}, nil
}

func TestPanelCertificateRenewal(t *testing.T) {
	ctx := context.Background()
	node := &fakePanelNode{info: agent.PanelCert{Present: true, Due: false, Names: []string{"panel.example.uz"}}}
	iss := &fakePanelIssuer{}
	var probed []string
	p := &PanelRenewer{Node: node, Issuer: iss, Probe: func(_ context.Context, n string) error {
		probed = append(probed, n)
		return nil
	}}
	// not due: nothing ordered
	if did, err := p.Check(ctx); did || err != nil || iss.names != nil || node.asked != 30 {
		t.Fatal(did, err, iss.names, node.asked)
	}
	// due: ordered for its names, probed first, installed with its chain
	node.info.Due = true
	if did, err := p.Check(ctx); !did || err != nil {
		t.Fatal(did, err)
	}
	if !slices.Equal(iss.names, []string{"panel.example.uz"}) || !slices.Equal(probed, iss.names) ||
		string(node.installed[0]) != "C" || string(node.installed[1]) != "I" || string(node.installed[2]) != "K" {
		t.Fatal(iss.names, probed, node.installed)
	}
	// a name that does not reach the node: no order at all
	node.info.Due, iss.names = true, nil
	p.Probe = func(context.Context, string) error { return errors.New("not here") }
	if _, err := p.Check(ctx); err == nil || iss.names != nil {
		t.Fatal("ordered although the probe failed")
	}
	// before cut-over: no certificate, nothing to do
	node.info = agent.PanelCert{}
	if did, err := p.Check(ctx); did || err != nil {
		t.Fatal(did, err)
	}
}
