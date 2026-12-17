package ispfuncs

import (
	"context"
	"strconv"
	"time"

	"github.com/shamshodbekdev/anvis-panel/internal/compat/ispmgr"
)

// journal lists the newest audit log entries (administrators only): who did what,
// from where, and how it ended. limit: 1-500, default 50.
func (f *Funcs) journal(ctx context.Context, c *ispmgr.Call) (*ispmgr.Doc, error) {
	if c.Acting.Level < ispmgr.LevelAdmin {
		return nil, ispmgr.ErrAccess("journal")
	}
	limit := 50
	if v := c.Req.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			return nil, ispmgr.ErrValueAs("limit", "Limit", v, "1-500")
		}
		limit = n
	}
	entries, err := f.Store.AuditLog(ctx, limit)
	if err != nil {
		return nil, err
	}
	rows := make([]ispmgr.Elem, 0, len(entries))
	for _, e := range entries {
		at := e.At
		if t, err := time.Parse(time.RFC3339Nano, e.At); err == nil {
			at = t.UTC().Format("2006-01-02 15:04:05")
		}
		rows = append(rows, ispmgr.Elem{{Key: "time", Val: s(at)}, {Key: "user", Val: s(e.Actor)}, {Key: "ip", Val: s(e.IP)},
			{Key: "func", Val: s(e.Action)}, {Key: "target", Val: s(e.Target)}, {Key: "result", Val: s(e.Result)}})
	}
	return ispmgr.List("journal", rows), nil
}
