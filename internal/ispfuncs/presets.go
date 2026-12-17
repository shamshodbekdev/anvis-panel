package ispfuncs

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
	"github.com/shamshodbekdev/anvis-panel/internal/store"
)

var (
	presetName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.\-]{0,63}$`)
	limitKey   = regexp.MustCompile(`^limit_[a-z0-9_]{1,60}$`)
)

// countLimits are whole numbers ("" = unlimited); onOffLimits switch a feature.
var countLimits = map[string]bool{
	"limit_quota": true, "limit_inodes": true, "limit_webdomains": true, "limit_emails": true,
	"limit_emaildomains": true, "limit_email_quota": true, "limit_db": true, "limit_db_users": true,
	"limit_dbsize": true, "limit_ftp_users": true, "limit_scheduler": true, "limit_domains": true,
	"limit_users": true, "limit_cl_cpu": true, "limit_cl_pmem": true, "limit_cl_io": true,
	"limit_cl_nproc": true, "limit_cl_maxentryprocs": true, "limit_cpu": true, "limit_memory": true,
	"limit_mailrate": true, "limit_mysql_maxconn": true, "limit_mysql_maxuserconn": true,
	"limit_mysql_query": true, "limit_mysql_update": true, "limit_nginxlimitconn": true,
}
var onOffLimits = map[string]bool{
	"limit_shell": true, "limit_php": true, "limit_cgi": true, "limit_ssl": true, "limit_git": true,
	"limit_nodejs": true, "limit_cl_cagefs": true,
}

// presetSave: preset.edit with sok=ok. Without elid it makes a preset (name, level 16 or
// 24); with elid it changes the limits sent (a limit sent empty becomes unlimited).
// Accounts keep the limits they were given: a changed preset applies when an account
// is moved to it again (as user.edit with preset does).
func (f *Funcs) presetSave(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	p := c.Req.Params
	create := c.Req.ElID == ""
	name := c.Req.ElID
	if create {
		name = strings.TrimSpace(p.Get("name"))
	}
	defer func() { f.audit(ctx, c, "preset.edit", name, nil, err) }()
	var pr store.Preset
	if create {
		if !presetName.MatchString(name) {
			return nil, ispmgr.ErrValueAs("name", "Name", name, "Latin letters, digits, '.', '_' and '-', up to 64")
		}
		if _, e := f.Store.Preset(ctx, name); e == nil {
			return nil, ispmgr.ErrExistsAs("preset", "Template", name)
		}
		pr = store.Preset{Name: name, Level: ispmgr.LevelUser, Limits: store.Limits{}}
		switch lv := strings.TrimSpace(p.Get("level")); lv {
		case "", "16":
		case "24":
			pr.Level = ispmgr.LevelReseller
		default:
			return nil, ispmgr.ErrValueAs("level", "Level", lv, "16 (user) or 24 (reseller)")
		}
	} else if pr, err = f.Store.Preset(ctx, name); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ispmgr.ErrBadElid(name)
		}
		return nil, err
	}
	if _, ok := p["comment"]; ok {
		pr.Comment = strings.TrimSpace(p.Get("comment"))
		if len(pr.Comment) > 200 || strings.ContainsFunc(pr.Comment, func(r rune) bool { return r < ' ' }) {
			return nil, ispmgr.ErrValueAs("comment", "Comment", "", "One line of up to 200 characters")
		}
	}
	if pr.Limits == nil {
		pr.Limits = store.Limits{}
	}
	for k, vs := range p {
		if !strings.HasPrefix(k, "limit_") {
			continue
		}
		v := strings.TrimSpace(vs[len(vs)-1])
		if !limitKey.MatchString(k) || len(v) > 128 || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' }) {
			return nil, ispmgr.ErrValueAs(k, k, v, "")
		}
		switch {
		case countLimits[k]:
			if v != "" {
				if n, e := strconv.ParseUint(v, 10, 64); e != nil || n > 1<<40 {
					return nil, ispmgr.ErrValueAs(k, k, v, "A whole number; empty for no limit")
				}
			}
		case onOffLimits[k]:
			if v != "" && v != "on" && v != "off" {
				return nil, ispmgr.ErrValueAs(k, k, v, "on or off")
			}
		}
		if v == "" {
			delete(pr.Limits, k)
		} else {
			pr.Limits[k] = v
		}
	}
	if err := f.Store.SetPreset(ctx, pr); err != nil {
		return nil, err
	}
	return ispmgr.Done("preset.edit").Set("elid", s(pr.Name)), nil
}

// presetDelete removes a preset no account uses.
func (f *Funcs) presetDelete(ctx context.Context, c *ispmgr.Call) (doc *ispmgr.Doc, err error) {
	if !isAdmin(c.Acting) {
		return nil, ispmgr.ErrAccess("preset")
	}
	name := c.Req.ElID
	defer func() { f.audit(ctx, c, "preset.delete", name, nil, err) }()
	n, err := f.Store.PresetUsers(ctx, name)
	if err != nil {
		return nil, err
	}
	switch err := f.Store.DeletePreset(ctx, name); {
	case errors.Is(err, store.ErrNotFound):
		return nil, ispmgr.ErrBadElid(name)
	case errors.Is(err, store.ErrExists):
		return nil, ispmgr.ErrValueAs("elid", "Template", name, fmt.Sprintf("Used by %d account(s): move them to another template first", n))
	case err != nil:
		return nil, err
	}
	return ispmgr.Done("preset.delete"), nil
}
