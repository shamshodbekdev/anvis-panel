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

// openssl passwd -6 -salt abcdefgh12345678 'pässwörd:1'
func TestSHA512CryptMatchesOpenSSL(t *testing.T) {
	got, _ := SHA512CryptSalt("pässwörd:1", "abcdefgh12345678", DefaultRounds)
	if got != "$6$abcdefgh12345678$iPLcTpgl8YofRbmz6jK/iCTAv/JkRqPJIM5iHOikJPdAqIbBGLvr98AlYe3bATn6Iwh11X9AKNc8ZneZxcVqq0" {
		t.Error(got)
	}
}
