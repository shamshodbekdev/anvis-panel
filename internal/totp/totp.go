// Package totp implements time-based one-time passwords (RFC 6238 over RFC 4226): the
// six-digit, thirty-second, HMAC-SHA1 codes every authenticator app shows.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	Digits = 6
	Period = 30 // seconds
	// Skew is how many periods a code may be early or late (clocks drift; people type slowly).
	Skew = 1
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns a random 160-bit secret in base32, as authenticator apps take it.
func NewSecret() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system's random source failing is not recoverable
	}
	return b32.EncodeToString(b)
}

// Decode reads a base32 secret (spaces and lower case allowed).
func Decode(secret string) ([]byte, error) {
	s := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	k, err := b32.DecodeString(strings.TrimRight(s, "="))
	if err != nil || len(k) < 10 {
		return nil, fmt.Errorf("totp: not a base32 secret of 80 bits or more")
	}
	return k, nil
}

// Step is the period number of t.
func Step(t time.Time) int64 { return t.Unix() / Period }

// Code is the code of key at period step (RFC 4226 dynamic truncation), digits long.
func Code(key []byte, step int64, digits int) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for i := 0; i < digits; i++ {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", digits, bin%mod)
}

// Verify checks code against key at time now, allowing Skew periods either way. It
// returns the period the code belongs to: the caller refuses a period not later than
// the last one used, so a code works once. Codes of other lengths never match.
func Verify(key []byte, code string, now time.Time) (step int64, ok bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != Digits {
		return 0, false
	}
	cur := Step(now)
	for d := int64(-Skew); d <= Skew; d++ {
		if subtle.ConstantTimeCompare([]byte(Code(key, cur+d, Digits)), []byte(code)) == 1 {
			return cur + d, true
		}
	}
	return 0, false
}

// URI is the otpauth:// address authenticator apps read from a QR code.
func URI(issuer, account, secret string) string {
	label := url.PathEscape(issuer) + ":" + url.PathEscape(account)
	q := url.Values{"secret": {secret}, "issuer": {issuer}, "algorithm": {"SHA1"},
		"digits": {fmt.Sprint(Digits)}, "period": {fmt.Sprint(Period)}}
	return "otpauth://totp/" + label + "?" + q.Encode()
}
