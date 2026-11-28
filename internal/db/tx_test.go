package db

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

const txSchema = `
CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL UNIQUE);
CREATE TRIGGER t_never_deleted BEFORE DELETE ON t
BEGIN
	SELECT RAISE(ABORT, 'never deleted');
END;`

func openTx(t *testing.T) *DB {
	t.Helper()
	return openT(t, filepath.Join(t.TempDir(), "tx.db"), migrations(map[string]string{"0001_a.sql": txSchema}))
}

func count(t *testing.T, q Querier) int {
	t.Helper()
	var n int
	if err := q.QueryRowContext(t.Context(), "SELECT count(*) FROM t").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestInTx(t *testing.T) {
	errStop := errors.New("stop")
	tests := []struct {
		name string
		f    func(tx *sql.Tx) error
		err  error
		rows int
	}{
		{
			name: "commits when f succeeds",
			f: func(tx *sql.Tx) error {
				_, err := tx.Exec("INSERT INTO t (v) VALUES ('a')")
				return err
			},
			rows: 1,
		},
		{
			name: "rolls back and returns f's error",
			f: func(tx *sql.Tx) error {
				if _, err := tx.Exec("INSERT INTO t (v) VALUES ('a')"); err != nil {
					return err
				}
				return errStop
			},
			err:  errStop,
			rows: 0,
		},
		{
			name: "rolls back on an early return before any write",
			f:    func(*sql.Tx) error { return errStop },
			err:  errStop,
			rows: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openTx(t)
			if err := InTx(t.Context(), d, tt.f); !errors.Is(err, tt.err) {
				t.Fatalf("err = %v, want %v", err, tt.err)
			}
			if got := count(t, d); got != tt.rows {
				t.Errorf("rows = %d, want %d", got, tt.rows)
			}
		})
	}
}

func TestQuerierIsSatisfiedByThePoolAndATransaction(t *testing.T) {
	d := openTx(t)
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	tests := []struct {
		name string
		q    Querier
	}{
		{"DB", d},
		{"sql.DB", d.DB},
		{"sql.Tx", tx},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := count(t, tt.q); got != 0 {
				t.Errorf("rows = %d, want 0", got)
			}
		})
	}
}

func TestErrorClassifiers(t *testing.T) {
	d := openTx(t)
	exec(t, d, "INSERT INTO t (v) VALUES ('a')")
	_, unique := d.ExecContext(t.Context(), "INSERT INTO t (v) VALUES ('a')")
	_, trigger := d.ExecContext(t.Context(), "DELETE FROM t")
	_, notNull := d.ExecContext(t.Context(), "INSERT INTO t (v) VALUES (NULL)")
	for name, err := range map[string]error{"unique": unique, "trigger": trigger, "not null": notNull} {
		if err == nil {
			t.Fatalf("%s statement succeeded", name)
		}
	}
	tests := []struct {
		name        string
		err         error
		wantUnique  bool
		wantTrigger bool
	}{
		{"unique violation", unique, true, false},
		{"wrapped unique violation", fmt.Errorf("add: %w", unique), true, false},
		{"trigger refusal", trigger, false, true},
		{"wrapped trigger refusal", fmt.Errorf("delete: %w", trigger), false, true},
		{"other constraint", notNull, false, false},
		{"plain error", errors.New("boom"), false, false},
		{"nil", nil, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsUniqueViolation(tt.err); got != tt.wantUnique {
				t.Errorf("IsUniqueViolation = %v, want %v", got, tt.wantUnique)
			}
			if got := IsTriggerRefusal(tt.err); got != tt.wantTrigger {
				t.Errorf("IsTriggerRefusal = %v, want %v", got, tt.wantTrigger)
			}
		})
	}
}
