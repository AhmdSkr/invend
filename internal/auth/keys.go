package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// keyPrefix marks a string as an Invend user key, so one pasted into the wrong
// place is recognisable.
const keyPrefix = "inu_"

// setupAlphabet has no characters that read alike (0/O, 1/I/L) and no lower
// case, so a code copied by hand from a log comes out right.
const setupAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

const setupCodeLen = 20

const maxUsernameLen = 32

// newKey returns a fresh key and the hash to store for it. crypto/rand.Read
// never returns an error; it crashes the program instead.
func newKey() (key string, hash []byte) {
	b := make([]byte, 32)
	rand.Read(b)
	key = keyPrefix + hex.EncodeToString(b)
	return key, digest(key)
}

// newToken returns a fresh session token, ready for a cookie, and its hash.
func newToken() (token string, hash []byte) {
	b := make([]byte, 32)
	rand.Read(b)
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, digest(token)
}

// digest hashes a secret as given rather than decoded, so only the exact
// string that was issued matches.
func digest(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// CheckUsername returns ErrInvalidUsername unless name is 1 to 32 letters,
// digits, dots, underscores and hyphens.
func CheckUsername(name string) error {
	if len(name) == 0 || len(name) > maxUsernameLen {
		return ErrInvalidUsername
	}
	for _, c := range []byte(name) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '.', c == '_', c == '-':
		default:
			return ErrInvalidUsername
		}
	}
	return nil
}

// NewSetupCode returns a code for creating root on first run. It is never
// stored: the caller keeps it in memory.
func NewSetupCode() string {
	// Bytes at or above the largest multiple of the alphabet's size are
	// skipped, so every character is equally likely.
	limit := byte(256 - 256%len(setupAlphabet))
	code := make([]byte, 0, setupCodeLen)
	buf := make([]byte, setupCodeLen*2)
	for len(code) < setupCodeLen {
		rand.Read(buf)
		for _, b := range buf {
			if b < limit && len(code) < setupCodeLen {
				code = append(code, setupAlphabet[int(b)%len(setupAlphabet)])
			}
		}
	}
	return string(code)
}

// SetupCodeMatches reports whether entered is the code, in time that does not
// depend on where they differ. Case and surrounding space are forgiven
// because the code is typed by hand. An empty code, such as one already
// used and cleared, matches nothing.
func SetupCodeMatches(code, entered string) bool {
	if code == "" {
		return false
	}
	entered = strings.ToUpper(strings.TrimSpace(entered))
	return subtle.ConstantTimeCompare([]byte(code), []byte(entered)) == 1
}
