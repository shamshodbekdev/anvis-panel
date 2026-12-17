package totp

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// RFC 6238, appendix B: the SHA-1 seed and its eight-digit codes.
func TestRFC6238Vectors(t *testing.T) {
	key := []byte("12345678901234567890")
	for _, v := range []struct {
		unix int64
		code string
	}{
		{59, "94287082"}, {1111111109, "07081804"}, {1111111111, "14050471"},
		{1234567890, "89005924"}, {2000000000, "69279037"}, {20000000000, "65353130"},
	} {
		if got := Code(key, v.unix/Period, 8); got != v.code {
			t.Errorf("%d: %s, want %s", v.unix, got, v.code)
		}
		// six digits are the last six of the same number
		if got := Code(key, v.unix/Period, 6); got != v.code[2:] {
			t.Errorf("%d: %s, want %s", v.unix, got, v.code[2:])
		}
	}
}

func TestVerify(t *testing.T) {
	key := []byte("12345678901234567890")
	now := time.Unix(1234567890, 0)
	cur := Step(now)
	for d, want := range map[int64]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		step, ok := Verify(key, Code(key, cur+d, 6), now)
		if ok != want || (ok && step != cur+d) {
			t.Errorf("skew %d: %v %d", d, ok, step)
		}
	}
	c := Code(key, cur, 6)
	if _, ok := Verify(key, c[:3]+" "+c[3:], now); !ok {
		t.Error("a code typed with a space")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", Code(key, cur, 8)} {
		if _, ok := Verify(key, bad, now); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSecrets(t *testing.T) {
	s := NewSecret()
	if len(s) != 32 {
		t.Fatalf("%q", s)
	}
	k, err := Decode(strings.ToLower(s[:4] + " " + s[4:]))
	if err != nil || len(k) != 20 {
		t.Fatal(k, err)
	}
	for _, bad := range []string{"", "not base32!", "AAAA"} {
		if _, err := Decode(bad); err == nil {
			t.Errorf("%q decoded", bad)
		}
	}
	u, err := url.Parse(URI("Anvis Panel", "uxs1", s))
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" || u.Path != "/Anvis Panel:uxs1" ||
		u.Query().Get("secret") != s || u.Query().Get("issuer") != "Anvis Panel" || u.Query().Get("digits") != "6" {
		t.Fatalf("%v %v", u, err)
	}
}
