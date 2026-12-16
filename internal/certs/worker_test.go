package certs

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/acme"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

type fakeCA struct {
	mu     sync.Mutex
	orders [][]string
	fail   []error // returned by the next orders, in turn
}

func (f *fakeCA) Issue(_ context.Context, names []string, bits int) (*acme.Certificate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orders = append(f.orders, names)
	if len(f.fail) > 0 {
		err := f.fail[0]
		f.fail = f.fail[1:]
		if err != nil {
			return nil, err
		}
	}
	return &acme.Certificate{Cert: []byte("C"), Chain: []byte("I"), Key: []byte("K"),
		NotAfter: time.Date(2027, 3, 16, 0, 0, 0, 0, time.UTC)}, nil
}

type fakeNode struct {
	mu        sync.Mutex
	installed map[string]string
	failN     int
}

func (f *fakeNode) InstallCert(_ context.Context, account, name string, cert, chain, key []byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failN > 0 {
		f.failN--
		return false, errors.New("agent unavailable")
	}
	f.installed[account+"/"+name] = string(cert) + string(chain) + string(key)
	return true, nil
}

type env struct {
	w     *Worker
	st    *store.Store
	ca    *fakeCA
	node  *fakeNode
	clock time.Time
	used  []string
	down  map[string]bool // names that do not reach the node
}

func newEnv(t *testing.T) *env {
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{st: st, ca: &fakeCA{}, node: &fakeNode{installed: map[string]string{}},
		clock: time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC), down: map[string]bool{}}
	e.w = &Worker{Store: st, Issuer: e.ca, Node: e.node,
		Probe: func(_ context.Context, n string) error {
			if e.down[n] {
				return errors.New("connection refused")
			}
			return nil
		},
		UseOnSite: func(ctx context.Context, account, site, cert string) error {
			if c := e.cert(cert); c.LEState == "issued" && c.Kind == "ssl_existing" && len(e.used) == 0 {
				return errors.New("shown as issued before it was put on the site")
			}
			e.used = append(e.used, account+"/"+site+"="+cert)
			return nil
		},
		now: func() time.Time { return e.clock }, installWait: time.Millisecond}
	return e
}

