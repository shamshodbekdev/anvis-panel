package ispfuncs

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/agent"
	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

// DNSAgent manages zones in the node's PowerDNS. PowerDNS holds the records; the store
// holds which account owns which zone.
type DNSAgent interface {
	DNSZone(ctx context.Context, zone string) ([]agent.DNSRecord, error)
	CreateDNSZone(ctx context.Context, zone, primary, hostmaster string, serial uint32, records []agent.DNSRecord) error
	RemoveDNSZone(ctx context.Context, zone string) error
	SetDNSRecord(ctx context.Context, zone string, id uint64, r agent.DNSRecord) (uint64, error)
	DeleteDNSRecord(ctx context.Context, zone string, id uint64) error
}

// DNSConfig: the name servers new zones are delegated to (the first is the SOA's
// primary). None: the panel does not make zones.
type DNSConfig struct {
	NameServers []string
}

// DNSRecordTypes are the types a zone's owner may add.
var DNSRecordTypes = []string{"A", "AAAA", "CNAME", "MX", "TXT", "NS", "SRV", "CAA"}

func (f *Funcs) dnsAgent() (DNSAgent, error) {
	if err := f.needAgent(); err != nil {
		return nil, err
	}
	da, ok := f.Agent.(DNSAgent)
	if !ok {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "agent", Msg: "The node agent cannot manage DNS"}
	}
	return da, nil
}

func (f *Funcs) registerDNS(srv *ispmgr.Server) {
	srv.Handle("domain.edit", f.domainEdit)
	srv.Handle("domain.delete", f.domainDelete)
	srv.Handle("domain.record", f.domainRecords)
	srv.Handle("domain.record.edit", f.domainRecordEdit)
	srv.Handle("domain.record.delete", f.domainRecordDelete)
}

// zoneOf: a zone the caller may change (its own, or one of an account it manages).
func (f *Funcs) zoneOf(ctx context.Context, c *ispmgr.Call, name string) (store.DNSDomain, error) {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	z, err := f.Store.DNSDomainByName(ctx, name)
	if err != nil {
		return z, ispmgr.ErrMissedAs("elid", "", name)
	}
	if z.Account == c.Acting.Name {
		return z, nil
	}
	if a, err := f.Store.Account(ctx, z.Account); err == nil && mayManage(c.Acting, a) {
		return z, nil
	}
	return z, ispmgr.ErrMissedAs("elid", "", name)
}

// domainEdit makes a zone (records come with domain.record.edit).
func (f *Funcs) domainEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	if c.Req.ElID != "" {
		z, err := f.zoneOf(ctx, c, c.Req.ElID)
		if err != nil {
			return nil, err
		}
		return ispmgr.Form("domain.edit", ispmgr.Field{Key: "elid", Val: s(z.Name)}, ispmgr.Field{Key: "name", Val: s(z.Name)},
			ispmgr.Field{Key: "owner", Val: s(z.Account)}, ispmgr.Field{Key: "dtype", Val: s(z.DType)}), nil
	}
	if !c.Req.Submit {
		return ispmgr.Form("domain.edit", ispmgr.Field{Key: "name"}, ispmgr.Field{Key: "ip", Val: s(f.SiteIP)},
			ispmgr.Field{Key: "ns", Val: s(strings.Join(f.nameServers(ctx), " "))}), nil
	}
	p := c.Req.Params
	zone, _, ok := siteName(p.Get("name"), false)
	defer func() { f.audit(ctx, c, "domain.create", zone, nil, err) }()
	if !ok {
		return nil, ispmgr.ErrValueAs("name", "Domain", p.Get("name"), "")
	}
	nameServers := f.nameServers(ctx)
	if len(nameServers) == 0 {
		return nil, &ispmgr.Error{Type: ispmgr.TypeError, Object: "dns", Msg: "This server has no name servers configured"}
	}
	acc, err := f.siteOwner(ctx, c)
	if err != nil {
		return nil, err
	}
	ip := strings.TrimSpace(p.Get("ip"))
	if ip == "" {
		ip = f.SiteIP
	}
	if a := net.ParseIP(ip); a == nil || a.To4() == nil {
		return nil, ispmgr.ErrValueAs("ip", "IP address", ip, "An IPv4 address")
	}
	if _, err := f.Store.DNSDomainByName(ctx, zone); err == nil {
		return nil, ispmgr.ErrExistsAs("domain", "Domain", zone)
	}
	if lim, set := acc.Limits["limit_domains"]; set && strings.TrimSpace(lim) != "" {
		n, err := f.Store.CountDNSDomains(ctx, acc.Name)
		if err != nil {
			return nil, err
		}
		if max := atoi(lim); n >= max {
			return nil, ispmgr.ErrLimitAs("limit_domains", fmt.Sprintf(
				"You have exceeded the limit for user %s on the maximum number of domains. (limit = %d)", acc.Name, max))
		}
	}
	da, err := f.dnsAgent()
	if err != nil {
		return nil, err
	}
	// the node first; the store follows once the zone is served
	serial := uint32(atoi(time.Now().UTC().Format("20060102")+"01") % (1 << 32))
	if err := da.CreateDNSZone(ctx, zone, nameServers[0], "hostmaster."+zone, serial, zoneTemplate(zone, ip, nameServers)); err != nil {
		return nil, agentError(err, "name", zone)
	}
	if err := f.Store.CreateDNSDomain(ctx, store.DNSDomain{Name: zone, Account: acc.Name}); err != nil {
		_ = da.RemoveDNSZone(ctx, zone)
		if errors.Is(err, store.ErrExists) {
			return nil, ispmgr.ErrExistsAs("domain", "Domain", zone)
		}
		return nil, err
	}
	return ispmgr.Done("domain.edit").Set("elid", s(zone)), nil
}

