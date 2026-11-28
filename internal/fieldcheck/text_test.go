package fieldcheck

import (
	"strings"
	"testing"
)

func TestTextIsCheckedAndTrimmed(t *testing.T) {
	required := Rule{Label: "a thing", MaxLen: 10, Required: true}
	optional := Rule{Label: "a thing", MaxLen: 10}
	lines := Rule{Label: "a thing", MaxLen: 2000, AllowsLines: true}
	tests := []struct {
		name string
		rule Rule
		in   string
		want string
		ok   bool
	}{
		{"trimmed", required, "  KIT-1 ", "KIT-1", true},
		{"limit in code points", required, strings.Repeat("é", 10), strings.Repeat("é", 10), true},
		{"over the limit in code points", required, strings.Repeat("a", 11), "", false},
		{"required and empty", required, "", "", false},
		{"required and only spaces", required, "   ", "", false},
		{"optional and empty", optional, "", "", true},
		{"optional and only spaces", optional, "  ", "", true},
		{"control character", required, "KIT\x01", "", false},
		{"tab inside", required, "KIT\t1", "", false},
		{"line break inside", required, "Kit\nBox", "", false},
		{"delete character", optional, "box\x7f", "", false},
		{"c1 control inside", required, "K\u0085it", "", false},
		{"not utf-8", required, "KIT\xff", "", false},
		{"lines trimmed", lines, " \n Kit \n", "Kit", true},
		{"lines keep line breaks and tabs", lines, "a\n\tb", "a\n\tb", true},
		{"lines crlf becomes lf", lines, "a\r\nb", "a\nb", true},
		{"lines lone cr becomes lf", lines, "a\rb", "a\nb", true},
		{"lines counted after crlf", Rule{Label: "a thing", MaxLen: 4, AllowsLines: true}, "a\r\nb\r\n", "a\nb", true},
		{"lines with a bell", lines, "a\ab", "", false},
		{"lines not utf-8", lines, "\xc3", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Text(tt.in, tt.rule)
			if !tt.ok {
				if err == nil {
					t.Errorf("Text(%q) = %q, want a refusal", tt.in, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("Text(%q) = %q, %v; want %q", tt.in, got, err, tt.want)
			}
		})
	}
}

func TestTextRefusalsSayWhy(t *testing.T) {
	rule := Rule{Label: "a thing", MaxLen: 3, Required: true}
	lines := Rule{Label: "a thing", MaxLen: 3, AllowsLines: true}
	tests := []struct {
		name string
		rule Rule
		in   string
		want string
	}{
		{"not utf-8", rule, "\xff", "a thing must be valid UTF-8 text"},
		{"required", rule, " ", "a thing is required"},
		{"too long", rule, "abcd", "a thing is at most 3 characters"},
		{"control character", rule, "a\x01", "a thing can't hold control characters"},
		{"control character where lines are allowed", lines, "a\x01", "a thing can't hold control characters other than line breaks and tabs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Text(tt.in, tt.rule)
			if err == nil || err.Error() != tt.want {
				t.Errorf("Text(%q) error = %v, want %q", tt.in, err, tt.want)
			}
		})
	}
}
