package ispfuncs

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strconv"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/pwhash"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// MailAgent writes the mail server's files on the node.
type MailAgent interface {
	SetMailDomain(ctx context.Context, d agent.MailDomain) error
	RemoveMailDomain(ctx context.Context, account, name string) error
	SetMailbox(ctx context.Context, b agent.Mailbox) error
	RemoveMailbox(ctx context.Context, account, address string) error
	MailDKIM(ctx context.Context, domain string, bits int) (agent.DKIM, error)
}

func (f *Funcs) mailAgent() (MailAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	ma, ok := f.Agent.(MailAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot manage mail"}
	}
	return ma, nil
}

func (f *Funcs) registerMail(srv *ispmgr.Server) {
	srv.Handle("emaildomain.edit", f.emaildomainEdit)
	srv.Handle("emaildomain.delete", f.emaildomainDelete)
	srv.Handle("emaildomain.suspend", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.emaildomainActive(ctx, c, false)
	})
	srv.Handle("emaildomain.resume", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.emaildomainActive(ctx, c, true)
	})
	srv.Handle("email.edit", f.emailEdit)
	srv.Handle("email.delete", f.emailDelete)
	srv.Handle("email.suspend", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.emailActive(ctx, c, false)
	})
	srv.Handle("email.resume", func(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
		return f.emailActive(ctx, c, true)
	})
}

// a mailbox's or alias's local part as the panel accepts it (35 characters at most)
var mailLocal = regexp.MustCompile(`^[a-z0-9]([a-z0-9._+-]{0,33}[a-z0-9_+-])?$`)

const mailLocalDesc = "The field must consist of supported characters. The maximum length is 35 characters."

// what unknown recipients get: the form's choice -> exim's catch-all field
func catchall(o map[string]string) string {
	switch o["defaction"] {
	case "error":
		return ""
	case "redir_email":
		return o["redirval"]
	}
	return "/dev/null" // ignore, the default
}

// limitCheck answers the panel's limit error when the account already has `max` of them.
func limitCheck(acc store.Account, limit, what string, count func() (int, error)) error {
	lim, set := acc.Limits[limit]
	if !set || lim == "" {
		return nil
	}
	max, _ := strconv.Atoi(lim)
	n, err := count()
	if err != nil {
		return err
	}
	if n >= max {
		return ispmgr.ErrLimitAs(limit, fmt.Sprintf(
			"You have exceeded the limit for user %s on the maximum number of %s. (limit: %d)", acc.Name, what, max))
	}
	return nil
}

// mailDomainOf returns a domain the caller may manage (as itself or acting for its owner).
func (f *Funcs) mailDomainOf(ctx context.Context, c *ispmgr.Call, name string) (store.MailDomain, store.Account, error) {
	d, err := f.Store.MailDomain(ctx, strings.ToLower(name))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return d, store.Account{}, ispmgr.ErrMissedAs("elid", "", name)
		}
		return d, store.Account{}, err
	}
	acc, err := f.Store.Account(ctx, d.Account)
	if err != nil || (d.Account != c.Acting.Name && !mayManage(c.Acting, acc)) {
		return d, acc, ispmgr.ErrMissedAs("elid", "", name)
	}
	return d, acc, nil
}

