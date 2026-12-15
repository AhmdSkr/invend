package db_test

import (
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

func TestEveryDocumentTableHasACreatedAtIndexThatDateRangesUse(t *testing.T) {
	d, err := db.OpenWith(t.Context(), t.TempDir()+"/invend.db", db.Migrations())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	for _, table := range []string{"purchases", "sales", "refunds", "purchase_returns", "wastes", "stocktakes"} {
		t.Run(table, func(t *testing.T) {
			index := table + "_created_at"
			var n int
			if err := d.QueryRowContext(t.Context(),
				"SELECT count(*) FROM sqlite_master WHERE type = 'index' AND name = ? AND tbl_name = ?", index, table).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 1 {
				t.Fatalf("index %s missing", index)
			}
			rows, err := d.QueryContext(t.Context(),
				"EXPLAIN QUERY PLAN SELECT id FROM "+table+" AS d WHERE d.created_at >= ?", 0)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var plan []string
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, detail)
			}
			if !strings.Contains(strings.Join(plan, "\n"), index) {
				t.Errorf("plan %q does not use %s", plan, index)
			}
		})
	}
}
