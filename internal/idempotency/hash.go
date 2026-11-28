package idempotency

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"strings"
)

// Hash builds the request hash of one create. Every kind of request builds
// its hash the same way: the kind's fixed tag, then its fields as read, in a
// fixed order.
type Hash struct{ h hash.Hash }

// NewHash starts a hash with tag, which names the kind of request.
func NewHash(tag string) *Hash {
	return (&Hash{h: sha256.New()}).String(tag)
}

// String adds s, trimmed of white space. It is written with an 8-byte
// big-endian length, so ("ab", "c") and ("a", "bc") hash apart.
func (h *Hash) String(s string) *Hash {
	s = strings.TrimSpace(s)
	h.Int64(int64(len(s)))
	h.h.Write([]byte(s))
	return h
}

// Int64 adds n as 8 big-endian bytes.
func (h *Hash) Int64(n int64) *Hash {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(n))
	h.h.Write(b[:])
	return h
}

// Count adds the number of entries that follow, so lists of different
// lengths hash apart.
func (h *Hash) Count(n int) *Hash {
	return h.Int64(int64(n))
}

// Sum returns the 32 raw bytes of the SHA-256 of what was added.
func (h *Hash) Sum() []byte {
	return h.h.Sum(nil)
}
