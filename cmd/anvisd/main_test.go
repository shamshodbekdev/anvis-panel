package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/ispfuncs"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func TestListenMustBeLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:1600":    true,
		"[::1]:1600":        true,
		"0.0.0.0:1600":      false,
		"203.0.113.10:1600": false, // TEST-NET-3 (RFC 5737)
		":1600":             false,
		"localhost:1600":    false, // names are not trusted to resolve to loopback
	} {
		t.Setenv("ANVIS_LISTEN", addr)
		t.Setenv("ANVIS_ALLOW_PUBLIC_LISTEN", "")
		_, err := loadConfig()
		if (err == nil) != ok {
			t.Errorf("%s: err=%v, want ok=%v", addr, err, ok)
		}
	}
	t.Setenv("ANVIS_LISTEN", "0.0.0.0:1600")
	t.Setenv("ANVIS_ALLOW_PUBLIC_LISTEN", "1")
	if _, err := loadConfig(); err != nil {
		t.Fatalf("explicit opt-in refused: %v", err)
	}
}

func TestBadLogLevel(t *testing.T) {
	t.Setenv("ANVIS_LISTEN", "127.0.0.1:1600")
	t.Setenv("ANVIS_LOG_LEVEL", "loud")
	if _, err := loadConfig(); err == nil {
		t.Fatal("accepted a bad log level")
	}
}

func testMux() http.Handler {
	st, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		panic(err)
	}
	return newMux(slog.New(slog.NewTextHandler(io.Discard, nil)), st, ispfuncs.NewPHPInventory())
}

func TestHealthz(t *testing.T) {
	w := httptest.NewRecorder()
	testMux().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestIspmgrDeniesUnknownLogins(t *testing.T) {
	form := url.Values{"func": {"user"}, "out": {"json"}, "authinfo": {"root:anything"}}
	r := httptest.NewRequest(http.MethodPost, "/ispmgr", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	testMux().ServeHTTP(w, r)
	// refused as "auth" — not "missed": the function list is not revealed anonymously
	if !strings.Contains(w.Body.String(), `"$type":"auth"`) {
		t.Fatalf("expected an auth refusal, got %s", w.Body)
	}
}
