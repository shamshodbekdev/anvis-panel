package store

import (
	"context"
	"errors"
	"testing"
)

func TestMailWrites(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	if err := st.CreateMailDomain(ctx, MailDomain{Name: "x.uz", Account: "u1", Active: true,
		Options: map[string]string{"defaction": "ignore"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateMailDomain(ctx, MailDomain{Name: "x.uz", Account: "u2"}); !errors.Is(err, ErrExists) {
		t.Fatalf("taken name: %v", err)
	}
	d, err := st.MailDomain(ctx, "x.uz")
	if err != nil || d.Account != "u1" || d.Options["defaction"] != "ignore" || !d.Active {
		t.Fatalf("%+v %v", d, err)
	}
	box := Mailbox{Domain: "x.uz", Name: "box", MaxSizeMB: 100, Active: true, Hash: "{CRAM-MD5}aa", Keep: true,
		Aliases: []string{"sales"}, Forwards: []string{"e@example.com"}}
	if err := st.PutMailbox(ctx, box); err != nil {
		t.Fatal(err)
	}
	got, account, err := st.Mailbox(ctx, "box@x.uz")
	if err != nil || account != "u1" || got.Hash != "{CRAM-MD5}aa" || !got.Keep || got.Aliases[0] != "sales" ||
		got.Forwards[0] != "e@example.com" || got.MaxSizeMB != 100 {
		t.Fatalf("%+v %s %v", got, account, err)
	}
	// another mailbox may not take its address or alias; it may change itself
	for _, b := range []Mailbox{{Domain: "x.uz", Name: "sales"}, {Domain: "x.uz", Name: "other", Aliases: []string{"box"}},
		{Domain: "x.uz", Name: "other", Aliases: []string{"sales"}}} {
		if err := st.PutMailbox(ctx, b); !errors.Is(err, ErrExists) {
			t.Errorf("%+v: %v", b, err)
		}
	}
	box.Aliases, box.Keep = []string{"sales", "info"}, false
	if err := st.PutMailbox(ctx, box); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.CountMailboxes(ctx, "u1"); n != 1 {
		t.Errorf("count %d", n)
	}
	if n, _ := st.CountMailDomains(ctx, "u1"); n != 1 {
		t.Errorf("domains %d", n)
	}
	d.Active, d.Options["defaction"] = false, "error"
	if err := st.UpdateMailDomain(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteMailbox(ctx, "box@x.uz"); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteMailbox(ctx, "box@x.uz"); !errors.Is(err, ErrNotFound) {
		t.Errorf("again: %v", err)
	}
	_ = st.PutMailbox(ctx, Mailbox{Domain: "x.uz", Name: "b2"})
	if err := st.DeleteMailDomain(ctx, "x.uz"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.Mailbox(ctx, "b2@x.uz"); !errors.Is(err, ErrNotFound) {
		t.Errorf("mailboxes go with the domain: %v", err)
	}
}
