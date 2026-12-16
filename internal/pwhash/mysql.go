package pwhash

import (
	"crypto/sha1"
	"encoding/hex"
	"strings"
)

// MySQLNative returns password as MySQL's mysql_native_password stores it:
// "*" and the upper-case hex of SHA1(SHA1(password)). Database users get it through
// "IDENTIFIED WITH mysql_native_password AS", so the password never reaches the node.
func MySQLNative(password string) string {
	first := sha1.Sum([]byte(password))
	second := sha1.Sum(first[:])
	return "*" + strings.ToUpper(hex.EncodeToString(second[:]))
}
