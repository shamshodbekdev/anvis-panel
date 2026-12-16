package pwhash

import (
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
)

// CRAMMD5 returns password as Dovecot's {CRAM-MD5} scheme: the MD5 states of HMAC-MD5
// after the outer and the inner padded key block, each as four little-endian words.
// The mail server's files use it so CRAM-MD5 sign-in keeps working for every mailbox.
func CRAMMD5(password string) string {
	key := []byte(password)
	if len(key) > 64 {
		sum := md5.Sum(key)
		key = sum[:]
	}
	var ipad, opad [64]byte
	copy(ipad[:], key)
	copy(opad[:], key)
	for i := range 64 {
		ipad[i] ^= 0x36
		opad[i] ^= 0x5c
	}
	out := make([]byte, 0, 32)
	for _, block := range [][64]byte{opad, ipad} {
		h := md5.New()
		h.Write(block[:])
		state, _ := h.(interface{ MarshalBinary() ([]byte, error) }).MarshalBinary()
		// "md5\x01", then the four state words big-endian
		for w := range 4 {
			out = binary.LittleEndian.AppendUint32(out, binary.BigEndian.Uint32(state[4+4*w:]))
		}
	}
	return "{CRAM-MD5}" + hex.EncodeToString(out)
}
