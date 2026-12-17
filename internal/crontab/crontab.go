// Package crontab holds the rules of cronie's crontab lines that the panel and the node
// agent share (agent/src/cron.rs): cronie ignores a whole crontab when one line of it is
// wrong, so nothing wider than cronie 1.5 accepts is ever written.
package crontab

import (
	"bufio"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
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

// Job is one job of a crontab.
type Job struct {
	Schedule, Command, Description string
	Active                         bool
}

var envLine = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\s*=`)

// split cuts a job line into its schedule (n whitespace-separated fields) and the
// command, which keeps its own spacing.
func split(line string, n int) (string, string) {
	rest := strings.TrimSpace(line)
	var fields []string
	for len(fields) < n {
		i := strings.IndexAny(rest, " \t")
		if i < 0 {
			return "", ""
		}
		fields = append(fields, rest[:i])
		rest = strings.TrimLeft(rest[i:], " \t")
	}
	return strings.Join(fields, " "), strings.TrimSpace(rest)
}

// job reads one job line; ok is false when it is not a job the node would accept.
func job(line string) (Job, bool) {
	line = strings.TrimSpace(line)
	n := 5
	if strings.HasPrefix(line, "@") {
		n = 1
	}
	sched, cmd := split(line, n)
	sched, good := Schedule(sched)
	if !good || cmd == "" || len(cmd) > MaxCommand || strings.ContainsAny(cmd, "\r\x00") {
		return Job{}, false
	}
	return Job{Schedule: sched, Command: cmd, Active: true}, true
}

// Parse reads a crontab as the previous panel or AnvisPanel wrote it: a "## text" line
// describes the job below it and a job commented out with "#" is switched off;
// NAME=value lines and other comments are not jobs. A job line the node would refuse
// is counted in skipped instead of being returned.
func Parse(r io.Reader) (jobs []Job, skipped int, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	desc := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "" || envLine.MatchString(line):
		case strings.HasPrefix(line, "##"):
			desc = strings.TrimSpace(strings.TrimLeft(line, "#"))
			if len(desc) > MaxDescription || strings.ContainsFunc(desc, unicode.IsControl) {
				desc = ""
			}
		case strings.HasPrefix(line, "#"):
			// a job switched off; any other comment is not a job
			if j, ok := job(line[1:]); ok {
				j.Active, j.Description = false, desc
				jobs = append(jobs, j)
				desc = ""
			}
		default:
			j, ok := job(line)
			if !ok {
				skipped++
				desc = ""
				continue
			}
			j.Description = desc
			jobs = append(jobs, j)
			desc = ""
		}
	}
	return jobs, skipped, sc.Err()
}
