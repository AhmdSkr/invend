package main

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestRun_Usage(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"no command", nil},
		{"unknown command", []string{"deploy"}},
		{"stray argument", []string{"build", "extra"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Usage errors come before any fetch, so this needs no network.
			if err := run(t.Context(), t.TempDir(), io.Discard, tt.args); !errors.Is(err, errUsage) {
				t.Errorf("error %v, want usage", err)
			}
		})
	}
}

func TestCompare(t *testing.T) {
	if err := compare([]byte("a{}"), []byte("a{}"), "app.css"); err != nil {
		t.Errorf("identical files: %v", err)
	}
	err := compare([]byte("a{}b{}"), []byte("a{}"), "app.css")
	if err == nil {
		t.Fatal("differing files: no error")
	}
	if !strings.Contains(err.Error(), fixCommand) {
		t.Errorf("error %q does not name %q", err, fixCommand)
	}
}
