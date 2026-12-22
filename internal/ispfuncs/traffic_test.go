package ispfuncs

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func (f *fakeAgent) WebTraffic(_ context.Context) (agent.Traffic, error) {
	if err := f.note("web.traffic", ""); err != nil {
		return agent.Traffic{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t := agent.Traffic{Hosts: f.traffic, RotateError: f.trafficErr}
	f.traffic, f.trafficErr = nil, ""
	return t, nil
}

// The sites' traffic goes to their accounts' month; the user list shows this month's, in MiB.
func TestTrafficInTheUserList(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	e.funcs.Now = func() time.Time { return now }
	if err := e.st.CreateSite(ctx, store.Site{Name: "traffic.example.uz", Account: "uxs1", Aliases: []string{"www.traffic.example.uz"}}); err != nil {
		t.Fatal(err)
	}
	used := func() string {
		t.Helper()
		d := e.call(t, admin(), "user", url.Values{})
		v, _, _ := field(byName(d.Elem, "name")["uxs1"], "traff_used")
		return v
	}
	if got := used(); got != "0" {
		t.Fatalf("before any traffic: %q", got)
	}
	e.agent.traffic = map[string]int64{"traffic.example.uz": 3 << 20, "www.traffic.example.uz": 1<<20 + 5, "nosuch.example.uz": 7}
	unknown, err := e.funcs.CollectTraffic(ctx)
	if err != nil || len(unknown) != 1 || unknown[0] != "nosuch.example.uz" {
		t.Fatal(unknown, err)
	}
	if got := used(); got != "4" {
		t.Fatalf("traff_used %q, want 4 (MiB, whole)", got)
	}
	// the account's own usage page says the same
	d := e.call(t, admin(), "userstat", url.Values{"su": {"uxs1"}})
	var traffic string
	for _, r := range d.Elem {
		if _, k, _ := field(r, "name"); k == "limit_traff" {
			traffic, _, _ = field(r, "usages_used")
		}
	}
	if traffic != "4" {
		t.Fatalf("userstat Traffic %q, want 4", traffic)
	}
	// nothing new: nothing added
	if _, err := e.funcs.CollectTraffic(ctx); err != nil {
		t.Fatal(err)
	}
	// the node could not start a new log: what it counted is kept, the error reported
	e.agent.traffic, e.agent.trafficErr = map[string]int64{"traffic.example.uz": 1 << 20}, "permission denied"
	if _, err := e.funcs.CollectTraffic(ctx); err == nil {
		t.Fatal("the rotation error is not reported")
	}
	if got := used(); got != "5" {
		t.Fatalf("counted traffic lost with the rotation error: %q", got)
	}
	// a new month starts from nothing
	now = now.Add(2 * time.Hour)
	if got := used(); got != "0" {
		t.Fatalf("new month: %q", got)
	}
}
