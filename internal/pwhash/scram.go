package pwhash

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

// SCRAMIterations is PostgreSQL's own default (scram_iterations).
const SCRAMIterations = 4096

// PostgresSCRAM is the SCRAM-SHA-256 verifier PostgreSQL stores for a password (RFC 5802,
// RFC 7677), with a random 16-byte salt: "SCRAM-SHA-256$<iter>:<salt>$<StoredKey>:<ServerKey>".
// The server takes it in CREATE/ALTER ROLE … PASSWORD as it is; the password never leaves.
func PostgresSCRAM(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	return PostgresSCRAMSalt(password, salt, SCRAMIterations)
}

// PostgresSCRAMSalt is PostgresSCRAM with the salt and iteration count given.
func PostgresSCRAMSalt(password string, salt []byte, iterations int) (string, error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", err
	}
	mac := func(key []byte, msg string) []byte {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(msg))
		return h.Sum(nil)
	}
	stored := sha256.Sum256(mac(salted, "Client Key"))
	server := mac(salted, "Server Key")
	b := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, b(salt), b(stored[:]), b(server)), nil
}
