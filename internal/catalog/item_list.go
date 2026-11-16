package catalog

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

var (
	//go:embed queries/count_items.sql
	countItemsSQL string
	//go:embed queries/list_items.sql
	listItemsSQL string
	//go:embed queries/list_items_after.sql
	listItemsAfterSQL string
	//go:embed queries/page_item_tags.sql
	pageItemTagsSQL string
	//go:embed queries/categories_in_use.sql
	categoriesInUseSQL string
	//go:embed queries/all_categories.sql
	allCategoriesSQL string
	//go:embed queries/units_in_use.sql
	unitsInUseSQL string
	//go:embed queries/tags_in_use.sql
	tagsInUseSQL string
)

// maxSearchLen is the longest search, in code points.
const maxSearchLen = 200

// ErrSearchTooLong refuses a search over 200 characters.
var ErrSearchTooLong = errors.New("a search is at most 200 characters")

// Filter picks the items a list shows. Its zero value is every active item.
type Filter struct {
	// Q is searched for in the SKU and name, ignoring ASCII case, after
	// trimming; % _ and \ match themselves. Empty is no search.
	Q string
	// Category is matched exactly, after trimming. Empty is any.
	Category string
	// IncludeArchived lists archived items too.
	IncludeArchived bool
}

// args are the filter's parameters to the list queries, in order.
func (f Filter) args() ([]any, error) {
	q := strings.TrimSpace(f.Q)
	if utf8.RuneCountInString(q) > maxSearchLen {
		return nil, ErrSearchTooLong
	}
	var pattern, category any
	if q != "" {
		pattern = "%" + likeEscaper.Replace(lowerASCII(q)) + "%"
	}
	if c := strings.TrimSpace(f.Category); c != "" {
		category = c
	}
	return []any{pattern, category, f.IncludeArchived}, nil
}

// List returns a page of the items f picks, by name ignoring ASCII case,
// then ID, and how many it picks in all. A search over 200 characters is
// refused with ErrSearchTooLong.
//
// The count, the page and its tags are separate reads, not one
// transaction, because transactions here take the write lock at BEGIN. A
// change between them can make them disagree; the next read shows it.
func (s *Items) List(ctx context.Context, f Filter, offset, limit int) ([]Item, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("list items: offset %d and limit %d are out of range", offset, limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, 0, fmt.Errorf("list items: %w", err)
	}
	var total int
	if err := s.db.QueryRowContext(ctx, countItemsSQL, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count items: %w", err)
	}
	items, err := s.listPage(ctx, listItemsSQL, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list items: %w", err)
	}
	return items, total, nil
}

// ListAfter returns up to limit of the items f picks whose ID is above
// afterID, by ID. An afterID of 0 starts at the first item. A search over
// 200 characters is refused with ErrSearchTooLong.
func (s *Items) ListAfter(ctx context.Context, f Filter, afterID int64, limit int) ([]Item, error) {
	if afterID < 0 || limit < 1 {
		return nil, fmt.Errorf("list items: after %d and limit %d are out of range", afterID, limit)
	}
	args, err := f.args()
	if err != nil {
		return nil, fmt.Errorf("list items: %w", err)
	}
	items, err := s.listPage(ctx, listItemsAfterSQL, append(args, afterID, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list items: %w", err)
	}
	return items, nil
}

// Categories returns the categories of active items, sorted ignoring ASCII
// case.
func (s *Items) Categories(ctx context.Context) ([]string, error) {
	values, err := s.inUse(ctx, categoriesInUseSQL)
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	return values, nil
}

// AllCategories returns the categories of every item, archived ones too,
// sorted ignoring ASCII case: what a list that includes archived items can
// be filtered by.
func (s *Items) AllCategories(ctx context.Context) ([]string, error) {
	values, err := s.inUse(ctx, allCategoriesSQL)
	if err != nil {
		return nil, fmt.Errorf("list all categories: %w", err)
	}
	return values, nil
}

// Units returns the units of active items, sorted ignoring ASCII case.
func (s *Items) Units(ctx context.Context) ([]string, error) {
	values, err := s.inUse(ctx, unitsInUseSQL)
	if err != nil {
		return nil, fmt.Errorf("list units: %w", err)
	}
	return values, nil
}

// Tags returns the tags of active items, sorted ignoring ASCII case. Tags
// that differ only in case come back once.
func (s *Items) Tags(ctx context.Context) ([]string, error) {
	values, err := s.inUse(ctx, tagsInUseSQL)
	if err != nil {
		return nil, fmt.Errorf("list tags: %w", err)
	}
	return values, nil
}

// listPage runs query, whose columns are item.sql's, and adds each item's
// tags with one more query.
func (s *Items) listPage(ctx context.Context, query string, args ...any) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Item{}
	for rows.Next() {
		item, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := addTags(ctx, s.db, items); err != nil {
		return nil, err
	}
	return items, nil
}

// addTags fills in the tags of items in one query.
func addTags(ctx context.Context, q querier, items []Item) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(items))
	byID := make(map[int64]*Item, len(items))
	for i := range items {
		ids = append(ids, items[i].ID)
		byID[items[i].ID] = &items[i]
	}
	idsJSON, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := q.QueryContext(ctx, pageItemTagsSQL, string(idsJSON))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var tag string
		if err := rows.Scan(&id, &tag); err != nil {
			return err
		}
		if item, ok := byID[id]; ok {
			item.Tags = append(item.Tags, tag)
		}
	}
	return rows.Err()
}

// inUse returns the one text column query selects, never nil.
func (s *Items) inUse(ctx context.Context, query string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

// likeEscaper makes text match itself in a LIKE pattern with ESCAPE '\'.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
