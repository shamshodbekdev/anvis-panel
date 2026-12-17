package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

func TestImportCronJobs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "u1"), []byte("## d\n*/5 * * * *\tsecret-looking --token x\n61 * * * *\tbad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sn := &store.Snapshot{Accounts: []store.Account{{Name: "u1", Level: 16}}}
	var out bytes.Buffer
	if err := cronJobs(sn, dir, &out); err != nil {
		t.Fatal(err)
	}
	if len(sn.CronJobs) != 1 || sn.CronJobs[0].Description != "d" {
		t.Fatalf("%+v", sn.CronJobs)
	}
	if !strings.Contains(out.String(), "1 line(s)") || strings.Contains(out.String(), "token") {
		t.Errorf("only counts are printed: %q", out.String())
	}
	out.Reset()
	if err := cronJobs(&store.Snapshot{}, filepath.Join(dir, "missing"), &out); err != nil || !strings.Contains(out.String(), "skipped") {
		t.Errorf("%v %q", err, out.String())
	}
	if err := cronJobs(&store.Snapshot{}, "", &out); err != nil {
		t.Error(err)
	}
}
