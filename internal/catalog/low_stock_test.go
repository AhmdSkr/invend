package catalog

import (
	"fmt"
	"slices"
	"testing"
)

func TestLowStockListsTheLeastStockedFirstAndCountsThemAll(t *testing.T) {
	t.Parallel()
	d := openDB(t)
	s := NewItems(d)
	made := 0
	// add makes an item holding stock units, 0 meaning no stock row, with
	// threshold, nil for none.
	add := func(name string, stock int64, threshold *int64) int64 {
		made++
		item := mustCreate(t, s, NewItem{SKU: fmt.Sprintf("SKU-%d", made), Name: name, LowStockThreshold: threshold})
		if stock > 0 {
			_, err := d.ExecContext(t.Context(), "INSERT INTO item_stock (item_id, quantity, value) VALUES (?, ?, 0)", item.ID, stock)
			if err != nil {
				t.Fatal(err)
			}
		}
		return item.ID
	}
	five := ptr[int64](5)

	add("Zulu", 1, five)
	add("banana", 0, five)
	firstApple := add("apple", 0, five)
	secondApple := add("Apple", 0, ptr[int64](0))
	add("Edge", 5, five)
	add("Enough", 6, five)
	add("No threshold", 0, nil)
	archived := add("Archived", 0, five)
	if _, err := s.Archive(t.Context(), actor, archived); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"m4", "M3", "m2", "M1"} {
		add(name, 2, five)
	}

	got, total, err := LowStock(t.Context(), d, 8)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, i := range got {
		names = append(names, fmt.Sprintf("%s %d/%d %t", i.Name, i.Stock, i.Threshold, i.IsOut()))
	}
	want := []string{
		"apple 0/5 true", "Apple 0/0 true", "banana 0/5 true", "Zulu 1/5 false",
		"M1 2/5 false", "m2 2/5 false", "M3 2/5 false", "m4 2/5 false",
	}
	if !slices.Equal(names, want) || total != 9 {
		t.Errorf("LowStock = %q of %d, want %q of 9", names, total, want)
	}
	if got[0].ID != firstApple || got[1].ID != secondApple {
		t.Errorf("items of one name have IDs %d and %d, want %d and %d", got[0].ID, got[1].ID, firstApple, secondApple)
	}
}

func TestLowStockWithNoItemsIsEmpty(t *testing.T) {
	t.Parallel()
	got, total, err := LowStock(t.Context(), openDB(t), 8)
	if err != nil || got == nil || len(got) != 0 || total != 0 {
		t.Errorf("LowStock = %#v of %d, %v; want an empty list", got, total, err)
	}
}