func (f *Funcs) emaildomainEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	if !c.Req.Submit {
		return f.emaildomainForm(ctx, c)
	}
	ma, err := f.mailAgent()
	if err != nil {
		return nil, err
	}
	target := c.Req.ElID
	if target == "" {
		target = p.Get("name")
	}
	defer func() { f.audit(ctx, c, "emaildomain.edit", target, nil, err) }()

	opts := map[string]string{"defaction": "ignore", "dkim": "on"}
	var d store.MailDomain
	var acc store.Account
	create := c.Req.ElID == ""
	if create {
		name, _, ok := siteName(p.Get("name"), false)
		if !ok {
			return nil, ispmgr.ErrValueAs("name", "Domain name", p.Get("name"), fmt.Sprintf(badDomainDesc, p.Get("name")))
		}
		target = name
		if acc, err = f.siteOwner(ctx, c); err != nil {
			return nil, err
		}
		d = store.MailDomain{Name: name, Account: acc.Name, Active: true, Options: opts}
	} else {
		if d, acc, err = f.mailDomainOf(ctx, c, c.Req.ElID); err != nil {
			return nil, err
		}
		for k, v := range d.Options {
			opts[k] = v
		}
	}
	if v := p.Get("defaction"); v != "" {
		if v != "ignore" && v != "error" && v != "redir_email" {
			return nil, ispmgr.ErrValueAs("defaction", "Action for incoming mail to non-existent mailboxes", v, "")
		}
		opts["defaction"] = v
	}
	if opts["defaction"] == "redir_email" {
		addr := strings.TrimSpace(p.Get("redirval"))
		if addr == "" {
			addr = opts["redirval"]
		}
		if a, e := mail.ParseAddress(addr); e != nil || a.Address != addr {
			return nil, ispmgr.ErrValueAs("redirval", "Redirect to", addr, "")
		}
		opts["redirval"] = addr
	}
	if v := p.Get("dkim"); v == "on" || v == "off" {
		opts["dkim"] = v
	}
	d.Options = opts

	if create {
		if err := limitCheck(acc, "limit_emaildomains", "mail domains", func() (int, error) {
			return f.Store.CountMailDomains(ctx, acc.Name)
		}); err != nil {
			return nil, err
		}
		if err := f.Store.CreateMailDomain(ctx, d); errors.Is(err, store.ErrExists) {
			return nil, ispmgr.ErrExistsAs("emaildomain", "Mail domain", d.Name)
		} else if err != nil {
			return nil, err
		}
	} else if err := f.Store.UpdateMailDomain(ctx, d); err != nil {
		return nil, err
	}
	if err := f.applyMailDomain(ctx, ma, d, acc); err != nil {
		if create { // a retry starts clean
			_ = ma.RemoveMailDomain(ctx, acc.Name, d.Name)
			_ = f.Store.DeleteMailDomain(ctx, d.Name)
		}
		return nil, err
	}
	if opts["dkim"] == "on" {
		k, err := ma.MailDKIM(ctx, d.Name, 2048)
		if err != nil {
			return nil, err
		}
		// the record goes into the domain's zone (DNS milestone); kept until then
		d.Options["dkim_txt"] = k.TXT
		if err := f.Store.UpdateMailDomain(ctx, d); err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("emaildomain.edit").Set("elid", s(d.Name)), nil
}

func (f *Funcs) emaildomainForm(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	o := map[string]string{"defaction": "ignore", "dkim": "on", "dmarc": "on"}
	name, owner := "", c.Acting.Name
	if c.Req.ElID != "" {
		d, _, err := f.mailDomainOf(ctx, c, c.Req.ElID)
		if err != nil {
			return nil, ispmgr.ErrBadElid(c.Req.ElID)
		}
		for k, v := range d.Options {
			o[k] = v
		}
		name, owner = d.Name, d.Account
	}
	doc := ispmgr.Form("emaildomain.edit",
		ispmgr.Field{Key: "elid", Val: s(c.Req.ElID)}, ispmgr.Field{Key: "name", Val: s(name)},
		ispmgr.Field{Key: "owner", Val: s(owner)}, ispmgr.Field{Key: "defaction", Val: s(o["defaction"])},
		ispmgr.Field{Key: "redirval", Val: s(o["redirval"])}, ispmgr.Field{Key: "dkim", Val: s(o["dkim"])},
		ispmgr.Field{Key: "dmarc", Val: s(o["dmarc"])}, ispmgr.Field{Key: "secure", Val: s("off")},
	)
	if o["dkim"] == "on" && o["dkim_txt"] != "" {
		// the zone record to publish (the public key): the panel's page shows it to copy
		doc.Fields = append(doc.Fields, ispmgr.Field{Key: "dkim_txt", Val: s(o["dkim_txt"])})
	}
	doc.SLists = append(doc.SLists, ispmgr.SList{Name: "defaction", Options: []ispmgr.Option{
		{Key: "ignore", Label: "Ignore"}, {Key: "error", Label: "Return error"},
		{Key: "redir_email", Label: "Redirect to email"},
	}}, ispmgr.SList{Name: "dkim_keylen", Options: []ispmgr.Option{
		{Key: "1024", Label: "1024"}, {Key: "2048", Label: "2048"}, {Key: "4096", Label: "4096"},
	}})
	return doc, nil
}

