package store

import (
	"context"
	"errors"
	"testing"
)

func TestCronJobs(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	a, err := st.CreateCronJob(ctx, CronJob{Account: "u1", Schedule: "*/5 * * * *", Command: "php x.php", Description: "d", Active: true})
	if err != nil || a.ID == 0 {
		t.Fatal(a, err)
	}
	b, _ := st.CreateCronJob(ctx, CronJob{Account: "u1", Schedule: "@daily", Command: "true"})
	_, _ = st.CreateCronJob(ctx, CronJob{Account: "u2", Schedule: "@daily", Command: "other"})
	if b.ID <= a.ID {
		t.Fatal("ids do not grow", a.ID, b.ID)
	}
	b.Active, b.Command = true, "false"
	if err := st.UpdateCronJob(ctx, b); err != nil {
		t.Fatal(err)
	}
	jobs, err := st.CronJobs(ctx, "u1")
	if err != nil || len(jobs) != 2 || jobs[0] != a || jobs[1] != b {
		t.Fatalf("%+v %v", jobs, err)
	}
	if got, err := st.CronJob(ctx, b.ID); err != nil || got != b {
		t.Fatal(got, err)
	}
	if n, _ := st.CountCronJobs(ctx, "u1"); n != 2 {
		t.Error(n)
	}
	if err := st.DeleteCronJob(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CronJob(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	if err := st.DeleteCronJob(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Error("deleted twice:", err)
	}
	if err := st.UpdateCronJob(ctx, a); !errors.Is(err, ErrNotFound) {
		t.Error("updated a deleted job:", err)
	}
	// an account's deletion takes its jobs, not another's
	if _, err := st.DeleteAccount(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CountCronJobs(ctx, "u1"); n != 0 {
		t.Error("jobs outlived their account:", n)
	}
	if n, _ := st.CountCronJobs(ctx, "u2"); n != 1 {
		t.Error("another account's job went:", n)
	}
	// an import replaces them
	if err := st.ReplaceSnapshot(ctx, &Snapshot{Source: "t", CronJobs: []CronJob{
		{Account: "u3", Schedule: "0 0 * * 1", Command: "c", Description: "weekly", Active: false}}}); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CountCronJobs(ctx, "u2"); n != 0 {
		t.Error("an import kept old jobs")
	}
	jobs, _ = st.CronJobs(ctx, "u3")
	if len(jobs) != 1 || jobs[0].Active || jobs[0].Description != "weekly" {
		t.Fatalf("%+v", jobs)
	}
}
