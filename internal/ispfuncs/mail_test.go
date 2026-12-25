package ispfuncs

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/shamshodbekdev/anvis-panel/internal/pwhash"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// The mobile panel's calls (su=<account>), as internal/panel/services.go makes them.
func TestMailAsTheMobilePanelCallsIt(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	su := func(fn string, v url.Values) doc {
		t.Helper()
		if v == nil {
			v = url.Values{}
		}
		v.Set("su", "uxs1")
		return e.call(t, admin(), fn, v)
	}
	// the form first, its values sent back with the name (mailDomainCreate)
	form := su("emaildomain.edit", nil)
	if form.Error != nil {
		t.Fatalf("%+v", form.Error)
	}
	if d := su("emaildomain.edit", url.Values{"sok": {"ok"}, "name": {"Mail.UZ"}, "defaction": {"ignore"},
		"dkim": {"on"}, "dmarc": {"on"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	md := e.agent.mail["mail.uz"]
	if md.Account != "uxs1" || md.Catchall != "/dev/null" || md.Suspended {
		t.Fatalf("%+v", md)
	}
	if d, _ := e.st.MailDomain(ctx, "mail.uz"); !strings.HasPrefix(d.Options["dkim_txt"], "v=DKIM1") {
		t.Errorf("dkim record not kept: %v", d.Options)
	}
	// the form shows the record to publish
	if v, _, _ := field(su("emaildomain.edit", url.Values{"elid": {"mail.uz"}}).raw, "dkim_txt"); !strings.HasPrefix(v, "v=DKIM1") {
		t.Errorf("form dkim_txt: %q", v)
	}
	if d := su("emaildomain.edit", url.Values{"sok": {"ok"}, "name": {"mail.uz"}}); errOf(d) != "exists/emaildomain" {
		t.Errorf("twice: %s", errOf(d))
	}

	// mailboxCreate
	if d := su("email.edit", url.Values{"sok": {"ok"}, "name": {"info"}, "domainname": {"mail.uz"},
		"passwd": {"Secret-pw-1"}, "confirm": {"Secret-pw-1"}, "maxsize": {"500"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	b := e.agent.boxes["info@mail.uz"]
	if b.Hash != pwhash.CRAMMD5("Secret-pw-1") || b.QuotaMB != 500 || b.Suspended || !b.Keep || b.Account != "uxs1" {
		t.Fatalf("%+v", b)
	}
	list := su("email", nil)
	if len(list.Elem) != 1 || !strings.Contains(string(list.Elem[0]["name"]), "info@mail.uz") ||
		!strings.Contains(string(list.Elem[0]["size_total"]), "500") || !strings.Contains(string(list.Elem[0]["size_used"]), "0") {
		t.Fatalf("%+v", list.Elem)
	}
	// mailboxPassword: elid + passwd + confirm, nothing else changes
	if d := su("email.edit", url.Values{"sok": {"ok"}, "elid": {"info@mail.uz"}, "passwd": {"Other-pw-2"},
		"confirm": {"Other-pw-2"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if b := e.agent.boxes["info@mail.uz"]; b.Hash != pwhash.CRAMMD5("Other-pw-2") || b.QuotaMB != 500 {
		t.Errorf("%+v", b)
	}
	// aliases and forwards, as the old panel's form takes them
	if d := su("email.edit", url.Values{"sok": {"ok"}, "elid": {"info@mail.uz"}, "aliases": {"sales help"},
		"forward": {"boss@example.com"}, "dontsave": {"on"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if b := e.agent.boxes["info@mail.uz"]; strings.Join(b.Aliases, ",") != "sales,help" || b.Forwards[0] != "boss@example.com" || b.Keep {
		t.Errorf("%+v", b)
	}
	// mailboxDelete, mailDomainDelete
	if d := su("email.delete", url.Values{"elid": {"info@mail.uz"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if _, ok := e.agent.boxes["info@mail.uz"]; ok {
		t.Error("mailbox still on the node")
	}
	if d := su("emaildomain.delete", url.Values{"elid": {"mail.uz"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if _, ok := e.agent.mail["mail.uz"]; ok {
		t.Error("domain still on the node")
	}
}

func TestMailChecks(t *testing.T) {
	e := newWriteEnv(t)
	ctx := context.Background()
	u := "uxs1:uxs1 pw"
	ok := func(fn string, v url.Values) {
		t.Helper()
		v.Set("sok", "ok")
		if d := e.call(t, u, fn, v); d.Error != nil {
			t.Fatalf("%s: %+v", fn, d.Error)
		}
	}
	ok("emaildomain.edit", url.Values{"name": {"x.uz"}})
	ok("email.edit", url.Values{"name": {"a"}, "domainname": {"x.uz"}, "passwd": {"pw-123456"}})
	for _, tc := range []struct {
		fn   string
		v    url.Values
		want string
	}{
		{"emaildomain.edit", url.Values{"name": {"not a domain"}}, "value/name"},
		{"emaildomain.edit", url.Values{"name": {"y.uz"}, "defaction": {"bounce"}}, "value/defaction"},
		{"emaildomain.edit", url.Values{"name": {"y.uz"}, "defaction": {"redir_email"}, "redirval": {"nope"}}, "value/redirval"},
		{"email.edit", url.Values{"name": {"b"}, "domainname": {"other.uz"}, "passwd": {"Long-pw-x"}}, "value/domainname"},
		{"email.edit", url.Values{"name": {"B c"}, "domainname": {"x.uz"}, "passwd": {"Long-pw-x"}}, "value/name"},
		{"email.edit", url.Values{"name": {"b"}, "domainname": {"x.uz"}}, "value/passwd"},
		{"email.edit", url.Values{"name": {"b"}, "domainname": {"x.uz"}, "passwd": {"Long-pw-x"}, "confirm": {"y"}}, "value/confirm"},
		{"email.edit", url.Values{"name": {"b"}, "domainname": {"x.uz"}, "passwd": {"Long-pw-x"}, "aliases": {"a"}}, "exists/email"},
		{"email.edit", url.Values{"name": {"b"}, "domainname": {"x.uz"}, "passwd": {"Long-pw-x"}, "aliases": {"bad alias!"}}, "value/aliases"},
		{"email.edit", url.Values{"name": {"b"}, "domainname": {"x.uz"}, "passwd": {"Long-pw-x"}, "forward": {"x@"}}, "value/forward"},
		{"email.edit", url.Values{"name": {"a"}, "domainname": {"x.uz"}, "passwd": {"Long-pw-x"}}, "exists/email"},
		{"email.edit", url.Values{"name": {"b"}, "domainname": {"x.uz"}, "passwd": {"Long-pw-x"}, "maxsize": {"-1"}}, "value/maxsize"},
	} {
		tc.v.Set("sok", "ok")
		if d := e.call(t, u, tc.fn, tc.v); errOf(d) != tc.want {
			t.Errorf("%s %v: %s, want %s", tc.fn, tc.v, errOf(d), tc.want)
		}
	}
	// another account's domain and mailbox are invisible
	e.agent.users["uxs2"].locked = false
	if _, err := e.st.UpdateAccount(ctx, "uxs2", func(a *store.Account) error { a.Active = true; return nil }); err != nil {
		t.Fatal(err)
	}
	for fn, v := range map[string]url.Values{
		"emaildomain.delete": {"elid": {"x.uz"}}, "email.delete": {"elid": {"a@x.uz"}},
		"email.suspend": {"elid": {"a@x.uz"}},
	} {
		if d := e.call(t, "uxs2:uxs2 pw", fn, v); errOf(d) != "missed/elid" {
			t.Errorf("%s by another account: %s", fn, errOf(d))
		}
	}
	// limits
	_, _ = e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error {
		a.Limits["limit_emails"], a.Limits["limit_emaildomains"] = "1", "1"
		return nil
	})
	if d := e.call(t, u, "email.edit", url.Values{"sok": {"ok"}, "name": {"b"}, "domainname": {"x.uz"},
		"passwd": {"Long-pw-x"}}); errOf(d) != "limit/limit_emails" {
		t.Errorf("mailbox limit: %s", errOf(d))
	}
	if d := e.call(t, u, "emaildomain.edit", url.Values{"sok": {"ok"}, "name": {"y.uz"}}); errOf(d) != "limit/limit_emaildomains" {
		t.Errorf("domain limit: %s", errOf(d))
	}
	// an agent failure leaves nothing behind
	e.agent.failNext = "mail.box.set:failed"
	_, _ = e.st.UpdateAccount(ctx, "uxs1", func(a *store.Account) error { a.Limits["limit_emails"] = ""; return nil })
	if d := e.call(t, u, "email.edit", url.Values{"sok": {"ok"}, "name": {"c"}, "domainname": {"x.uz"},
		"passwd": {"Long-pw-x"}}); d.Error == nil {
		t.Fatal("agent failure ignored")
	}
	if _, _, err := e.st.Mailbox(ctx, "c@x.uz"); err == nil {
		t.Error("record left after the node refused")
	}
}

func TestMailFollowsSuspensions(t *testing.T) {
	e := newWriteEnv(t)
	u := "uxs1:uxs1 pw"
	e.call(t, u, "emaildomain.edit", url.Values{"sok": {"ok"}, "name": {"x.uz"}})
	e.call(t, u, "email.edit", url.Values{"sok": {"ok"}, "name": {"a"}, "domainname": {"x.uz"}, "passwd": {"Mail-pw-1"}})
	e.call(t, u, "email.edit", url.Values{"sok": {"ok"}, "name": {"b"}, "domainname": {"x.uz"}, "passwd": {"Mail-pw-2"}})
	susp := func(addr string) bool { return e.agent.boxes[addr].Suspended }

	e.call(t, u, "email.suspend", url.Values{"elid": {"a@x.uz"}})
	if !susp("a@x.uz") || susp("b@x.uz") {
		t.Fatal("mailbox suspension")
	}
	e.call(t, u, "emaildomain.suspend", url.Values{"elid": {"x.uz"}})
	if !e.agent.mail["x.uz"].Suspended || !susp("b@x.uz") {
		t.Fatal("domain suspension does not reach its mailboxes")
	}
	e.call(t, u, "emaildomain.resume", url.Values{"elid": {"x.uz"}})
	if susp("b@x.uz") || !susp("a@x.uz") {
		t.Fatal("domain resume must keep the mailbox's own suspension")
	}
	// the account's suspension reaches all of it, and its resume brings back what was on
	e.call(t, admin(), "user.suspend", url.Values{"elid": {"uxs1"}})
	if !e.agent.mail["x.uz"].Suspended || !susp("b@x.uz") {
		t.Fatal("account suspension does not reach mail")
	}
	e.call(t, admin(), "user.resume", url.Values{"elid": {"uxs1"}})
	if e.agent.mail["x.uz"].Suspended || susp("b@x.uz") || !susp("a@x.uz") {
		t.Fatalf("after resume: %+v %+v", e.agent.mail["x.uz"], e.agent.boxes)
	}
	e.call(t, u, "email.resume", url.Values{"elid": {"a@x.uz"}})
	if susp("a@x.uz") || e.agent.boxes["a@x.uz"].Hash != pwhash.CRAMMD5("Mail-pw-1") {
		t.Fatal("resume must write the kept hash back")
	}
	// deleting the account takes its mail first (its database and zone, from the
	// fixture, are other milestones' and go first here)
	_, _ = e.st.DeleteDatabase(context.Background(), "MySQL", "uxs1_wp")
	_, _ = e.st.DB().Exec(`DELETE FROM dns_domains WHERE account = 'uxs1'`)
	if d := e.call(t, admin(), "user.delete", url.Values{"elid": {"uxs1"}}); d.Error != nil {
		t.Fatalf("%+v", d.Error)
	}
	if len(e.agent.mail) != 0 || len(e.agent.boxes) != 0 {
		t.Errorf("mail left on the node: %v %v", e.agent.mail, e.agent.boxes)
	}
}
