package ispmgr

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	docker, _ := ParseProxies("172.17.0.1, 10.0.0.0/8")
	for _, c := range []struct {
		peer, realIP, xff string
		trusted           bool
		want              string
	}{
		{"203.0.113.5:4000", "", "", false, "203.0.113.5"},
		{"203.0.113.5:4000", "198.51.100.1", "198.51.100.2", false, "203.0.113.5"}, // not a proxy: headers ignored
		{"127.0.0.1:4000", "198.51.100.1", "", false, "198.51.100.1"},
		{"127.0.0.1:4000", "", "1.1.1.1, 198.51.100.2", false, "198.51.100.2"}, // the entry the proxy added
		{"127.0.0.1:4000", "garbage", "", false, "127.0.0.1"},
		{"[::1]:4000", "2001:db8::1", "", false, "2001:db8::1"},
		{"[::ffff:127.0.0.1]:4000", "198.51.100.1", "", false, "198.51.100.1"},
		{"172.17.0.1:4000", "198.51.100.9", "", true, "198.51.100.9"},
		{"10.1.2.3:4000", "198.51.100.9", "", true, "198.51.100.9"},
		{"127.0.0.1:4000", "198.51.100.9", "", true, "127.0.0.1"}, // the list replaces loopback
	} {
		r := httptest.NewRequest(http.MethodGet, "/ispmgr", nil)
		r.RemoteAddr = c.peer
		if c.realIP != "" {
			r.Header.Set("X-Real-IP", c.realIP)
		}
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		trusted := LoopbackProxies
		if c.trusted {
			trusted = docker
		}
		if got := clientIP(r, trusted); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
	if _, err := ParseProxies("10.0.0.0/8, nonsense"); err == nil {
		t.Error("nonsense parsed")
	}
	if p, err := ParseProxies(""); err != nil || len(p) != 0 {
		t.Error(p, err)
	}
}

func TestClientIPReachesHandlers(t *testing.T) {
	s := NewServer(fakeAuth{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	got := ""
	s.HandlePublic("ip", func(ctx context.Context, c *Call) (*Doc, error) { got = ClientIP(ctx); return Done("ip"), nil })
	r := httptest.NewRequest(http.MethodGet, "/ispmgr?func=ip&out=json", nil)
	r.RemoteAddr = "127.0.0.1:5555"
	r.Header.Set("X-Real-IP", "198.51.100.7")
	s.ServeHTTP(httptest.NewRecorder(), r)
	if got != "198.51.100.7" {
		t.Fatalf("%q", got)
	}
	if ClientIP(context.Background()) != "" {
		t.Error("an address outside a request")
	}
}
