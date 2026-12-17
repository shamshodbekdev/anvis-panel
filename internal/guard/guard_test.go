package guard

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

type fakeAgent struct{ next agent.GuardUsage }

func (f *fakeAgent) GuardUsage(_ context.Context, names []string) (agent.GuardUsage, error) {
	return f.next, nil
}

func TestProperties(t *testing.T) {
	l := LimitsOf(store.Limits{"limit_cl_cpu": "50", "limit_cl_pmem": "512", "limit_cl_io": "512", "limit_cl_nproc": "30",
		"limit_cl_maxentryprocs": "8"})
	want := []string{"CPUQuota=50%", "MemoryMax=512M", "MemoryHigh=460M", "MemorySwapMax=0",
		"IOReadBandwidthMax=/var/www 512K", "IOWriteBandwidthMax=/var/www 512K", "TasksMax=30", "pm.max_children=8"}
	if got := l.Properties("/var/www"); !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	if got := LimitsOf(store.Limits{"limit_cl_cpu": "", "limit_cl_pmem": "-1"}).Properties("/var/www"); len(got) != 0 {
		t.Fatal("no limits, no properties", got)
	}
}

func TestSamplerRatesAndLimits(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, a := range []store.Account{
		{Name: "u1", Level: 16, Active: true, Limits: store.Limits{"limit_cl_cpu": "50", "limit_cl_pmem": "512", "limit_cl_nproc": "3"}},
		{Name: "u2", Level: 16, Active: true, Limits: store.Limits{}},
		{Name: "r1", Level: 24, Active: true, Limits: store.Limits{}},
	} {
		if err := st.CreateAccount(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Unix(1_800_000_000, 0)
	fa := &fakeAgent{}
	s := &Sampler{Store: st, Agent: fa, Now: func() time.Time { return now }}
	fa.next = agent.GuardUsage{ClockTicks: 100, Accounts: map[string]agent.GuardCounters{
		"u1": {Procs: 2, RSSKB: 100 * 1024, Ticks: 1000, ReadBytes: 0, WriteBytes: 0},
		"u2": {Procs: 1, RSSKB: 1024, Ticks: 50},
	}}
	if err := s.Sample(ctx); err != nil {
		t.Fatal(err)
	}
	g, _ := st.GuardLatest(ctx, "u1")
	if g.CPU != 0 || g.MemMB != 100 || g.Procs != 2 || g.Over != "" {
		t.Fatalf("first sample (no rate yet): %+v", g)
	}
	// a minute later: 4800 ticks = 48 s of CPU in 60 s = 80% of a core; 600 MB; 4 processes
	now = now.Add(time.Minute)
	fa.next.Accounts["u1"] = agent.GuardCounters{Procs: 4, RSSKB: 600 * 1024, Ticks: 5800, ReadBytes: 60 * 1024 * 10, WriteBytes: 0}
	fa.next.Accounts["u2"] = agent.GuardCounters{Procs: 1, RSSKB: 1024, Ticks: 20} // went down: a process ended
	if err := s.Sample(ctx); err != nil {
		t.Fatal(err)
	}
	g, _ = st.GuardLatest(ctx, "u1")
	if g.CPU != 80 || g.MemMB != 600 || g.Procs != 4 || g.IOKBs != 10 || g.Over != "cpu,pmem,nproc" {
		t.Fatalf("%+v", g)
	}
	if g2, _ := st.GuardLatest(ctx, "u2"); g2.CPU != 0 || g2.Over != "" {
		t.Fatalf("a counter that went down: %+v", g2)
	}
	if _, err := st.GuardLatest(ctx, "r1"); err == nil {
		t.Fatal("a reseller sampled")
	}
	// a week later the old samples are gone
	now = now.Add(Keep + time.Hour)
	if err := s.Sample(ctx); err != nil {
		t.Fatal(err)
	}
	if h, _ := st.GuardHistory(ctx, "u1", 0); len(h) != 1 {
		t.Fatal("samples older than a week kept", len(h))
	}
}