func (e *env) order(t *testing.T, name, names, site string) store.CertOrder {
	t.Helper()
	// orders are started by the panel with the real clock; the tests move theirs
	o := store.CertOrder{Account: "u1", Name: name, Site: site, Names: names, KeyLen: 2048, NextAt: 0}
	if err := e.st.StartCertOrder(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	o, _ = e.st.CertOrder(context.Background(), "u1", name)
	e.clock = o.Started
	return o
}

func (e *env) cert(name string) store.Certificate {
	cs, _ := e.st.Certificates(context.Background(), "u1")
	for _, c := range cs {
		if c.Name == name {
			return c
		}
	}
	return store.Certificate{}
}

func TestIssueInstallAndUse(t *testing.T) {
	e := newEnv(t)
	e.order(t, "a.uz_le1", "a.uz www.a.uz", "a.uz")
	e.w.Tick(context.Background())
	if len(e.ca.orders) != 1 || strings.Join(e.ca.orders[0], " ") != "a.uz www.a.uz" {
		t.Fatalf("%v", e.ca.orders)
	}
	if e.node.installed["u1/a.uz_le1"] != "CIK" {
		t.Fatalf("%v", e.node.installed)
	}
	if c := e.cert("a.uz_le1"); c.Kind != "ssl_existing" || c.LEState != "issued" || c.NotAfter != "2027-03-16" {
		t.Fatalf("%+v", c)
	}
	if len(e.used) != 1 || e.used[0] != "u1/a.uz=a.uz_le1" {
		t.Fatalf("%v", e.used)
	}
	if c := e.cert("a.uz_le1"); c.LEState != "issued" {
		t.Fatalf("%+v", c)
	}
	e.w.Tick(context.Background())
	if len(e.ca.orders) != 1 {
		t.Error("an issued order ran again")
	}
}

func TestNamesNotPointedHereDoNotReachTheCA(t *testing.T) {
	e := newEnv(t)
	o := e.order(t, "b.uz_le1", "b.uz www.b.uz", "")
	e.down["www.b.uz"] = true
	e.w.Tick(context.Background())
	if len(e.ca.orders) != 0 {
		t.Fatal("the CA was asked for a name that does not reach the node")
	}
	got, _ := e.st.CertOrder(context.Background(), "u1", "b.uz_le1")
	if got.State != "pending" || got.Attempts != 0 || !strings.Contains(got.Error, "www.b.uz") {
		t.Fatalf("%+v", got)
	}
	if c := e.cert("b.uz_le1"); c.LEState != "processing" {
		t.Fatalf("%+v", c)
	}
	// still down three days later: given up, without one CA order
	e.clock = o.Started.Add(73 * time.Hour)
	e.w.Tick(context.Background())
	if got, _ := e.st.CertOrder(context.Background(), "u1", "b.uz_le1"); got.State != "failed" || len(e.ca.orders) != 0 {
		t.Fatalf("%+v %d", got, len(e.ca.orders))
	}
	if c := e.cert("b.uz_le1"); c.LEState != "failed" {
		t.Fatalf("%+v", c)
	}
}

func TestRefusalsBackOffThenFail(t *testing.T) {
	e := newEnv(t)
	e.order(t, "c.uz_le1", "c.uz", "")
	refusal := &acme.Error{Msg: "429 rate limited"}
	e.ca.fail = []error{refusal, refusal, refusal, refusal, refusal, refusal, refusal}
	for i, wait := range refusalBackoff {
		e.w.Tick(context.Background())
		got, _ := e.st.CertOrder(context.Background(), "u1", "c.uz_le1")
		if got.State != "pending" || got.Attempts != i+1 {
			t.Fatalf("after refusal %d: %+v", i+1, got)
		}
		e.w.Tick(context.Background()) // not due yet
		if len(e.ca.orders) != i+1 {
			t.Fatalf("asked again before %v", wait)
		}
		e.clock = e.clock.Add(wait)
	}
	e.w.Tick(context.Background())
	got, _ := e.st.CertOrder(context.Background(), "u1", "c.uz_le1")
	if got.State != "failed" || got.Attempts != 6 || !strings.Contains(got.Error, "rate limited") {
		t.Fatalf("%+v", got)
	}
}

func TestInstallFailureRetriesBeforeReordering(t *testing.T) {
	e := newEnv(t)
	e.order(t, "d.uz_le1", "d.uz", "")
	e.node.failN = 2 // two failures, the third try works
	e.w.Tick(context.Background())
	if len(e.ca.orders) != 1 || e.node.installed["u1/d.uz_le1"] == "" {
		t.Fatalf("%d orders, %v", len(e.ca.orders), e.node.installed)
	}
	e2 := newEnv(t)
	e2.order(t, "d.uz_le1", "d.uz", "")
	e2.node.failN = 3
	e2.w.Tick(context.Background())
	if got, _ := e2.st.CertOrder(context.Background(), "u1", "d.uz_le1"); got.State != "pending" || got.NextAt <= e2.clock.Unix() {
		t.Fatalf("%+v", got)
	}
}

func TestRenewal(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.order(t, "a.uz_le1", "a.uz www.a.uz", "a.uz")
	e.w.Tick(ctx) // issued, ends 2027-03-16
	e.clock = time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	e.w.Tick(ctx)
	if len(e.ca.orders) != 1 {
		t.Fatal("renewed 43 days early")
	}
	e.clock = time.Date(2027, 2, 20, 0, 0, 0, 0, time.UTC)
	e.w.Tick(ctx) // starts the renewal (with the real clock) ...
	e.clock = time.Now().Add(time.Minute)
	e.w.Tick(ctx) // ... and runs it
	if len(e.ca.orders) != 2 || strings.Join(e.ca.orders[1], " ") != "a.uz www.a.uz" {
		t.Fatalf("%v", e.ca.orders)
	}
	if len(e.used) != 1 {
		t.Error("a renewal switched the site again (the files are replaced in place)")
	}
}

func TestHTTPProbe(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.StripPrefix("/.well-known/acme-challenge/", http.FileServer(http.Dir(dir))))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	probe := HTTPProbe(acme.Webroot{Dir: dir}, nil)
	if err := probe(context.Background(), u.Host); err != nil {
		t.Fatal(err)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Error("probe file left")
	}
	// another server answers the name
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("hello")) }))
	defer other.Close()
	u2, _ := url.Parse(other.URL)
	if err := probe(context.Background(), u2.Host); err == nil {
		t.Error("another server's answer accepted")
	}
}
