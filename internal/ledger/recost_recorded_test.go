package ledger

import (
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

// recordedRow is a row of the recorded ledger.
type recordedRow struct {
	kind                        string
	documentID, lineNo, version int64
	quantity                    int64
}

// recordedRows are the rows of the recorded ledger, in a fixed order.
func recordedRows(t *testing.T, d *db.DB) []recordedRow {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "SELECT kind, document_id, line_no, version, quantity FROM ledger_recorded ORDER BY kind, document_id, line_no, version")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []recordedRow
	for rows.Next() {
		var r recordedRow
		if err := rows.Scan(&r.kind, &r.documentID, &r.lineNo, &r.version, &r.quantity); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// saleRecorded are the recorded rows of one sale.
func saleRecorded(rows []recordedRow, saleID int64) []recordedRow {
	return slices.DeleteFunc(slices.Clone(rows), func(r recordedRow) bool { return r.kind != "sale" || r.documentID != saleID })
}

// historyRows counts the kept versions of a sale's lines.
func historyRows(t *testing.T, d *db.DB, saleID int64) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM sale_lines_history WHERE sale_id = ?", saleID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestARecostAddsNoRowToTheRecordedLedger(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// run changes the store and returns the document it changed.
		run func(t *testing.T, p *Purchases, s *Sales, p2 int64, sales []Sale) (kind string, id int64)
	}{
		{"a purchase edit", func(t *testing.T, p *Purchases, _ *Sales, p2 int64, _ []Sale) (string, int64) {
			// One more unit, so the edit moves stock, and a dearer cost, so it re-costs the sales.
			if _, err := p.Edit(t.Context(), actor, p2, edit(1, buy(1, 5, "12.00"))); err != nil {
				t.Fatalf("Edit = %v", err)
			}
			return "purchase", p2
		}},
		{"a sale void", func(t *testing.T, _ *Purchases, s *Sales, _ int64, sales []Sale) (string, int64) {
			if _, err := s.Void(t.Context(), actor, sales[0].ID, 1); err != nil {
				t.Fatalf("Void = %v", err)
			}
			return "sale", sales[0].ID
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, p, s := openStore(t)
			p2, sales := workedExample(t, p, s)
			recosted := sales[2]
			before := recordedRows(t, d)
			beforeSale, beforeHistory := saleRecorded(before, recosted.ID), historyRows(t, d, recosted.ID)

			kind, id := tt.run(t, p, s, p2, sales)

			if got := saleLine(t, d, recosted.ID, 1); got.cause != "recost" || got.version != 2 {
				t.Fatalf("sale %d line = %+v, want a recost at version 2", recosted.ID, got)
			}
			if got := historyRows(t, d, recosted.ID); got != beforeHistory+1 {
				t.Errorf("sale %d history = %d rows, want %d: the old version kept", recosted.ID, got, beforeHistory+1)
			}
			after := recordedRows(t, d)
			if got := saleRecorded(after, recosted.ID); !slices.Equal(got, beforeSale) {
				t.Errorf("sale %d recorded = %+v, want %+v: a recost moves no stock", recosted.ID, got, beforeSale)
			}
			var added []recordedRow
			for _, r := range after {
				if !slices.Contains(before, r) {
					added = append(added, r)
				}
			}
			if len(added) != 1 || added[0].kind != kind || added[0].documentID != id || added[0].version != 2 {
				t.Errorf("rows added = %+v, want one, of %s %d at version 2", added, kind, id)
			}
			if len(after) != len(before)+1 {
				t.Errorf("recorded = %d rows, want %d", len(after), len(before)+1)
			}
		})
	}
}
