package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckUsername(t *testing.T) {
	tests := []struct {
		name  string
		input string
		valid bool
	}{
		{"letters digits and punctuation", "Ann.B_c-9", true},
		{"one character", "a", true},
		{"32 characters", strings.Repeat("a", 32), true},
		{"empty", "", false},
		{"33 characters", strings.Repeat("a", 33), false},
		{"space", "ann b", false},
		{"at sign", "ann@b", false},
		{"non-ASCII letter", "anné", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckUsername(tt.input)
			if tt.valid && err != nil {
				t.Errorf("CheckUsername(%q) = %v, want nil", tt.input, err)
			}
			if !tt.valid && !errors.Is(err, ErrInvalidUsername) {
				t.Errorf("CheckUsername(%q) = %v, want ErrInvalidUsername", tt.input, err)
			}
		})
	}
}

func TestNewSetupCodeUsesOnlyTheUnambiguousAlphabet(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		code := NewSetupCode()
		if len(code) != 20 {
			t.Fatalf("code %q has length %d, want 20", code, len(code))
		}
		if i := strings.IndexFunc(code, func(r rune) bool { return !strings.ContainsRune(setupAlphabet, r) }); i >= 0 {
			t.Fatalf("code %q has %q, outside the alphabet", code, code[i])
		}
		if seen[code] {
			t.Fatalf("code %q issued twice", code)
		}
		seen[code] = true
	}
	for _, c := range "0O1IlL" {
		if strings.ContainsRune(setupAlphabet, c) {
			t.Errorf("alphabet has look-alike %q", c)
		}
	}
}

func TestSetupCodeMatches(t *testing.T) {
	const code = "ABCDEFGHJK2345678923"
	tests := []struct {
		name    string
		code    string
		entered string
		want    bool
	}{
		{"exact", code, code, true},
		{"lower case and spaces", code, "  abcdefghjk2345678923\n", true},
		{"one character off", code, "ABCDEFGHJK2345678924", false},
		{"too short", code, "ABCDEFGHJK", false},
		{"empty entry", code, "", false},
		{"cleared code matches nothing", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SetupCodeMatches(tt.code, tt.entered); got != tt.want {
				t.Errorf("SetupCodeMatches(%q, %q) = %v, want %v", tt.code, tt.entered, got, tt.want)
			}
		})
	}
}
