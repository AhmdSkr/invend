package ledger

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

var (
	//go:embed queries/search_cart_items.sql
	searchCartItemsSQL string
	//go:embed queries/cart_item_by_sku.sql
	cartItemBySKUSQL string
	//go:embed queries/cart_items_by_id.sql
	cartItemsByIDSQL string
)

// CartItem is an item as a cart shows it, with the stock it has on hand now.
// Unit is never empty, as every item has one. Value is in minor units, and
// Price is the item's listed selling price in the same, or nil when it has
// none.
type CartItem struct {
	ID         int64
	SKU        string
	Name       string
	Unit       string
	Quantity   int64
	Value      int64
	IsArchived bool
	Price      *int64
}

// SearchItems returns up to limit items whose SKU or name holds q, ignoring
// ASCII case, after trimming: the active ones first, then the archived, each by
// name and then ID, so the archived fill only what the active leave; % _ and \ match
// themselves, and an empty q matches every item. Each comes with the stock it
// has now, all in one statement. A q over 200 characters is refused with
// ErrSearchTooLong.
func (s *Purchases) SearchItems(ctx context.Context, q string, limit int) ([]CartItem, error) {
	if limit < 1 {
		return nil, fmt.Errorf("search items: limit %d is out of range", limit)
	}
	q = strings.TrimSpace(q)
	if utf8.RuneCountInString(q) > maxSearchLen {
		return nil, ErrSearchTooLong
	}
	var pattern any
	if q != "" {
		pattern = "%" + likeEscaper.Replace(lowerASCII(q)) + "%"
	}
	items, err := s.readCartItems(ctx, searchCartItemsSQL, pattern, limit)
	if err != nil {
		return nil, fmt.Errorf("search items: %w", err)
	}
	return items, nil
}

// ItemBySKU returns the item, archived or not, whose SKU is sku, ignoring ASCII
// case, with the stock it has now, or ErrNoItem. An SKU over 200 characters is
// refused with ErrSearchTooLong.
func (s *Purchases) ItemBySKU(ctx context.Context, sku string) (CartItem, error) {
	sku = strings.TrimSpace(sku)
	if utf8.RuneCountInString(sku) > maxSearchLen {
		return CartItem{}, ErrSearchTooLong
	}
	items, err := s.readCartItems(ctx, cartItemBySKUSQL, lowerASCII(sku))
	if err != nil {
		return CartItem{}, fmt.Errorf("find item by SKU: %w", err)
	}
	if len(items) == 0 {
		return CartItem{}, ErrNoItem
	}
	return items[0], nil
}

// CartItems returns the items with the given IDs, archived ones included,
// by ID, each with the stock it has now, in one statement. An ID with no item
// is left out.
func (s *Purchases) CartItems(ctx context.Context, ids []int64) ([]CartItem, error) {
	if len(ids) == 0 {
		return []CartItem{}, nil
	}
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("read items: %w", err)
	}
	items, err := s.readCartItems(ctx, cartItemsByIDSQL, string(list))
	if err != nil {
		return nil, fmt.Errorf("read items: %w", err)
	}
	return items, nil
}

// readCartItems runs query, whose columns are the search's.
func (s *Purchases) readCartItems(ctx context.Context, query string, args ...any) ([]CartItem, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []CartItem{}
	for rows.Next() {
		var it CartItem
		var price sql.NullInt64
		if err := rows.Scan(&it.ID, &it.SKU, &it.Name, &it.Unit, &it.Quantity, &it.Value, &it.IsArchived, &price); err != nil {
			return nil, err
		}
		if price.Valid {
			it.Price = &price.Int64
		}
		items = append(items, it)
	}
	return items, rows.Err()
}
