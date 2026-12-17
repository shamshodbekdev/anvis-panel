package crontab

import (
	"strings"
	"testing"
)

// The agent's schedule rule (agent/src/cron.rs, tested against cronie): the panel
// accepts exactly what the node accepts.
func TestScheduleMatchesTheAgent(t *testing.T) {
	for _, ok := range []string{"* * * * *", "0 0 1 1 0", "59 23 31 12 7", "*/15 0-6,22-23 */2 jan-mar SUN",
		"1-5/2 * * * *", "1,2,3 4 5 6 sat", "@reboot", "@hourly", " 1  2 3 4 5 "} {
		if _, good := Schedule(ok); !good {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{"", "* * * *", "* * * * * *", "60 * * * *", "* 24 * * *", "* * 0 * *",
		"* * 32 * *", "* * * 13 *", "* * * * 8", "5-1 * * * *", "*/0 * * * *", "*/ * * * *", "a * * * *",
		"* * * * mon,", "-1 * * * *", "* * * jan- *", "@every", "@daily extra", "* * * * * ;rm", "1;2 * * * *",
		"*/100 * * * *", "001 * * * *", "5/10 * * * *", "* * * * */0", "1-5/0 * * * *"} {
		if _, good := Schedule(bad); good {
			t.Errorf("accepted %q", bad)
		}
	}
	if s, _ := Schedule(" 1  2 3 4 5 "); s != "1 2 3 4 5" {
		t.Error(s)
	}
}

func TestParse(t *testing.T) {
	in := "# Written by AnvisPanel: changes made here are replaced.\n" +
		"MAILTO=\"\"\n" +
		"SHELL = /bin/bash\n" +
		"\n" +
		"## Antivirus check, job made 2026-01-01\n" +
		"0 0 * * 1\tnice -n 19  '/var/www/u/data/x'  && echo  'a  b'\n" +
		"## off\n" +
		"#*/5 * * * *\tphp /var/www/u/data/www/x.uz/cron.php\n" +
		"# just a note, not a job\n" +
		"@daily  true\n" +
		"5/10 * * * *\tbroken\n" +
		"## lost description\n" +
		"61 * * * * also broken\n" +
		"* * * * *\n" +
		"*/15 0-6 * jan-mar SUN   echo 50%\n"
	jobs, skipped, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := []Job{
		{Schedule: "0 0 * * 1", Command: "nice -n 19  '/var/www/u/data/x'  && echo  'a  b'", Description: "Antivirus check, job made 2026-01-01", Active: true},
		{Schedule: "*/5 * * * *", Command: "php /var/www/u/data/www/x.uz/cron.php", Description: "off"},
		{Schedule: "@daily", Command: "true", Active: true},
		{Schedule: "*/15 0-6 * jan-mar SUN", Command: "echo 50%", Active: true},
	}
	if len(jobs) != len(want) {
		t.Fatalf("%d jobs: %+v", len(jobs), jobs)
	}
	for i := range want {
		if jobs[i] != want[i] {
			t.Errorf("job %d:\n got %+v\nwant %+v", i, jobs[i], want[i])
		}
	}
	if skipped != 3 {
		t.Errorf("skipped %d, want 3", skipped)
	}
}
