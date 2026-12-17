// Package guard is AnvisGuard's observe mode in the panel: it samples every hosting
// account's processes once a minute through the agent, turns the counters into rates,
// compares them with the account's plan and stores the result. Nothing is limited:
// the report says what enforcement (docs/ANVISGUARD.md) would do.
package guard

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// Agent reads the accounts' process counters.
type Agent interface {
	GuardUsage(ctx context.Context, accounts []string) (agent.GuardUsage, error)
}

// Keep is how long samples stay.
const Keep = 7 * 24 * time.Hour

// Limits are the plan limits AnvisGuard enforces (0 = none).
type Limits struct {
	CPU     float64 // % of one core (limit_cl_cpu)
	MemMB   float64 // resident memory (limit_cl_pmem)
	Procs   int     // processes (limit_cl_nproc)
	IOKBs   float64 // storage KB/s (limit_cl_io)
	Entries int     // concurrent PHP requests (limit_cl_maxentryprocs)
}

// LimitsOf reads them from an account's limits.
func LimitsOf(l store.Limits) Limits {
	f := func(k string) float64 {
		v, _ := strconv.ParseFloat(strings.TrimSpace(l[k]), 64)
		if v < 0 {
			return 0
		}
		return v
	}
	return Limits{CPU: f("limit_cl_cpu"), MemMB: f("limit_cl_pmem"), Procs: int(f("limit_cl_nproc")),
		IOKBs: f("limit_cl_io"), Entries: int(f("limit_cl_maxentryprocs"))}
}

// Properties are what enforcement would set on the account's slice
// (anvis-<account>.slice) and its PHP-FPM pool.
func (l Limits) Properties(homeBase string) []string {
	var out []string
	if l.CPU > 0 {
		out = append(out, fmt.Sprintf("CPUQuota=%g%%", l.CPU))
	}
	if l.MemMB > 0 {
		out = append(out, fmt.Sprintf("MemoryMax=%gM", l.MemMB), fmt.Sprintf("MemoryHigh=%gM", float64(int(l.MemMB*0.9))),
			"MemorySwapMax=0")
	}
	if l.IOKBs > 0 {
		out = append(out, fmt.Sprintf("IOReadBandwidthMax=%s %gK", homeBase, l.IOKBs),
			fmt.Sprintf("IOWriteBandwidthMax=%s %gK", homeBase, l.IOKBs))
	}
	if l.Procs > 0 {
		out = append(out, fmt.Sprintf("TasksMax=%d", l.Procs))
	}
	if l.Entries > 0 {
		out = append(out, fmt.Sprintf("pm.max_children=%d", l.Entries))
	}
	return out
}

// Over names the limits a sample is above.
func (l Limits) Over(g store.GuardSample) string {
	var over []string
	if l.CPU > 0 && g.CPU > l.CPU {
		over = append(over, "cpu")
	}
	if l.MemMB > 0 && g.MemMB > l.MemMB {
		over = append(over, "pmem")
	}
	if l.Procs > 0 && g.Procs > l.Procs {
		over = append(over, "nproc")
	}
	if l.IOKBs > 0 && g.IOKBs > l.IOKBs {
		over = append(over, "io")
	}
	return strings.Join(over, ",")
}

type last struct {
	at                  time.Time
	ticks, read, writes uint64
}

// Sampler takes the samples.
type Sampler struct {
	Store *store.Store
	Agent Agent
	Log   *slog.Logger
	Now   func() time.Time

	mu   sync.Mutex
	prev map[string]last
}

func (s *Sampler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// rate: per second between two counters; a counter that went down (processes ended
// and took their counts with them) gives what is known: nothing.
func rate(now, before uint64, secs float64) float64 {
	if now <= before || secs <= 0 {
		return 0
	}
	return float64(now-before) / secs
}

// Sample takes one sample of every active hosting account and stores it.
func (s *Sampler) Sample(ctx context.Context) error {
	// hosting accounts: the levels below resellers' (24)
	accounts, err := s.Store.Accounts(ctx, store.AccountFilter{MaxLevel: 24})
	if err != nil {
		return err
	}
	names := make([]string, 0, len(accounts))
	for _, a := range accounts {
		names = append(names, a.Name)
	}
	sort.Strings(names)
	u, err := s.Agent.GuardUsage(ctx, names)
	if err != nil {
		return err
	}
	now := s.now()
	tck := float64(u.ClockTicks)
	if tck <= 0 {
		tck = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.prev == nil {
		s.prev = map[string]last{}
	}
	var out []store.GuardSample
	for _, a := range accounts {
		c, ok := u.Accounts[a.Name]
		if !ok {
			continue
		}
		g := store.GuardSample{Account: a.Name, At: now.Unix(), MemMB: float64(c.RSSKB) / 1024, Procs: int(c.Procs)}
		if p, ok := s.prev[a.Name]; ok {
			secs := now.Sub(p.at).Seconds()
			g.CPU = rate(c.Ticks, p.ticks, secs) / tck * 100
			g.IOKBs = (rate(c.ReadBytes, p.read, secs) + rate(c.WriteBytes, p.writes, secs)) / 1024
		}
		s.prev[a.Name] = last{at: now, ticks: c.Ticks, read: c.ReadBytes, writes: c.WriteBytes}
		g.Over = LimitsOf(a.Limits).Over(g)
		out = append(out, g)
	}
	if err := s.Store.AddGuardSamples(ctx, out); err != nil {
		return err
	}
	return s.Store.PruneGuardSamples(ctx, now.Add(-Keep).Unix())
}

// Run samples every interval until ctx ends.
func (s *Sampler) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := s.Sample(ctx); err != nil && ctx.Err() == nil && s.Log != nil {
			s.Log.Warn("usage sample failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
