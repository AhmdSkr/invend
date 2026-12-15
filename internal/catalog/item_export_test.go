package catalog

import (
	"errors"
	"slices"
	"testing"
)

func TestExportItemsListsEveryItemWithItsStockPriceAndTags(t *testing.T) {
	d := openDB(t)
	mustSetCode(t, NewCurrency(d), "USD", 0)
	s := NewItems(d)
	full := mustCreate(t, s, NewItem{
		SKU: "KIT-1", Name: "Kit", Description: "A kit", Unit: "box", Category: "Tools",
		Tags: []string{"red", "blue"}, SellingPrice: ptr("12.50"), LowStockThreshold: ptr(int64(3)),
	})
	bare := mustCreate(t, s, NewItem{SKU: "BARE", Name: "Bare"})
	old := mustCreate(t, s, NewItem{SKU: "OLD", Name: "Old"})
	mustArchive(t, s, old.ID)
	if _, err := d.ExecContext(t.Context(), "INSERT INTO item_stock (item_id, quantity, value) VALUES (?, 7, 910)", full.ID); err != nil {
		t.Fatal(err)
	}

	got, err := s.ExportItems(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].ID != full.ID || got[1].ID != bare.ID || got[2].ID != old.ID {
		t.Fatalf("export = %+v, want the three items by ID", got)
	}
	f := got[0]
	if f.SKU != "KIT-1" || f.Name != "Kit" || f.Description != "A kit" || f.Unit != "box" || f.Category != "Tools" ||
		!slices.Equal(f.Tags, []string{"blue", "red"}) || f.Currency != "USD" ||
		f.SellingPrice == nil || *f.SellingPrice != 1250 || f.LowStockThreshold == nil || *f.LowStockThreshold != 3 ||
		f.ArchivedAt != nil || f.Stock != 7 || f.StockValue != 910 ||
		!f.CreatedAt.Equal(full.CreatedAt) || !f.UpdatedAt.Equal(full.UpdatedAt) {
		t.Errorf("full item = %+v", f)
	}
	b := got[1]
	if b.SellingPrice != nil || b.LowStockThreshold != nil || b.ArchivedAt != nil || b.Stock != 0 || b.StockValue != 0 ||
		b.Description != "" || b.Category != "" || len(b.Tags) != 0 {
		t.Errorf("bare item = %+v, want no price, threshold, stock or tags", b)
	}
	if got[2].ArchivedAt == nil || !got[2].ArchivedAt.Equal(mustGet(t, s, old.ID).ArchivedAt) {
		t.Errorf("archived item = %+v, want its archive time", got[2])
	}
}

func mustGet(t *testing.T, s *Items, id int64) Item {
	t.Helper()
	item, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestExportItemsOfAnEmptyShopIsEmpty(t *testing.T) {
	got, err := NewItems(openDB(t)).ExportItems(t.Context())
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("ExportItems = %v, %v, want an empty list", got, err)
	}
}

func TestExportItemsRefusesMoreThanTheCap(t *testing.T) {
	s := NewItems(openDB(t))
	for _, sku := range []string{"A", "B", "C"} {
		mustCreate(t, s, NewItem{SKU: sku, Name: sku})
	}
	defer func(old int) { maxExportItems = old }(maxExportItems)

	maxExportItems = 3
	if got, err := s.ExportItems(t.Context()); err != nil || len(got) != 3 {
		t.Errorf("at the cap: %d items, %v, want 3 and no error", len(got), err)
	}
	maxExportItems = 2
	if _, err := s.ExportItems(t.Context()); !errors.Is(err, ErrTooMany) {
		t.Errorf("over the cap: %v, want ErrTooMany", err)
	}
}
