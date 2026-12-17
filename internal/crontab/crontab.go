// Package crontab holds the rules of cronie's crontab lines that the panel and the node
// agent share (agent/src/cron.rs): cronie ignores a whole crontab when one line of it is
// wrong, so nothing wider than cronie 1.5 accepts is ever written.
package crontab

import (
	"strconv"
	"strings"
)

var (
	months   = []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"}
	days     = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
	specials = map[string]bool{"@reboot": true, "@yearly": true, "@annually": true, "@monthly": true,
		"@weekly": true, "@daily": true, "@midnight": true, "@hourly": true}
)

func value(v string, lo, hi int, names []string) (int, bool) {
	if v != "" && len(v) <= 2 && strings.Trim(v, "0123456789") == "" {
		n, _ := strconv.Atoi(v)
		return n, n >= lo && n <= hi
	}
	for i, n := range names {
		if strings.EqualFold(n, v) {
			if len(names) == 12 {
				return i + 1, true
			}
			return i, true
		}
	}
	return 0, false
}

// field is the agent's rule: a comma list of *, n or n-m, the first and the last
// with an optional /step (cronie 1.5 takes no step after a single value).
func field(f string, lo, hi int, names []string) bool {
	if f == "" || len(f) > 128 {
		return false
	}
	for _, part := range strings.Split(f, ",") {
		rng, step, stepped := strings.Cut(part, "/")
		switch {
		case rng == "*":
		case strings.Contains(rng, "-"):
			a, b, _ := strings.Cut(rng, "-")
			x, ok1 := value(a, lo, hi, names)
			y, ok2 := value(b, lo, hi, names)
			if !ok1 || !ok2 || x > y {
				return false
			}
		default:
			if _, ok := value(rng, lo, hi, names); !ok || stepped {
				return false
			}
		}
		if stepped {
			n, err := strconv.Atoi(step)
			if step == "" || len(step) > 2 || strings.Trim(step, "0123456789") != "" || err != nil || n < 1 || n > hi {
				return false
			}
		}
	}
	return true
}

// Schedule returns the schedule as it is written (five fields joined by one space,
// or a special such as @daily) and whether the node accepts it.
func Schedule(v string) (string, bool) {
	f := strings.Fields(v)
	if len(f) == 1 && specials[f[0]] {
		return f[0], true
	}
	ok := len(f) == 5 && field(f[0], 0, 59, nil) && field(f[1], 0, 23, nil) &&
		field(f[2], 1, 31, nil) && field(f[3], 1, 12, months) && field(f[4], 0, 7, days)
	return strings.Join(f, " "), ok
}

// Limits the node agent applies too.
const (
	MaxCommand     = 4096
	MaxDescription = 512
)
