package catalog

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

var (
	sqlLineComment = regexp.MustCompile(`--[^\n]*`)
	// The SET clause of an UPDATE, including the one after ON CONFLICT DO.
	setClause = regexp.MustCompile(`(?is)\bUPDATE\b.*?\bSET\b(.*?)(?:\bWHERE\b|\bRETURNING\b|\z)`)
	// The column version as an assignment target: first in the clause or after a comma.
	versionAssigned = regexp.MustCompile(`(?i)(?:^|,)\s*version\s*=`)
)

// setsVersion reports whether an UPDATE in query assigns the version column.
// The database raises it with a trigger; a query that sets it too stops the
// trigger from writing a history row.
func setsVersion(query string) bool {
	query = sqlLineComment.ReplaceAllString(query, "")
	for _, m := range setClause.FindAllStringSubmatch(query, -1) {
		if versionAssigned.MatchString(m[1]) {
			return true
		}
	}
	return false
}

func TestSetsVersion(t *testing.T) {
	tests := []struct {
		name     string
		query    string
		expected bool
	}{
		{"version raised by hand", "UPDATE users SET name = ?, version = version + 1 WHERE id = ?;", true},
		{"version first", "UPDATE items SET version=? WHERE id = ?;", true},
		{"upper case", "UPDATE items SET Name = ?,\n\tVERSION = ? WHERE id = ?;", true},
		{"after conflict", "INSERT INTO t (id) VALUES (1) ON CONFLICT (id) DO UPDATE SET version = 2;", true},
		{"key version", "UPDATE sessions SET key_version = key_version + 1 WHERE id = ?;", false},
		{"key version beside name", "UPDATE users SET name = ?, key_version = key_version + 1 WHERE id = ?;", false},
		{"version only in where", "UPDATE users SET name = ? WHERE id = ? AND version = ?;", false},
		{"comment mentions version", "-- The database raises the version.\nUPDATE users SET name = ? WHERE id = ?;", false},
		{"trailing comment", "UPDATE users SET name = ? -- version = 1\nWHERE id = ?;", false},
		{"select", "SELECT id, version FROM users WHERE version = ?;", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := setsVersion(tt.query); got != tt.expected {
				t.Errorf("setsVersion(%q) = %v, want %v", tt.query, got, tt.expected)
			}
		})
	}
}

func TestQueriesLeaveVersionToTrigger(t *testing.T) {
	files, err := os.ReadDir("queries")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if filepath.Ext(f.Name()) != ".sql" {
			continue
		}
		body, err := os.ReadFile(filepath.Join("queries", f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if setsVersion(string(body)) {
			t.Errorf("queries/%s sets version; only the trigger may, or no history row is written", f.Name())
		}
	}
}
