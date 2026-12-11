package ledger

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/AhmdSkr/invend/internal/db"
)

// datedShop is a shop holding a purchase of 10 of item A and, after it, a sale
// of 5 of them, so that a document of every kind can be made.
type datedShop struct {
	d        *db.DB
	purchase int64
	sale     Sale
}

func openDatedShop(t *testing.T) datedShop {
	t.Helper()
	d, p := openShop(t)
	purchase := mustBuy(t, p, buy(1, 10, "1.00"))
	return datedShop{d: d, purchase: purchase, sale: mustSell(t, NewSales(d), sell(1, 5, "5.00"))}
}

// datedDocument is what a test needs of a document it made.
type datedDocument struct {
	id, version int64
	createdAt   time.Time
}

// documentKind makes and voids documents of one kind. headers and lines name
// its tables, and parent the lines' column holding the document's ID.
type documentKind struct {
	name                   string
	headers, lines, parent string
	create                 func(t *testing.T, s datedShop) (datedDocument, error)
	void                   func(t *testing.T, s datedShop, doc datedDocument) error
}

func documentKinds() []documentKind {
	return []documentKind{
		{
			name: "purchase", headers: "purchases", lines: "purchase_lines", parent: "purchase_id",
			create: func(t *testing.T, s datedShop) (datedDocument, error) {
				got, _, err := NewPurchases(s.d).Create(t.Context(), actor, "", NewPurchase{Lines: []NewLine{buy(1, 1, "2.00")}})
				return datedDocument{got.ID, got.Version, got.CreatedAt}, err
			},
			void: func(t *testing.T, s datedShop, doc datedDocument) error {
				_, err := NewPurchases(s.d).Void(t.Context(), actor, doc.id, doc.version)
				return err
			},
		},
		{
			name: "sale", headers: "sales", lines: "sale_lines", parent: "sale_id",
			create: func(t *testing.T, s datedShop) (datedDocument, error) {
				got, _, err := NewSales(s.d).Create(t.Context(), actor, "", NewSale{Lines: []NewSaleLine{sell(1, 1, "5.00")}})
				return datedDocument{got.ID, got.Version, got.CreatedAt}, err
			},
			void: func(t *testing.T, s datedShop, doc datedDocument) error {
				_, err := NewSales(s.d).Void(t.Context(), actor, doc.id, doc.version)
				return err
			},
		},
		{
			name: "refund", headers: "refunds", lines: "refund_lines", parent: "refund_id",
			create: func(t *testing.T, s datedShop) (datedDocument, error) {
				got, _, err := NewRefunds(s.d).Create(t.Context(), actor, "", refundOf(s.sale.ID, 1, 1))
				return datedDocument{got.ID, got.Version, got.CreatedAt}, err
			},
			void: func(t *testing.T, s datedShop, doc datedDocument) error {
				_, err := NewRefunds(s.d).Void(t.Context(), actor, doc.id, doc.version)
				return err
			},
		},
		{
			name: "purchase return", headers: "purchase_returns", lines: "purchase_return_lines", parent: "purchase_return_id",
			create: func(t *testing.T, s datedShop) (datedDocument, error) {
				got, _, err := NewPurchaseReturns(s.d).Create(t.Context(), actor, "", NewPurchaseReturn{
					PurchaseID: s.purchase, Lines: []NewPurchaseReturnLine{{PurchaseLineNo: 1, Quantity: 1}},
				})
				return datedDocument{got.ID, got.Version, got.CreatedAt}, err
			},
			void: func(t *testing.T, s datedShop, doc datedDocument) error {
				_, err := NewPurchaseReturns(s.d).Void(t.Context(), actor, doc.id, doc.version)
				return err
			},
		},
		{
			name: "waste", headers: "wastes", lines: "waste_lines", parent: "waste_id",
			create: func(t *testing.T, s datedShop) (datedDocument, error) {
				got, _, err := NewWastes(s.d).Create(t.Context(), actor, "", NewWaste{
					Note: "broken", Lines: []NewWasteLine{{ItemID: 1, Quantity: 1}},
				})
				return datedDocument{got.ID, got.Version, got.CreatedAt}, err
			},
			void: func(t *testing.T, s datedShop, doc datedDocument) error {
				_, err := NewWastes(s.d).Void(t.Context(), actor, doc.id, doc.version)
				return err
			},
		},
		{
			name: "stocktake", headers: "stocktakes", lines: "stocktake_lines", parent: "stocktake_id",
			create: func(t *testing.T, s datedShop) (datedDocument, error) {
				held := stockOf(t, s.d, 1).Quantity
				got, _, err := NewStocktakes(s.d).Create(t.Context(), actor, "", NewStocktake{
					Note: "counted", Lines: []NewStocktakeLine{{ItemID: 1, Expected: held, Counted: held - 1}},
				})
				return datedDocument{got.ID, got.Version, got.CreatedAt}, err
			},
			void: func(t *testing.T, s datedShop, doc datedDocument) error {
				_, err := NewStocktakes(s.d).Void(t.Context(), actor, doc.id, doc.version)
				return err
			},
		},
	}
}

