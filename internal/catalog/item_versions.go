package catalog

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	//go:embed queries/item_versions.sql
	itemVersionsSQL string
	//go:embed queries/item_versions_before.sql
	itemVersionsBeforeSQL string
	//go:embed queries/count_item_versions.sql
	countItemVersionsSQL string
	//go:embed queries/item_version.sql
	itemVersionSQL string
	//go:embed queries/item_version_pairs.sql
	itemVersionPairsSQL string
	//go:embed queries/item_names.sql
	itemNamesSQL string
)

// ErrNoVersion refuses a version that is not recorded: below the oldest kept
// one or above the current one.
var ErrNoVersion = errors.New("no such version")

// VersionAction is the action that made a version: who, how they were signed
// in, what they did and when. It holds no address, session or token.
type VersionAction struct {
	UserID int64
	Via    string
	Name   string
	At     time.Time
}

// ItemVersion is an item as one version held it. Item.Version and
// Item.UpdatedAt are that version's. Action is nil when none was recorded.
type ItemVersion struct {
	Item   Item
	Action *VersionAction
}

// VersionRef names one version of one resource.
type VersionRef struct {
	ID      int64
	Version int64
}

// Versions returns a page of item id's versions, newest first: the item as it
// is, then each kept version, and how many it has in all. An unknown item
// gets ErrNoItem. The count and the page are separate reads, as List's are.
func (s *Items) Versions(ctx context.Context, id int64, offset, limit int) ([]ItemVersion, int, error) {
	if offset < 0 || limit < 1 {
		return nil, 0, fmt.Errorf("read item versions: offset %d and limit %d are out of range", offset, limit)
	}
	total, err := s.countVersions(ctx, id)
	if err != nil {
		return nil, 0, fmt.Errorf("read item %d versions: %w", id, err)
	}
	versions, err := s.versionPage(ctx, itemVersionsSQL, id, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("read item %d versions: %w", id, err)
	}
	return versions, total, nil
}

// VersionsBefore returns up to limit of item id's versions below before,
// newest first, or from the newest when before is 0. An unknown item gets
// ErrNoItem.
func (s *Items) VersionsBefore(ctx context.Context, id, before int64, limit int) ([]ItemVersion, error) {
	if before < 0 || limit < 1 {
		return nil, fmt.Errorf("read item versions: before %d and limit %d are out of range", before, limit)
	}
	versions, err := s.versionPage(ctx, itemVersionsBeforeSQL, id, before, limit)
	if err != nil {
		return nil, fmt.Errorf("read item %d versions: %w", id, err)
	}
	if len(versions) == 0 {
		if _, err := s.countVersions(ctx, id); err != nil {
			return nil, fmt.Errorf("read item %d versions: %w", id, err)
		}
	}
	return versions, nil
}

func (s *Items) countVersions(ctx context.Context, id int64) (int, error) {
	var total int
	err := s.db.QueryRowContext(ctx, countItemVersionsSQL, id).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNoItem
	}
	return total, err
}

