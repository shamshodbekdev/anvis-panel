package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestSnapshotFile(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "anvis.db")
	st, err := Open(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetMeta(ctx, "panel.name", "Before"); err != nil {
		t.Fatal(err)
	}
	// taken while the store is open (the panel keeps running during a backup)
	dest := filepath.Join(dir, "copy.db")
	v, err := SnapshotFile(ctx, src, dest)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := SchemaVersion(ctx, src)
	if v == "" || v != want {
		t.Fatalf("schema version %q, source %q", v, want)
	}
	if err := st.SetMeta(ctx, "panel.name", "After"); err != nil {
		t.Fatal(err)
	}
	cp, err := Open(ctx, dest)
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	if got := cp.Meta(ctx, "panel.name"); got != "Before" {
		t.Fatalf("copy holds %q", got)
	}
	if _, err := SnapshotFile(ctx, src, dest); err == nil {
		t.Fatal("an existing file must not be overwritten")
	}
	if _, err := SnapshotFile(ctx, filepath.Join(dir, "none.db"), filepath.Join(dir, "x.db")); err == nil {
		t.Fatal("a missing source must fail")
	}
}
