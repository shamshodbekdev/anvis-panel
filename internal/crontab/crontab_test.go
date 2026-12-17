package crontab

import "testing"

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