// versionPage runs query, whose columns are item_versions.sql's, with args.
func (s *Items) versionPage(ctx context.Context, query string, args ...any) ([]ItemVersion, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := []ItemVersion{}
	for rows.Next() {
		v, err := scanItemVersion(rows)
		if err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return versions, nil
}

// Version returns version n of item id, the version before it, or nil when n
// is the first one kept, and the item's current version. An unknown item gets
// ErrNoItem, and a version that is not recorded ErrNoVersion.
func (s *Items) Version(ctx context.Context, id, n int64) (ItemVersion, *ItemVersion, int64, error) {
	cur, prev, latest, err := s.version(ctx, id, n)
	if err != nil {
		return ItemVersion{}, nil, 0, fmt.Errorf("read item %d version %d: %w", id, n, err)
	}
	return cur, prev, latest, nil
}

func (s *Items) version(ctx context.Context, id, n int64) (ItemVersion, *ItemVersion, int64, error) {
	rows, err := s.db.QueryContext(ctx, itemVersionSQL, id, n)
	if err != nil {
		return ItemVersion{}, nil, 0, err
	}
	defer rows.Close()
	versions := []ItemVersion{}
	var latest int64
	for rows.Next() {
		v, err := scanItemVersion(extraScanner{row: rows, extra: []any{&latest}})
		if err != nil {
			return ItemVersion{}, nil, 0, err
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		return ItemVersion{}, nil, 0, err
	}
	if len(versions) == 0 {
		if _, err := s.countVersions(ctx, id); err != nil {
			return ItemVersion{}, nil, 0, err
		}
		return ItemVersion{}, nil, 0, ErrNoVersion
	}
	// Rows come newest first, so the first is n unless only n-1 is recorded.
	if versions[0].Item.Version != n {
		return ItemVersion{}, nil, 0, ErrNoVersion
	}
	if len(versions) == 1 {
		return versions[0], nil, latest, nil
	}
	return versions[0], &versions[1], latest, nil
}

// VersionPairs returns, for each ref, the item as the version before it held
// it and as that version held it, in that order. A side that is not recorded
// is nil, and a ref neither side of which is recorded is absent. It reads
// every ref in one query.
func (s *Items) VersionPairs(ctx context.Context, refs []VersionRef) (map[VersionRef][2]*Item, error) {
	pairs := map[VersionRef][2]*Item{}
	if len(refs) == 0 {
		return pairs, nil
	}
	want := make([][2]int64, 0, len(refs))
	for _, r := range refs {
		want = append(want, [2]int64{r.ID, r.Version})
	}
	arg, err := json.Marshal(want)
	if err != nil {
		return nil, fmt.Errorf("read item version pairs: %w", err)
	}
	found, err := s.versionsOf(ctx, string(arg))
	if err != nil {
		return nil, fmt.Errorf("read item version pairs: %w", err)
	}
	for _, r := range refs {
		prev, cur := found[VersionRef{ID: r.ID, Version: r.Version - 1}], found[r]
		if prev != nil || cur != nil {
			pairs[r] = [2]*Item{prev, cur}
		}
	}
	return pairs, nil
}

// versionsOf runs item_version_pairs.sql with want, its JSON array of pairs.
func (s *Items) versionsOf(ctx context.Context, want string) (map[VersionRef]*Item, error) {
	rows, err := s.db.QueryContext(ctx, itemVersionPairsSQL, want)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[VersionRef]*Item{}
	for rows.Next() {
		var tags string
		item, err := scanItem(extraScanner{row: rows, extra: []any{&tags}})
		if err != nil {
			return nil, err
		}
		item.Tags = splitTags(tags)
		found[VersionRef{ID: item.ID, Version: item.Version}] = &item
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return found, nil
}

// Names returns the current name of each item in ids. An unknown ID is
// absent.
func (s *Items) Names(ctx context.Context, ids []int64) (map[int64]string, error) {
	names := map[int64]string{}
	if len(ids) == 0 {
		return names, nil
	}
	arg, err := json.Marshal(ids)
	if err != nil {
		return nil, fmt.Errorf("read item names: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, itemNamesSQL, string(arg))
	if err != nil {
		return nil, fmt.Errorf("read item names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, fmt.Errorf("read item names: %w", err)
		}
		names[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read item names: %w", err)
	}
	return names, nil
}

// scanItemVersion reads the columns of item_versions.sql, in order.
func scanItemVersion(row rowScanner) (ItemVersion, error) {
	var tags string
	var userID, at sql.NullInt64
	var via, name sql.NullString
	item, err := scanItem(extraScanner{row: row, extra: []any{&tags, &userID, &via, &at, &name}})
	if err != nil {
		return ItemVersion{}, err
	}
	item.Tags = splitTags(tags)
	v := ItemVersion{Item: item}
	if userID.Valid {
		v.Action = &VersionAction{
			UserID: userID.Int64,
			Via:    via.String,
			Name:   name.String,
			At:     time.UnixMilli(at.Int64),
		}
	}
	return v, nil
}

// extraScanner scans the columns scanItem reads into its destinations and
// the ones after them into extra.
type extraScanner struct {
	row   rowScanner
	extra []any
}

func (e extraScanner) Scan(dest ...any) error {
	return e.row.Scan(append(dest, e.extra...)...)
}

// splitTags reads tags joined by commas, as items_history keeps them. Tags
// never hold a comma.
func splitTags(joined string) []string {
	if joined == "" {
		return []string{}
	}
	return strings.Split(joined, ",")
}
