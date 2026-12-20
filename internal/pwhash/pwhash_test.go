package pwhash

import (
	"strings"
	"testing"
)

// Vectors from the SHA-crypt specification (Drepper), plus the default-rounds case.
func TestSHA512CryptSpecVectors(t *testing.T) {
	for _, tc := range []struct {
		salt, pw string
		rounds   int
		want     string
	}{
		{"saltstring", "Hello world!", 5000,
			"$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"},
		{"saltstringsaltstring", "Hello world!", 10000,
			"$6$rounds=10000$saltstringsaltst$OW1/O6BYHV6BcXZu8QVeXbDWra3Oeqh0sbHbbMCVNSnCM/UrjmM0Dp8vOuZeHBy/YTBmSK6H9qs/y3RnOaw5v."},
		{"roundstoolow", "the minimum number is still observed", 10,
			"$6$rounds=1000$roundstoolow$kUMsbe306n21p9R.FRkW3IGn.S9NPN0x50YhH1xhLsPuWGsUSklZt58jaTfF4ZEQpyUNGc0dqbpBYYBaHHrsX."},
	} {
		got, err := SHA512CryptSalt(tc.pw, tc.salt, tc.rounds)
		if err != nil || got != tc.want {
			t.Errorf("%q: got %q %v", tc.salt, got, err)
		}
	}
}

func TestSHA512CryptSalts(t *testing.T) {
	a, _ := SHA512Crypt("pw")
	b, _ := SHA512Crypt("pw")
	if a == b || !strings.HasPrefix(a, "$6$") || len(strings.Split(a, "$")[2]) != 16 {
		t.Errorf("%q %q", a, b)
	}
	if _, err := SHA512CryptSalt("pw", "a:b", 5000); err == nil {
		t.Error("a salt with ':' accepted")
	}
}

// Reference values made with Dovecot's own `doveadm pw -s CRAM-MD5 -p <password>`.
func TestCRAMMD5MatchesDoveadm(t *testing.T) {
	for pw, want := range map[string]string{
		"secret":                "cd3ba7deaad6e5ca23448ba42e379747a9e0f7f1fbc00c8a81bbaac395731b56",
		"pässwörd:1":            "502f218fedc448e6e3037c3daa19901f160e6976e0f2f82b403ec4b732f0f28f",
		strings.Repeat("x", 80): "ff6454343902c25cfaf14768b382dae3172680a33b4792a34267ff0628fbfe89", // longer than a block
	} {
		if got := CRAMMD5(pw); got != "{CRAM-MD5}"+want {
			t.Errorf("%q: %s", pw[:min(len(pw), 8)], got)
		}
	}
}

// openssl passwd -6 -salt abcdefgh12345678 'pässwörd:1'
func TestSHA512CryptMatchesOpenSSL(t *testing.T) {
	got, _ := SHA512CryptSalt("pässwörd:1", "abcdefgh12345678", DefaultRounds)
	if got != "$6$abcdefgh12345678$iPLcTpgl8YofRbmz6jK/iCTAv/JkRqPJIM5iHOikJPdAqIbBGLvr98AlYe3bATn6Iwh11X9AKNc8ZneZxcVqq0" {
		t.Error(got)
	}
}

// MySQL's documented value for 'password' (and the server's own, checked by
// agent/tests/mail_it.py signing in with it).
func TestMySQLNative(t *testing.T) {
	if got := MySQLNative("password"); got != "*2470C0C06DEE42FD1618BB99005ADCA2EC9D1E19" {
		t.Error(got)
	}
}

// The verifier for this password and salt as agent/tests/pg_it.py computes it with Python's
// hashlib (RFC 5802/7677) — the one a real PostgreSQL accepts there.
func TestPostgresSCRAM(t *testing.T) {
	got, err := PostgresSCRAMSalt("Pa-ssw0rd-a", []byte("0123456789abcdef"), 4096)
	if err != nil {
		t.Fatal(err)
	}
	want := "SCRAM-SHA-256$4096:MDEyMzQ1Njc4OWFiY2RlZg==$" + scramWant
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	a, _ := PostgresSCRAM("x")
	b, _ := PostgresSCRAM("x")
	if a == b || len(a) < 60 {
		t.Fatalf("salts: %s %s", a, b)
	}
}

const scramWant = "Cfv9DxUAZmLaphtgrln4kZe/Njfa6OWe7TpDBtF2lyo=:zHnivl3wzXj6aNkEvudeK0vu/Vl8YyIWMw0dAZusTM0="
