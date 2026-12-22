package ispfuncs

import (
	"context"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
)

// TrafficAgent hands over the sites' traffic (agent web.traffic).
type TrafficAgent interface {
	WebTraffic(ctx context.Context) (agent.Traffic, error)
}

// trafficMonth is the calendar month (UTC) traffic is counted in.
func (f *Funcs) trafficMonth() string { return f.now().UTC().Format("2006-01") }

// CollectTraffic adds what the node logged since the last call to the sites' accounts, in
// this month. It returns the server names that are no site (or nil).
func (f *Funcs) CollectTraffic(ctx context.Context) ([]string, error) {
	ta, ok := f.Agent.(TrafficAgent)
	if !ok || f.Agent == nil {
		return nil, nil
	}
	tr, err := ta.WebTraffic(ctx)
	if err != nil || len(tr.Hosts) == 0 {
		return nil, err
	}
	return f.Store.AddTraffic(ctx, f.trafficMonth(), tr.Hosts)
}
