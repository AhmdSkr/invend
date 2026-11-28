package costing

import (
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

func openStockDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	for _, sku := range []string{"A", "B"} {
		_, err := d.ExecContext(t.Context(),
			"INSERT INTO items (sku, name, created_at, updated_at) VALUES (?, ?, 0, 0)", sku, sku)
		if err != nil {
			t.Fatalf("add item: %v", err)
		}
	}
	return d
}

func stockRows(t *testing.T, d *db.DB) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM item_stock").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func inTestTx(t *testing.T, d *db.DB, f func(tx *sql.Tx)) {
	t.Helper()
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	f(tx)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadOfAnItemWithNoRowIsTheZeroStock(t *testing.T) {
	d := openStockDB(t)
	inTestTx(t, d, func(tx *sql.Tx) {
		got, err := Load(t.Context(), tx, 1)
		if err != nil || got != (Stock{}) {
			t.Errorf("Load = %+v, %v; want the zero Stock", got, err)
		}
	})
	if n := stockRows(t, d); n != 0 {
		t.Errorf("Load made %d rows, want none", n)
	}
}

func TestLoadReadsOnThePoolToo(t *testing.T) {
	d := openStockDB(t)
	inTestTx(t, d, func(tx *sql.Tx) {
		if err := Apply(t.Context(), tx, 1, Stock{Quantity: 3, Value: 3000}); err != nil {
			t.Fatal(err)
		}
	})
	got, err := Load(t.Context(), d, 1)
	if err != nil || got != (Stock{Quantity: 3, Value: 3000}) {
		t.Errorf("Load = %+v, %v; want 3 units worth 3000", got, err)
	}
}

func TestApplyMakesTheRowOnFirstUseAndThenChangesIt(t *testing.T) {
	d := openStockDB(t)
	steps := []Stock{{Quantity: 3, Value: 3000}, {Quantity: 7, Value: 7400}}
	for _, want := range steps {
		inTestTx(t, d, func(tx *sql.Tx) {
			if err := Apply(t.Context(), tx, 1, want); err != nil {
				t.Fatalf("Apply(%+v): %v", want, err)
			}
			got, err := Load(t.Context(), tx, 1)
			if err != nil || got != want {
				t.Errorf("Load = %+v, %v; want %+v", got, err, want)
			}
		})
		if n := stockRows(t, d); n != 1 {
			t.Errorf("%d rows after applying %+v, want 1", n, want)
		}
	}
	inTestTx(t, d, func(tx *sql.Tx) {
		if got, _ := Load(t.Context(), tx, 2); got != (Stock{}) {
			t.Errorf("another item holds %+v, want none", got)
		}
	})
}

func TestApplyOfWhatTheTableRefusesFailsAndKeepsTheOldRow(t *testing.T) {
	tests := []struct {
		name string
		s    Stock
	}{
		{"value with nothing on hand", Stock{Quantity: 0, Value: 5}},
		{"quantity over its limit", Stock{Quantity: MaxQuantity + 1, Value: 0}},
		{"a negative value", Stock{Quantity: 1, Value: -1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openStockDB(t)
			inTestTx(t, d, func(tx *sql.Tx) {
				if err := Apply(t.Context(), tx, 1, Stock{Quantity: 2, Value: 20}); err != nil {
					t.Fatal(err)
				}
			})
			tx, err := d.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err := Apply(t.Context(), tx, 1, tt.s); err == nil {
				t.Errorf("Apply(%+v) was accepted", tt.s)
			}
			tx.Rollback()
			inTestTx(t, d, func(tx *sql.Tx) {
				if got, _ := Load(t.Context(), tx, 1); got != (Stock{Quantity: 2, Value: 20}) {
					t.Errorf("stock is %+v, want it kept", got)
				}
			})
		})
	}
}

// stockWrite finds a statement that changes item_stock.
var stockWrite = regexp.MustCompile(`(?is)\b(insert\s+(or\s+\w+\s+)?into|replace\s+into|update|delete\s+from)\s+"?item_stock\b`)

// TestOnlyCostingWritesItemStock keeps the stock table's writes in one place:
// no code or query file under internal, outside this package and the
// migrations, may hold a statement that changes it.
func TestOnlyCostingWritesItemStock(t *testing.T) {
	root := filepath.Join("..")
	checked := 0
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			if e.Name() == "costing" || e.Name() == "migrations" {
				return filepath.SkipDir
			}
			return nil
		}
		name := e.Name()
		isCode := strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
		if !isCode && !strings.HasSuffix(name, ".sql") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked++
		if stockWrite.Match(b) {
			t.Errorf("%s writes item_stock; only internal/costing may", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 10 {
		t.Errorf("only %d files were checked, the walk is not reaching the packages", checked)
	}
}

func TestTheStockWritePatternSeesEachKindOfWrite(t *testing.T) {
	for _, s := range []string{
		"INSERT INTO item_stock (a) VALUES (1)",
		"insert or replace into item_stock VALUES (1)",
		"UPDATE item_stock SET value = 0",
		"DELETE\nFROM item_stock",
		"REPLACE INTO item_stock VALUES (1)",
	} {
		if !stockWrite.MatchString(s) {
			t.Errorf("%q is not seen as a write", s)
		}
	}
	if stockWrite.MatchString("SELECT quantity FROM item_stock WHERE item_id = ?") {
		t.Error("a read is seen as a write")
	}
}
