// Package certs issues and renews Let's Encrypt certificates in the background: the
// panel records an order and answers at once, as the previous panel did, and its
// clients poll the certificate's state.
package certs

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/acme"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// Issuer orders a certificate (acme.Issuer).
type Issuer interface {
	Issue(ctx context.Context, names []string, keyBits int) (*acme.Certificate, error)
}

// Node installs a certificate on the hosting node (the agent).
type Node interface {
	InstallCert(ctx context.Context, account, name string, cert, chain, key []byte) (bool, error)
}

// Worker runs the orders.
type Worker struct {
	Store  *store.Store
	Issuer Issuer
	Node   Node
	// Probe checks that a name reaches this node before the CA is asked (nil = don't):
	// the CA counts failed validations, a probe costs nothing.
	Probe func(ctx context.Context, name string) error
	// UseOnSite puts an issued certificate on the site it was ordered for.
	UseOnSite func(ctx context.Context, account, site, cert string) error
	Log       *slog.Logger

	Every       time.Duration // how often due orders are looked for (default 20 s)
	Parallel    int           // orders run at once (default 4)
	RenewBefore time.Duration // renew this long before the end (default 30 days)
	GiveUpAfter time.Duration // names that never reach the node (default 3 days)
	now         func() time.Time
	installWait time.Duration // between installation attempts (default 2 s)
	wake        chan struct{}
	once        sync.Once
}

// after a refusal of the CA, the next try waits this long; after the last, the order fails
var refusalBackoff = []time.Duration{15 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour}

const (
	probeRetry     = 10 * time.Minute // a name not pointed here yet
	transportRetry = 5 * time.Minute  // the CA or the node could not be reached
)

func (w *Worker) defaults() {
	if w.Every == 0 {
		w.Every = 20 * time.Second
	}
	if w.Parallel == 0 {
		w.Parallel = 4
	}
	if w.RenewBefore == 0 {
		w.RenewBefore = 30 * 24 * time.Hour
	}
	if w.GiveUpAfter == 0 {
		w.GiveUpAfter = 72 * time.Hour
	}
	if w.installWait == 0 {
		w.installWait = 2 * time.Second
	}
	if w.now == nil {
		w.now = time.Now
	}
	if w.Log == nil {
		w.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
}

func (w *Worker) wakeCh() chan struct{} {
	w.once.Do(func() { w.wake = make(chan struct{}, 1) })
	return w.wake
}

// Wake runs the due orders now instead of at the next tick (a new order).
func (w *Worker) Wake() {
	select {
	case w.wakeCh() <- struct{}{}:
	default: // already woken
	}
}

// Run works until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	w.defaults()
	t := time.NewTicker(w.Every)
	defer t.Stop()
	for {
		w.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.wakeCh():
		}
	}
}

// Tick starts the renewals that are due and runs the due orders.
func (w *Worker) Tick(ctx context.Context) {
	w.defaults()
	now := w.now()
	renew, err := w.Store.RenewableCertificates(ctx, now.Add(w.RenewBefore), now.Add(-24*time.Hour))
	if err != nil {
		w.Log.Error("renewals", "err", err)
	}
	for _, c := range renew {
		old, err := w.Store.CertOrder(ctx, c.Account, c.Name)
		o := store.CertOrder{Account: c.Account, Name: c.Name, Names: c.Names, KeyLen: 2048}
		if err == nil {
			o.Email, o.KeyLen = old.Email, old.KeyLen
		}
		if err := w.Store.StartCertOrder(ctx, o); err != nil && !errors.Is(err, store.ErrExists) {
			w.Log.Error("renewal", "account", c.Account, "cert", c.Name, "err", err)
			continue
		}
		w.Log.Info("renewal ordered", "account", c.Account, "cert", c.Name, "not_after", c.NotAfter)
	}
	due, err := w.Store.DueCertOrders(ctx, now, 100)
	if err != nil {
		w.Log.Error("due orders", "err", err)
		return
	}
	sem := make(chan struct{}, w.Parallel)
	var wg sync.WaitGroup
	for _, o := range due {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			w.run(ctx, o)
		}()
	}
	wg.Wait()
}