// zoneTemplate: a new zone's records — its name servers, the site and mail on ip, SPF.
func zoneTemplate(zone, ip string, ns []string) []agent.DNSRecord {
	var out []agent.DNSRecord
	for _, n := range ns {
		out = append(out, agent.DNSRecord{Name: zone, Type: "NS", Content: n, TTL: 3600})
	}
	return append(out,
		agent.DNSRecord{Name: zone, Type: "A", Content: ip, TTL: 3600},
		agent.DNSRecord{Name: "www." + zone, Type: "A", Content: ip, TTL: 3600},
		agent.DNSRecord{Name: "mail." + zone, Type: "A", Content: ip, TTL: 3600},
		agent.DNSRecord{Name: zone, Type: "MX", Content: "mail." + zone, TTL: 3600, Prio: 10},
		agent.DNSRecord{Name: zone, Type: "TXT", Content: `"v=spf1 ip4:` + ip + ` a mx ~all"`, TTL: 3600},
	)
}

func (f *Funcs) domainDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	da, err := f.dnsAgent()
	if err != nil {
		return nil, err
	}
	var zones []store.DNSDomain
	for _, n := range elids(c) { // all or nothing: check every name first
		z, err := f.zoneOf(ctx, c, n)
		if err != nil {
			return nil, err
		}
		zones = append(zones, z)
	}
	for _, z := range zones {
		err := da.RemoveDNSZone(ctx, z.Name)
		if err == nil {
			err = f.Store.DeleteDNSDomain(ctx, z.Name)
		}
		f.audit(ctx, c, "domain.delete", z.Name, nil, err)
		if err != nil {
			return nil, agentError(err, "elid", z.Name)
		}
	}
	return ispmgr.Done("domain.delete"), nil
}

// removeAccountZones removes every zone of an account (it is being deleted).
func (f *Funcs) removeAccountZones(ctx context.Context, account string) error {
	zones, err := f.Store.DNSDomains(ctx, account)
	if err != nil || len(zones) == 0 {
		return err
	}
	da, err := f.dnsAgent()
	if err != nil {
		return err
	}
	for _, z := range zones {
		if err := da.RemoveDNSZone(ctx, z.Name); err != nil {
			return err
		}
		if err := f.Store.DeleteDNSDomain(ctx, z.Name); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

// recordZone: the zone of domain.record* (plid, or elid for the list).
func recordZone(c *ispmgr.Call) string {
	if c.Req.PlID != "" {
		return c.Req.PlID
	}
	return c.Req.ElID
}

func (f *Funcs) domainRecords(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	z, err := f.zoneOf(ctx, c, recordZone(c))
	if err != nil {
		return nil, err
	}
	da, err := f.dnsAgent()
	if err != nil {
		return nil, err
	}
	recs, err := da.DNSZone(ctx, z.Name)
	if err != nil {
		return nil, agentError(err, "elid", z.Name)
	}
	rows := make([]ispmgr.Elem, 0, len(recs))
	for _, r := range recs {
		if r.Type == "SOA" {
			continue // the agent's: its serial changes with every edit
		}
		rows = append(rows, ispmgr.Elem{
			{Key: "rkey", Val: s(strconv.FormatUint(r.ID, 10))}, {Key: "name", Val: s(r.Name)},
			{Key: "rtype", Val: s(r.Type)}, {Key: "value", Val: s(r.Content)},
			{Key: "ttl", Val: s(strconv.FormatUint(uint64(r.TTL), 10))},
			{Key: "prio", Val: s(strconv.FormatUint(uint64(r.Prio), 10))},
		})
	}
	return ispmgr.List("domain.record", rows).Set("plid", s(z.Name)), nil
}

// recordName: "@" or "" is the zone, "www" is www.<zone>, a full name stays as it is.
func recordName(zone, in string) string {
	n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in)), ".")
	switch {
	case n == "" || n == "@":
		return zone
	case n == zone || strings.HasSuffix(n, "."+zone):
		return n
	}
	return n + "." + zone
}

// hostValue: a target host name; a name without a dot is one in the zone.
func hostValue(zone, in string) string {
	n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(in)), ".")
	if n == "@" {
		return zone
	}
	if n != "" && !strings.Contains(n, ".") {
		return n + "." + zone
	}
	return n
}