// applyMailDomain writes the domain's line, and every mailbox's (a domain's state is
// part of each mailbox's).
func (f *Funcs) applyMailDomain(ctx context.Context, ma MailAgent, d store.MailDomain, acc store.Account) error {
	if err := ma.SetMailDomain(ctx, agent.MailDomain{Account: acc.Name, Name: d.Name, Catchall: catchall(d.Options),
		IP: d.Options["ip"], Suspended: !d.Active || !acc.Active}); err != nil {
		return err
	}
	boxes, err := f.Store.Mailboxes(ctx, acc.Name)
	if err != nil {
		return err
	}
	for _, b := range boxes {
		if b.Domain != d.Name {
			continue
		}
		if err := f.applyMailbox(ctx, ma, b, d, acc); err != nil {
			return err
		}
	}
	return nil
}

func (f *Funcs) applyMailbox(ctx context.Context, ma MailAgent, b store.Mailbox, d store.MailDomain, acc store.Account) error {
	if b.Hash == "" {
		// imported without a hash and never given a password here: it cannot sign in
		// until one is set, so it is written as suspended
		b.Active = false
	}
	hash := b.Hash
	if hash == "" {
		hash = "{CRAM-MD5}-"
	}
	return ma.SetMailbox(ctx, agent.Mailbox{Account: acc.Name, Address: b.Name + "@" + b.Domain, Hash: hash,
		QuotaMB: uint64(b.MaxSizeMB), Suspended: !b.Active || !d.Active || !acc.Active,
		Forwards: b.Forwards, Keep: b.Keep, Aliases: b.Aliases})
}

func (f *Funcs) emaildomainDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	ma, err := f.mailAgent()
	if err != nil {
		return nil, err
	}
	for _, n := range elids(c) {
		d, acc, err := f.mailDomainOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		err = ma.RemoveMailDomain(ctx, acc.Name, d.Name)
		if err == nil {
			err = f.Store.DeleteMailDomain(ctx, d.Name)
		}
		f.audit(ctx, c, "emaildomain.delete", d.Name, nil, err)
		if err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("emaildomain.delete"), nil
}

func (f *Funcs) emaildomainActive(ctx context.Context, c *ispmgr.Call, active bool) (*ispmgr.Doc, error) {
	ma, err := f.mailAgent()
	if err != nil {
		return nil, err
	}
	action := map[bool]string{true: "emaildomain.resume", false: "emaildomain.suspend"}[active]
	for _, n := range elids(c) {
		d, acc, err := f.mailDomainOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		d.Active = active
		err = f.Store.UpdateMailDomain(ctx, d)
		if err == nil {
			err = f.applyMailDomain(ctx, ma, d, acc)
		}
		f.audit(ctx, c, action, d.Name, nil, err)
		if err != nil {
			return nil, err
		}
	}
	return ispmgr.Done(action), nil
}

// ---- mailboxes ------------------------------------------------------------------------

func (f *Funcs) mailboxOf(ctx context.Context, c *ispmgr.Call, address string) (store.Mailbox, store.MailDomain, store.Account, error) {
	b, _, err := f.Store.Mailbox(ctx, strings.ToLower(address))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return b, store.MailDomain{}, store.Account{}, ispmgr.ErrMissedAs("elid", "", address)
		}
		return b, store.MailDomain{}, store.Account{}, err
	}
	d, acc, err := f.mailDomainOf(ctx, c, b.Domain)
	if err != nil {
		return b, d, acc, ispmgr.ErrMissedAs("elid", "", address)
	}
	return b, d, acc, nil
}

func splitList(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ' ' || r == ',' || r == '\n' || r == '\t' })
}

