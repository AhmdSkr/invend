package idempotency

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"testing"
)

func TestHashMatchesSHA256OfTheFields(t *testing.T) {
	want := sha256.New()
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], 3)
	want.Write(n[:])
	want.Write([]byte("buy"))
	binary.BigEndian.PutUint64(n[:], 2)
	want.Write(n[:])
	want.Write([]byte("ab"))
	binary.BigEndian.PutUint64(n[:], 7)
	want.Write(n[:])

	got := NewHash("buy").String("ab").Int64(7).Sum()
	if len(got) != 32 {
		t.Fatalf("Sum is %d bytes, want 32", len(got))
	}
	if !bytes.Equal(got, want.Sum(nil)) {
		t.Errorf("Sum = %x, want %x", got, want.Sum(nil))
	}
}

func TestHashIsStableAndTrimsStrings(t *testing.T) {
	a := NewHash("buy").String("Acme").Count(2).Int64(5).Sum()
	b := NewHash("buy").String("  Acme\t\n").Count(2).Int64(5).Sum()
	if !bytes.Equal(a, b) {
		t.Errorf("same fields hash apart: %x and %x", a, b)
	}
	if !bytes.Equal(a, NewHash("buy").String("Acme").Count(2).Int64(5).Sum()) {
		t.Error("the same fields hashed twice differ")
	}
}

func TestHashDiffers(t *testing.T) {
	tests := []struct {
		name string
		a, b *Hash
	}{
		{"tag", NewHash("buy").String("x"), NewHash("sell").String("x")},
		{"string", NewHash("buy").String("x"), NewHash("buy").String("y")},
		{"int", NewHash("buy").Int64(1), NewHash("buy").Int64(2)},
		{"count", NewHash("buy").Count(1), NewHash("buy").Count(2)},
		{"order", NewHash("buy").String("x").Int64(1), NewHash("buy").Int64(1).String("x")},
		{"extra field", NewHash("buy").String("x"), NewHash("buy").String("x").String("")},
		{"empty string", NewHash("buy").String(""), NewHash("buy")},
		{"concatenation", NewHash("buy").String("ab").String("c"), NewHash("buy").String("a").String("bc")},
		{"tag and field", NewHash("ab").String("c"), NewHash("a").String("bc")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if bytes.Equal(tt.a.Sum(), tt.b.Sum()) {
				t.Errorf("both hash to %x", tt.a.Sum())
			}
		})
	}
}
