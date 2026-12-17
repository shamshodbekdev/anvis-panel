package ispfuncs

import (
	"fmt"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time               { return c.t }
func (c *clock) add(d time.Duration)          { c.t = c.t.Add(d) }
func testThrottle(c *clock) *Throttle         { th := NewThrottle(); th.Now = c.now; return th }
func blocked(th *Throttle, ip, n string) bool { _, b := th.Blocked(ip, n); return b }

func TestThrottlePair(t *testing.T) {
	c := &clock{time.Unix(1797480000, 0)}
	th := testThrottle(c)
	for i := 0; i < 4; i++ {
		th.Fail("198.51.100.1", "uxs1")
	}
	if blocked(th, "198.51.100.1", "uxs1") {
		t.Fatal("blocked after 4")
	}
	th.Fail("198.51.100.1", "uxs1")
	if left, b := th.Blocked("198.51.100.1", "uxs1"); !b || left != 15*time.Minute {
		t.Fatal("not blocked after 5", left)
	}
	// the owner elsewhere, and others from the same address, are not locked out
	if blocked(th, "203.0.113.9", "uxs1") || blocked(th, "198.51.100.1", "uxs2") {
		t.Fatal("blocked too widely")
	}
	// a success while refused does not lift the refusal
	th.Success("198.51.100.1", "uxs1")
	if !blocked(th, "198.51.100.1", "uxs1") {
		t.Fatal("lifted by a success")
	}
	c.add(15 * time.Minute)
	if blocked(th, "198.51.100.1", "uxs1") {
		t.Fatal("still blocked")
	}
}

func TestThrottleWindowAndSuccess(t *testing.T) {
	c := &clock{time.Unix(1797480000, 0)}
	th := testThrottle(c)
	for i := 0; i < 4; i++ {
		th.Fail("198.51.100.1", "uxs1")
	}
	c.add(16 * time.Minute) // the window passed: counting starts again
	for i := 0; i < 4; i++ {
		th.Fail("198.51.100.1", "uxs1")
	}
	if blocked(th, "198.51.100.1", "uxs1") {
		t.Fatal("old failures counted")
	}
	th.Success("198.51.100.1", "uxs1")
	for i := 0; i < 4; i++ {
		th.Fail("198.51.100.1", "uxs1")
	}
	if blocked(th, "198.51.100.1", "uxs1") {
		t.Fatal("a success did not reset")
	}
}

func TestThrottleAddress(t *testing.T) {
	c := &clock{time.Unix(1797480000, 0)}
	th := testThrottle(c)
	for i := 0; i < 30; i++ { // one guess at each of many names
		th.Fail("198.51.100.1", fmt.Sprintf("u%d", i))
	}
	if !blocked(th, "198.51.100.1", "anyone") || blocked(th, "198.51.100.2", "anyone") {
		t.Fatal("address limit")
	}
}

func TestThrottleMemory(t *testing.T) {
	c := &clock{time.Unix(1797480000, 0)}
	th := testThrottle(c)
	for i := 0; i < 1000; i++ {
		th.Fail(fmt.Sprintf("10.0.%d.%d", i/256, i%256), "x")
	}
	c.add(time.Hour)
	for i := 0; i < 24; i++ { // the 1024th failure sweeps
		th.Fail("10.9.9.9", "x")
	}
	if n := th.size(); n != 2 {
		t.Fatalf("%d marks kept", n)
	}
	var none *Throttle
	none.Fail("a", "b")
	none.Success("a", "b")
	if blocked(none, "a", "b") {
		t.Fatal("nil throttle blocks")
	}
}