func (f *Funcs) emailEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	if !c.Req.Submit {
		return f.emailForm(ctx, c)
	}
	ma, err := f.mailAgent()
	if err != nil {
		return nil, err
	}
	target := c.Req.ElID
	if target == "" {
		target = strings.ToLower(strings.TrimSpace(p.Get("name"))) + "@" + strings.ToLower(p.Get("domainname"))
	}
	defer func() { f.audit(ctx, c, "email.edit", target, nil, err) }() // never the password

	has := func(k string) bool { _, ok := p[k]; return ok }
	var b store.Mailbox
	var d store.MailDomain
	var acc store.Account
	create := c.Req.ElID == ""
	if create {
		domain := strings.ToLower(strings.TrimSpace(p.Get("domainname")))
		if d, acc, err = f.mailDomainOf(ctx, c, domain); err != nil {
			return nil, ispmgr.ErrValueAs("domainname", "Domain", domain, "")
		}
		local := strings.ToLower(strings.TrimSpace(p.Get("name")))
		if !mailLocal.MatchString(local) {
			return nil, ispmgr.ErrValueAs("name", "Name", local, mailLocalDesc)
		}
		b = store.Mailbox{Domain: d.Name, Name: local, Active: true, Keep: true}
	} else if b, d, acc, err = f.mailboxOf(ctx, c, c.Req.ElID); err != nil {
		return nil, err
	}

	pw := p.Get("passwd")
	if create && pw == "" {
		return nil, ispmgr.ErrValueAs("passwd", "Password", "", "")
	}
	if pw != "" {
		if has("confirm") && p.Get("confirm") != pw {
			return nil, ispmgr.ErrValueAs("confirm", "Confirm", "", "Passwords do not match")
		}
		if err := weakPassword("passwd", pw, b.Name, b.Name+"@"+b.Domain); err != nil {
			return nil, err
		}
		b.Hash = pwhash.CRAMMD5(pw)
	}
	if create || has("maxsize") {
		v := strings.TrimSpace(p.Get("maxsize"))
		n, e := strconv.ParseFloat(v, 64)
		if v == "" {
			n, e = 0, nil
		}
		if e != nil || n < 0 || n > 1<<30 {
			return nil, ispmgr.ErrValueAs("maxsize", "Size limit", v, "")
		}
		b.MaxSizeMB = n
	}
	if create || has("aliases") {
		b.Aliases = nil
		for _, a := range splitList(p.Get("aliases")) {
			a = strings.ToLower(strings.TrimSuffix(a, "@"+b.Domain))
			if !mailLocal.MatchString(a) || a == b.Name {
				return nil, ispmgr.ErrValueAs("aliases", "Aliases ", p.Get("aliases"), mailLocalDesc)
			}
			b.Aliases = append(b.Aliases, a)
		}
	}
	if create || has("forward") {
		b.Forwards = nil
		for _, a := range splitList(p.Get("forward")) {
			if x, e := mail.ParseAddress(a); e != nil || x.Address != a {
				return nil, ispmgr.ErrValueAs("forward", "Forward", a, "")
			}
			b.Forwards = append(b.Forwards, a)
		}
	}
	if has("dontsave") {
		b.Keep = p.Get("dontsave") != "on"
	}
	if has("note") {
		b.Note = p.Get("note")
	}

	if create {
		if err := limitCheck(acc, "limit_emails", "mailboxes", func() (int, error) {
			return f.Store.CountMailboxes(ctx, acc.Name)
		}); err != nil {
			return nil, err
		}
		if _, _, e := f.Store.Mailbox(ctx, b.Name+"@"+b.Domain); e == nil {
			return nil, ispmgr.ErrExistsAs("email", "Mailbox", b.Name+"@"+b.Domain)
		}
	}
	if err := f.Store.PutMailbox(ctx, b); errors.Is(err, store.ErrExists) {
		return nil, ispmgr.ErrExistsAs("email", "Mailbox", b.Name+"@"+b.Domain)
	} else if err != nil {
		return nil, err
	}
	if err := f.applyMailbox(ctx, ma, b, d, acc); err != nil {
		if create {
			_ = ma.RemoveMailbox(ctx, acc.Name, b.Name+"@"+b.Domain)
			_ = f.Store.DeleteMailbox(ctx, b.Name+"@"+b.Domain)
		}
		return nil, err
	}
	return ispmgr.Done("email.edit").Set("elid", s(b.Name+"@"+b.Domain)), nil
}

