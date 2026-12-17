package store

import (
	"context"
	"errors"
	"testing"
)

func TestGuardSamples(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	if _, err := st.GuardLatest(ctx, "u1"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := st.AddGuardSamples(ctx, []GuardSample{
		{Account: "u1", At: 60, CPU: 10, MemMB: 100, Procs: 3},
		{Account: "u1", At: 120, CPU: 80, MemMB: 600, Procs: 5, Over: "cpu,pmem"},
		{Account: "u1", At: 180, CPU: 20, MemMB: 200, Procs: 4, IOKBs: 7},
		{Account: "u2", At: 180, CPU: 1, MemMB: 10, Procs: 1},
	}); err != nil {
		t.Fatal(err)
	}
	g, err := st.GuardLatest(ctx, "u1")
	if err != nil || g.At != 180 || g.CPU != 20 {
		t.Fatal(g, err)
	}
	h, _ := st.GuardHistory(ctx, "u1", 100)
	if len(h) != 2 || h[0].At != 120 || h[0].Over != "cpu,pmem" {
		t.Fatal(h)
	}
	sum, err := st.GuardSummaries(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	u1 := sum["u1"]
	if u1.MaxCPU != 80 || u1.MaxMemMB != 600 || u1.MaxProcs != 5 || u1.MaxIOKBs != 7 || u1.Samples != 3 || u1.OverLimits != 1 || u1.Latest.At != 180 {
		t.Fatalf("%+v", u1)
	}
	if sum["u2"].Samples != 1 {
		t.Fatal(sum["u2"])
	}
	if err := st.PruneGuardSamples(ctx, 150); err != nil {
		t.Fatal(err)
	}
	if h, _ := st.GuardHistory(ctx, "u1", 0); len(h) != 1 {
		t.Fatal("old samples kept", h)
	}
}