func (w *Worker) run(ctx context.Context, o store.CertOrder) {
	log := w.Log.With("account", o.Account, "cert", o.Name)
	now := w.now()
	names := strings.Fields(o.Names)
	old := now.Sub(o.Started) > w.GiveUpAfter
	if w.Probe != nil {
		for _, n := range names {
			if err := w.Probe(ctx, n); err != nil {
				why := fmt.Sprintf("%s does not reach this server yet: %v", n, err)
				if old {
					log.Info("order given up", "why", why)
					w.record(log, w.Store.FailCertOrder(ctx, o, false, why))
				} else {
					w.record(log, w.Store.RetryCertOrder(ctx, o, now.Add(probeRetry), false, why))
				}
				return
			}
		}
	}
	octx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	c, err := w.Issuer.Issue(octx, names, o.KeyLen)
	var refused *acme.Error
	switch {
	case errors.As(err, &refused):
		if o.Attempts >= len(refusalBackoff) || old {
			log.Warn("order failed", "err", err)
			w.record(log, w.Store.FailCertOrder(ctx, o, true, err.Error()))
			return
		}
		log.Info("order refused, will retry", "err", err, "attempt", o.Attempts+1)
		w.record(log, w.Store.RetryCertOrder(ctx, o, now.Add(refusalBackoff[o.Attempts]), true, err.Error()))
		return
	case err != nil:
		log.Warn("order interrupted", "err", err)
		w.retryOrFail(ctx, log, o, now, old, err)
		return
	}
	// the certificate exists now: a failed installation is retried before the order is
	// (a new order would cost the CA's quota)
	for i := 0; ; i++ {
		_, err = w.Node.InstallCert(ctx, o.Account, o.Name, c.Cert, c.Chain, c.Key)
		if err == nil || i == 2 || ctx.Err() != nil {
			break
		}
		time.Sleep(w.installWait)
	}
	if err != nil {
		log.Error("install", "err", err)
		w.retryOrFail(ctx, log, o, now, old, fmt.Errorf("install: %w", err))
		return
	}
	// on the site before it shows as issued: a client that sees "issued" finds it served
	if o.Site != "" && w.UseOnSite != nil {
		if err := w.UseOnSite(ctx, o.Account, o.Site, o.Name); err != nil {
			log.Error("put on site", "site", o.Site, "err", err) // issued all the same
		}
	}
	if err := w.Store.FinishCertOrder(ctx, o, o.Names, c.NotAfter); err != nil {
		log.Error("record", "err", err)
		return
	}
	log.Info("certificate issued", "names", o.Names, "not_after", c.NotAfter.Format("2006-01-02"))
}

func (w *Worker) retryOrFail(ctx context.Context, log *slog.Logger, o store.CertOrder, now time.Time, old bool, err error) {
	if old {
		w.record(log, w.Store.FailCertOrder(ctx, o, false, err.Error()))
		return
	}
	w.record(log, w.Store.RetryCertOrder(ctx, o, now.Add(transportRetry), false, err.Error()))
}

func (w *Worker) record(log *slog.Logger, err error) {
	if err != nil {
		log.Error("record", "err", err)
	}
}

// Challenges is where a probe leaves its file (acme.Webroot).
type Challenges interface {
	Put(token, keyAuth string) error
	Delete(token string)
}

// HTTPProbe checks a name the way the CA will: it leaves a file in the challenge
// webroot and fetches it over HTTP from the name (redirects to HTTPS followed, any
// certificate accepted, as the CA does).
func HTTPProbe(ch Challenges, client *http.Client) func(ctx context.Context, name string) error {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}} // the site may still be self-signed
	}
	return func(ctx context.Context, name string) error {
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		token := "anvis-probe-" + hex.EncodeToString(b)
		if err := ch.Put(token, token); err != nil {
			return err
		}
		defer ch.Delete(token)
		req, err := http.NewRequestWithContext(ctx, "GET", "http://"+name+"/.well-known/acme-challenge/"+token, nil)
		if err != nil {
			return err
		}
		res, err := client.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(res.Body, 256))
		if res.StatusCode != 200 || strings.TrimSpace(string(body)) != token {
			return fmt.Errorf("answered %d with another server's content", res.StatusCode)
		}
		return nil
	}
}
