package catalog

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed queries/currency_version_pairs.sql
var currencyVersionPairsSQL string

// VersionPairs returns, for each version, the currency as the version before
// it held it and as that version held it, in that order. A side that is not
// recorded is nil, and a version neither side of which is recorded is absent.
// HasPrices is not kept per version and is false. It reads every version in
// one query.
func (c *Currency) VersionPairs(ctx context.Context, versions []int64) (map[int64][2]*CurrencySetting, error) {
	pairs := map[int64][2]*CurrencySetting{}
	if len(versions) == 0 {
		return pairs, nil
	}
	arg, err := json.Marshal(versions)
	if err != nil {
		return nil, fmt.Errorf("read currency version pairs: %w", err)
	}
	found, err := c.versionsOf(ctx, string(arg))
	if err != nil {
		return nil, fmt.Errorf("read currency version pairs: %w", err)
	}
	for _, v := range versions {
		prev, cur := found[v-1], found[v]
		if prev != nil || cur != nil {
			pairs[v] = [2]*CurrencySetting{prev, cur}
		}
	}
	return pairs, nil
}

// versionsOf runs currency_version_pairs.sql with want, its JSON array of
// versions.
func (c *Currency) versionsOf(ctx context.Context, want string) (map[int64]*CurrencySetting, error) {
	rows, err := c.db.QueryContext(ctx, currencyVersionPairsSQL, want)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := map[int64]*CurrencySetting{}
	for rows.Next() {
		setting, err := scanSetting(rows)
		if err != nil {
			return nil, err
		}
		found[setting.Version] = &setting
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return found, nil
}