func mustCreate(t *testing.T, k documentKind, s datedShop) datedDocument {
	t.Helper()
	doc, err := k.create(t, s)
	if err != nil {
		t.Fatalf("create %s: %v", k.name, err)
	}
	return doc
}

func TestAPurchaseInTheSameMillisecondAsASaleLeavesItsCostRight(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d, p := openShop(t)
		mustBuy(t, p, buy(1, 1, "1.00"))
		sale := mustSell(t, NewSales(d), sell(1, 1, "5.00"))
		mustBuy(t, p, buy(1, 1, "2.00")) // the clock has not moved since the sale

		if found := mustCheck(t, d).Mismatches; len(found) != 0 {
			t.Errorf("sale cost %v: Check found %+v", lineCosts(t, d, sale.ID), found)
		}
	})
}

func TestEveryCreateIsDatedAfterTheNewestDocument(t *testing.T) {
	t.Parallel()
	for _, k := range documentKinds() {
		t.Run(k.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				s := openDatedShop(t)

				doc := mustCreate(t, k, s)

				want := s.sale.CreatedAt.Add(time.Millisecond)
				if !doc.createdAt.Equal(want) {
					t.Errorf("created at %v, want %v", doc.createdAt, want)
				}
				// The header and every line carry the one time.
				var others int
				err := s.d.QueryRowContext(t.Context(),
					"SELECT count(*) FROM (SELECT created_at, updated_at FROM "+k.headers+" WHERE id = ?1"+
						" UNION ALL SELECT created_at, updated_at FROM "+k.lines+" WHERE "+k.parent+" = ?1)"+
						" WHERE created_at <> ?2 OR updated_at <> ?2",
					doc.id, want.UnixMilli()).Scan(&others)
				if err != nil {
					t.Fatal(err)
				}
				if others != 0 {
					t.Errorf("%d rows of the %s are dated otherwise", others, k.name)
				}
				if found := mustCheck(t, s.d).Mismatches; len(found) != 0 {
					t.Errorf("Check found %+v", found)
				}
			})
		})
	}
}

func TestADocumentOfAnyKindCountsAsTheNewest(t *testing.T) {
	t.Parallel()
	kinds := documentKinds()
	purchase := kinds[0]
	for _, k := range kinds {
		for _, isVoided := range []bool{false, true} {
			name := "a live " + k.name
			if isVoided {
				name = "a voided " + k.name
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					s := openDatedShop(t)
					newest := mustCreate(t, k, s)
					if isVoided {
						if err := k.void(t, s, newest); err != nil {
							t.Fatalf("void %s: %v", k.name, err)
						}
					}

					doc := mustCreate(t, purchase, s)

					if want := newest.createdAt.Add(time.Millisecond); !doc.createdAt.Equal(want) {
						t.Errorf("created at %v, want %v", doc.createdAt, want)
					}
				})
			})
		}
	}
}

func TestACreateWithTheClockBehindIsDatedAfterTheNewestDocument(t *testing.T) {
	t.Parallel()
	d, p := openShop(t)
	// The newest document is an hour ahead, as if the clock had since been set
	// back.
	ahead := later()
	boughtAt(t, d, ahead, 1, 1, 100)

	id := mustBuy(t, p, buy(1, 1, "1.00"))

	if got := mustLoad(t, d, id).CreatedAt.UnixMilli(); got != ahead+1 {
		t.Errorf("created at %d, want %d", got, ahead+1)
	}
}

func TestACreateKeepsTheClockSTimeWhenItIsLater(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		hasOlder bool
	}{
		{name: "the first document"},
		{name: "after an older document", hasOlder: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				d, p := openShop(t)
				if tt.hasOlder {
					boughtAt(t, d, 1000, 1, 1, 100)
				}

				id := mustBuy(t, p, buy(1, 1, "1.00"))

				if got, want := mustLoad(t, d, id).CreatedAt, time.Now().Truncate(time.Millisecond); !got.Equal(want) {
					t.Errorf("created at %v, want %v", got, want)
				}
			})
		})
	}
}