func (f *Funcs) emailForm(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	var b store.Mailbox
	if c.Req.ElID != "" {
		var err error
		if b, _, _, err = f.mailboxOf(ctx, c, c.Req.ElID); err != nil {
			return nil, ispmgr.ErrBadElid(c.Req.ElID)
		}
	}
	doc := ispmgr.Form("email.edit",
		ispmgr.Field{Key: "elid", Val: s(c.Req.ElID)}, ispmgr.Field{Key: "name", Val: s(b.Name)},
		ispmgr.Field{Key: "domainname", Val: s(b.Domain)}, ispmgr.Field{Key: "active", Val: onOff(b.Active || c.Req.ElID == "")},
		ispmgr.Field{Key: "aliases", Val: s(strings.Join(b.Aliases, " "))},
		ispmgr.Field{Key: "forward", Val: s(strings.Join(b.Forwards, " "))},
		ispmgr.Field{Key: "dontsave", Val: onOff(c.Req.ElID != "" && !b.Keep)},
		ispmgr.Field{Key: "maxsize", Val: num(b.MaxSizeMB)}, ispmgr.Field{Key: "note", Val: s(b.Note)},
		ispmgr.Field{Key: "used", Val: num(b.UsedMB)},
	)
	if c.Req.ElID == "" {
		domains, err := f.Store.MailDomains(ctx, c.Acting.Name)
		if err != nil {
			return nil, err
		}
		l := ispmgr.SList{Name: "domainname"}
		for _, d := range domains {
			l.Options = append(l.Options, ispmgr.Option{Key: d.Name, Label: d.Name})
		}
		doc.SLists = append(doc.SLists, l)
	}
	return doc, nil
}

func (f *Funcs) emailDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	ma, err := f.mailAgent()
	if err != nil {
		return nil, err
	}
	for _, n := range elids(c) {
		b, _, acc, err := f.mailboxOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		addr := b.Name + "@" + b.Domain
		err = ma.RemoveMailbox(ctx, acc.Name, addr)
		if err == nil {
			err = f.Store.DeleteMailbox(ctx, addr)
		}
		f.audit(ctx, c, "email.delete", addr, nil, err)
		if err != nil {
			return nil, err
		}
	}
	return ispmgr.Done("email.delete"), nil
}

func (f *Funcs) emailActive(ctx context.Context, c *ispmgr.Call, active bool) (*ispmgr.Doc, error) {
	ma, err := f.mailAgent()
	if err != nil {
		return nil, err
	}
	action := map[bool]string{true: "email.resume", false: "email.suspend"}[active]
	for _, n := range elids(c) {
		b, d, acc, err := f.mailboxOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		b.Active = active
		err = f.Store.PutMailbox(ctx, b)
		if err == nil {
			err = f.applyMailbox(ctx, ma, b, d, acc)
		}
		f.audit(ctx, c, action, b.Name+"@"+b.Domain, nil, err)
		if err != nil {
			return nil, err
		}
	}
	return ispmgr.Done(action), nil
}

// setAccountMail rewrites every mail domain and mailbox of an account (its state is part
// of theirs: a suspended account's mail cannot sign in or receive).
func (f *Funcs) setAccountMail(ctx context.Context, acc store.Account) error {
	domains, err := f.Store.MailDomains(ctx, acc.Name)
	if err != nil || len(domains) == 0 {
		return err
	}
	ma, err := f.mailAgent()
	if err != nil {
		return err
	}
	for _, d := range domains {
		if err := f.applyMailDomain(ctx, ma, d, acc); err != nil {
			return err
		}
	}
	return nil
}

// removeAccountMail removes every mail domain of an account (before the account goes).
func (f *Funcs) removeAccountMail(ctx context.Context, acc store.Account) error {
	domains, err := f.Store.MailDomains(ctx, acc.Name)
	if err != nil || len(domains) == 0 {
		return err
	}
	ma, err := f.mailAgent()
	if err != nil {
		return err
	}
	for _, d := range domains {
		if err := ma.RemoveMailDomain(ctx, acc.Name, d.Name); err != nil {
			return err
		}
		if err := f.Store.DeleteMailDomain(ctx, d.Name); err != nil {
			return err
		}
	}
	return nil
}