// txtValue: text as PowerDNS keeps it — quoted strings of at most 255 bytes. A value
// that is quoted already stays as it is.
func txtValue(in string) string {
	in = strings.TrimSpace(in)
	if len(in) >= 2 && strings.HasPrefix(in, `"`) && strings.HasSuffix(in, `"`) {
		return in
	}
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	var parts []string
	for len(in) > 255 {
		parts = append(parts, `"`+esc.Replace(in[:255])+`"`)
		in = in[255:]
	}
	return strings.Join(append(parts, `"`+esc.Replace(in)+`"`), " ")
}

func (f *Funcs) domainRecordEdit(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	z, err := f.zoneOf(ctx, c, c.Req.PlID)
	if err != nil {
		return nil, err
	}
	da, err := f.dnsAgent()
	if err != nil {
		return nil, err
	}
	var id uint64
	var old agent.DNSRecord
	if c.Req.ElID != "" {
		id, _ = strconv.ParseUint(c.Req.ElID, 10, 64)
		recs, err := da.DNSZone(ctx, z.Name)
		if err != nil {
			return nil, agentError(err, "plid", z.Name)
		}
		found := false
		for _, r := range recs {
			if r.ID == id && r.Type != "SOA" {
				old, found = r, true
			}
		}
		if !found {
			return nil, ispmgr.ErrMissedAs("elid", "", c.Req.ElID)
		}
	}
	if !c.Req.Submit {
		d := ispmgr.Form("domain.record.edit", ispmgr.Field{Key: "plid", Val: s(z.Name)})
		if id != 0 {
			d.Set("elid", s(c.Req.ElID)).Set("name", s(old.Name)).Set("rtype", s(old.Type)).
				Set("value", s(old.Content)).Set("ttl", s(strconv.FormatUint(uint64(old.TTL), 10))).
				Set("prio", s(strconv.FormatUint(uint64(old.Prio), 10)))
		}
		return d, nil
	}
	p := c.Req.Params
	r := agent.DNSRecord{Name: recordName(z.Name, p.Get("name")), Type: strings.ToUpper(strings.TrimSpace(p.Get("rtype"))), TTL: 3600}
	defer func() {
		f.audit(ctx, c, "domain.record.edit", z.Name+" "+r.Type+" "+r.Name, map[string]string{"id": c.Req.ElID}, err)
	}()
	if !contains(DNSRecordTypes, r.Type) {
		return nil, ispmgr.ErrValueAs("rtype", "Type", r.Type, "")
	}
	if t := strings.TrimSpace(p.Get("ttl")); t != "" {
		n, err := strconv.ParseUint(t, 10, 32)
		if err != nil || n < 60 || n > 604800 {
			return nil, ispmgr.ErrValueAs("ttl", "TTL", t, "From 60 to 604800 seconds")
		}
		r.TTL = uint32(n)
	}
	value := strings.TrimSpace(p.Get("value"))
	switch r.Type {
	case "CNAME", "NS", "MX":
		r.Content = hostValue(z.Name, value)
	case "SRV": // weight port target
		f := strings.Fields(value)
		if len(f) == 3 {
			f[2] = hostValue(z.Name, f[2])
		}
		r.Content = strings.Join(f, " ")
	case "TXT":
		r.Content = txtValue(value)
	default:
		r.Content = value
	}
	if r.Type == "MX" || r.Type == "SRV" {
		n, err := strconv.ParseUint(strings.TrimSpace(p.Get("prio")), 10, 16)
		if err != nil {
			return nil, ispmgr.ErrValueAs("prio", "Priority", p.Get("prio"), "A number from 0 to 65535")
		}
		r.Prio = uint16(n)
	}
	newID, err := da.SetDNSRecord(ctx, z.Name, id, r)
	if err != nil {
		var ae *agent.Error
		if errors.As(err, &ae) && ae.Code == agent.CodeExists {
			return nil, &ispmgr.Error{Type: ispmgr.TypeExists, Object: "name", Value: r.Name,
				Msg: "A CNAME record stands alone: the name has other records or a CNAME"}
		}
		if errors.As(err, &ae) && ae.Code == agent.CodeInvalid {
			return nil, ispmgr.ErrValueAs("value", "Value", value, ae.Message)
		}
		return nil, agentError(err, "elid", c.Req.ElID)
	}
	return ispmgr.Done("domain.record.edit").Set("elid", s(strconv.FormatUint(newID, 10))), nil
}

func (f *Funcs) domainRecordDelete(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	z, err := f.zoneOf(ctx, c, c.Req.PlID)
	if err != nil {
		return nil, err
	}
	da, err := f.dnsAgent()
	if err != nil {
		return nil, err
	}
	for _, e := range elids(c) {
		id, perr := strconv.ParseUint(e, 10, 64)
		if perr != nil {
			return nil, ispmgr.ErrMissedAs("elid", "", e)
		}
		err := da.DeleteDNSRecord(ctx, z.Name, id)
		f.audit(ctx, c, "domain.record.delete", z.Name, map[string]string{"id": e}, err)
		if err != nil {
			return nil, agentError(err, "elid", e)
		}
	}
	return ispmgr.Done("domain.record.delete"), nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
