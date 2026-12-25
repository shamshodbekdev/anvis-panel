package ispmgr

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

// The proxy's own unix socket: X-Real-IP is believed only from a peer running as the
// proxy's user; another local program there is "unix", whatever it says.
func TestProxySocketBelievesOnlyTheProxysUser(t *testing.T) {
	for _, c := range []struct {
		name string
		uid  int
		want string
	}{
		{"the proxy's user", os.Getuid(), "198.51.100.7"},
		{"another user", os.Getuid() + 1, "unix"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := NewServer(fakeAuth{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			got := make(chan string, 1)
			s.HandlePublic("ip", func(ctx context.Context, _ *Call) (*Doc, error) { got <- ClientIP(ctx); return Done("ip"), nil })
			sock := filepath.Join(t.TempDir(), "http.sock")
			l, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			srv := &http.Server{Handler: s, ConnContext: ProxyConnContext(c.uid)}
			go func() { _ = srv.Serve(l) }()
			defer srv.Close()
			client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			}}}
			req, _ := http.NewRequest(http.MethodGet, "http://panel/ispmgr?func=ip&out=json", nil)
			req.Header.Set("X-Real-IP", "198.51.100.7")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if ip := <-got; ip != c.want {
				t.Fatalf("%q, want %q", ip, c.want)
			}
		})
	}
}

// A TCP connection is never the proxy socket's, even from loopback once the trusted list is
// empty (anvisd with a proxy socket): a local program cannot name another address.
func TestEmptyTrustListIgnoresLoopbackHeaders(t *testing.T) {
	s := NewServer(fakeAuth{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.TrustedProxies = []netip.Prefix{}
	got := ""
	s.HandlePublic("ip", func(ctx context.Context, _ *Call) (*Doc, error) { got = ClientIP(ctx); return Done("ip"), nil })
	r := httptest.NewRequest(http.MethodGet, "/ispmgr?func=ip&out=json", nil)
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set("X-Real-IP", "198.51.100.7")
	s.ServeHTTP(httptest.NewRecorder(), r)
	if got != "127.0.0.1" {
		t.Fatalf("%q", got)
	}
}
