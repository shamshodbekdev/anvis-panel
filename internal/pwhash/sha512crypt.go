// Package pwhash makes the password hashes the mail and FTP servers read from their
// files, so passwords never leave anvisd in the clear.
package pwhash

import (
	"crypto/rand"
	"crypto/sha512"
	"errors"
	"strconv"
	"strings"
)

const b64 = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// DefaultRounds is crypt(3)'s default for SHA-512 ("$6$" with no rounds= field).
const DefaultRounds = 5000

// SHA512Crypt returns password hashed as crypt(3) "$6$" (Ulrich Drepper's SHA-crypt),
// with a fresh 16-character salt and the default rounds.
func SHA512Crypt(password string) (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	salt := make([]byte, 16)
	for i, b := range raw {
		salt[i] = b64[int(b)%len(b64)]
	}
	return SHA512CryptSalt(password, string(salt), DefaultRounds)
}

// SHA512CryptSalt is SHA512Crypt with a given salt (at most 16 characters are used)
// and rounds (clamped to 1000..999999999 as crypt(3) does).
func SHA512CryptSalt(password, salt string, rounds int) (string, error) {
	if strings.ContainsAny(salt, "$:\n") {
		return "", errors.New("pwhash: bad salt")
	}
	if len(salt) > 16 {
		salt = salt[:16]
	}
	custom := rounds != DefaultRounds
	rounds = min(max(rounds, 1000), 999999999)
	p, s := []byte(password), []byte(salt)

	b := sha512.New()
	b.Write(p)
	b.Write(s)
	b.Write(p)
	sumB := b.Sum(nil)

	a := sha512.New()
	a.Write(p)
	a.Write(s)
	for n := len(p); n > 0; n -= 64 {
		a.Write(sumB[:min(n, 64)])
	}
	for n := len(p); n > 0; n >>= 1 {
		if n&1 != 0 {
			a.Write(sumB)
		} else {
			a.Write(p)
		}
	}
	sumA := a.Sum(nil)

	dp := sha512.New()
	for range len(p) {
		dp.Write(p)
	}
	pBytes := repeat(dp.Sum(nil), len(p))

	ds := sha512.New()
	for range 16 + int(sumA[0]) {
		ds.Write(s)
	}
	sBytes := repeat(ds.Sum(nil), len(s))

	c := sumA
	for i := range rounds {
		h := sha512.New()
		if i&1 != 0 {
			h.Write(pBytes)
		} else {
			h.Write(c)
		}
		if i%3 != 0 {
			h.Write(sBytes)
		}
		if i%7 != 0 {
			h.Write(pBytes)
		}
		if i&1 != 0 {
			h.Write(c)
		} else {
			h.Write(pBytes)
		}
		c = h.Sum(nil)
	}

	out := []byte("$6$")
	if custom {
		out = append(out, "rounds="+strconv.Itoa(rounds)+"$"...)
	}
	out = append(out, s...)
	out = append(out, '$')
	enc := func(x, y, z byte, n int) {
		v := uint(x)<<16 | uint(y)<<8 | uint(z)
		for ; n > 0; n-- {
			out = append(out, b64[v&63])
			v >>= 6
		}
	}
	for i := range 21 {
		x, y, z := i, i+21, i+42
		switch i % 3 {
		case 1:
			x, y, z = i+21, i+42, i
		case 2:
			x, y, z = i+42, i, i+21
		}
		enc(c[x], c[y], c[z], 4)
	}
	enc(0, 0, c[63], 2)
	return string(out), nil
}

func repeat(sum []byte, n int) []byte {
	out := make([]byte, 0, n)
	for len(out) < n {
		out = append(out, sum[:min(64, n-len(out))]...)
	}
	return out
}
