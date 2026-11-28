package catalog

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/db"
)

var (
	//go:embed queries/currency.sql
	currencySQL string
	//go:embed queries/insert_currency.sql
	insertCurrencySQL string
	//go:embed queries/update_currency_code.sql
	updateCurrencyCodeSQL string
	//go:embed queries/update_currency_symbol.sql
	updateCurrencySymbolSQL string
	//go:embed queries/currency_change_blocked.sql
	currencyChangeBlockedSQL string
)

const maxSymbolLen = 8

var (
	ErrNoCurrency = errors.New("no currency is set")
	// ErrPricesStored refuses changing the currency code once a price is
	// stored: the price would silently come to mean another amount.
	ErrPricesStored  = errors.New("the currency can't change once a price is stored")
	ErrInvalidSymbol = errors.New("a symbol is 1 to 8 characters, with no control characters")
)

// CurrencySetting is the deployment's currency as stored.
type CurrencySetting struct {
	// Currency parses and formats prices. Its exponent is the stored one.
	Currency currency.Currency
	Symbol   string
	// Version goes up by one with every change, which the database does. A
	// change must carry the version it was read at.
	Version int64
	// InUse says whether a price or a cost is stored in the currency, so the
	// code can no longer change.
	InUse bool
}

// Currency stores the deployment's one currency.
type Currency struct{ db *db.DB }

func NewCurrency(d *db.DB) *Currency { return &Currency{db: d} }

// Get returns the stored currency, or ErrNoCurrency.
func (c *Currency) Get(ctx context.Context) (CurrencySetting, error) {
	setting, err := scanSetting(c.db.QueryRowContext(ctx, currencySQL))
	if errors.Is(err, sql.ErrNoRows) {
		return CurrencySetting{}, ErrNoCurrency
	}
	if err != nil {
		return CurrencySetting{}, fmt.Errorf("get currency: %w", err)
	}
	return setting, nil
}

// SetCode sets the currency code, looked up with currency.Lookup, whose error
// it returns for an unknown code. version is the version the caller read, 0
// when no currency was set. The first code gets its default symbol; a
// different code later resets the symbol to the new code's default, and is
// refused with ErrPricesStored once any price is stored. A version that no
// longer matches gets ErrStale and changes nothing. Setting the code the
// currency already has, with its exponent, succeeds and writes nothing. A
// change, including the first code, is recorded as one action, with the
// symbol reset it may bring.
func (c *Currency) SetCode(
	ctx context.Context, who audit.Actor, code string, version int64,
) (CurrencySetting, error) {
	cur, err := currency.Lookup(code)
	if err != nil {
		return CurrencySetting{}, err
	}
	symbol := currency.DefaultSymbol(cur.Code)

	var setting CurrencySetting
	err = db.InTx(ctx, c.db, func(tx *sql.Tx) error {
		var err error
		if version == 0 {
			setting, err = insertCurrency(ctx, tx, cur, symbol)
			if err != nil {
				return err
			}
			return recordCurrency(ctx, tx, who, setting)
		}
		setting, err = readCurrent(ctx, tx, version)
		if errors.Is(err, ErrNoCurrency) {
			// The caller read a currency that is not there any more.
			return ErrStale
		}
		if err != nil {
			return err
		}
		if setting.Currency == cur {
			return nil
		}
		var isBlocked bool
		if err := tx.QueryRowContext(ctx, currencyChangeBlockedSQL, cur.Code, cur.Exponent).Scan(&isBlocked); err != nil {
			return err
		}
		if isBlocked {
			return ErrPricesStored
		}
		res, err := tx.ExecContext(ctx, updateCurrencyCodeSQL, cur.Code, cur.Exponent, symbol, time.Now().UnixMilli(), version)
		if db.IsTriggerRefusal(err) {
			// The check above should have caught it; the trigger is the backstop.
			return ErrPricesStored
		}
		if err != nil {
			return err
		}
		if err := readChanged(ctx, tx, res, &setting); err != nil {
			return err
		}
		return recordCurrency(ctx, tx, who, setting)
	})
	if err != nil {
		return CurrencySetting{}, fmt.Errorf("set currency: %w", err)
	}
	return setting, nil
}

// CurrencyID is the ID of the one currency row.
const CurrencyID = 1

// InsertCurrency stores the first currency, with its default symbol, inside
// the caller's transaction, so it is kept or dropped with what else the
// caller writes. It returns currency.Lookup's error for an unknown code and
// ErrStale when a currency is already set.
func InsertCurrency(ctx context.Context, tx *sql.Tx, code string) (CurrencySetting, error) {
	cur, err := currency.Lookup(code)
	if err != nil {
		return CurrencySetting{}, err
	}
	return insertCurrency(ctx, tx, cur, currency.DefaultSymbol(cur.Code))
}

// SetSymbol sets the currency symbol, trimmed: 1 to 8 characters with no
// control character, or ErrInvalidSymbol. version is the version the caller
// read; one that no longer matches gets ErrStale and changes nothing. Setting
// the symbol the currency already has succeeds and writes nothing. With no
// currency set, it returns ErrNoCurrency. A change is recorded as one action.
func (c *Currency) SetSymbol(
	ctx context.Context, who audit.Actor, symbol string, version int64,
) (CurrencySetting, error) {
	symbol, err := checkSymbol(symbol)
	if err != nil {
		return CurrencySetting{}, err
	}

	var setting CurrencySetting
	err = db.InTx(ctx, c.db, func(tx *sql.Tx) error {
		var err error
		setting, err = readCurrent(ctx, tx, version)
		if err != nil || setting.Symbol == symbol {
			return err
		}
		res, err := tx.ExecContext(ctx, updateCurrencySymbolSQL, symbol, time.Now().UnixMilli(), version)
		if err != nil {
			return err
		}
		if err := readChanged(ctx, tx, res, &setting); err != nil {
			return err
		}
		return recordCurrency(ctx, tx, who, setting)
	})
	if err != nil {
		return CurrencySetting{}, fmt.Errorf("set currency symbol: %w", err)
	}
	return setting, nil
}

// recordCurrency records the action that produced setting's current version,
// in the transaction that wrote it.
func recordCurrency(ctx context.Context, tx *sql.Tx, who audit.Actor, setting CurrencySetting) error {
	_, err := audit.Record(ctx, tx, who, audit.Action{
		Name:       "currency.update",
		Resource:   "currency",
		ResourceID: CurrencyID,
		Version:    &setting.Version,
	})
	return err
}

// readCurrent reads the stored currency, which must be at version: it is
// ErrNoCurrency when none is set and ErrStale when the version differs.
func readCurrent(ctx context.Context, tx *sql.Tx, version int64) (CurrencySetting, error) {
	setting, err := scanSetting(tx.QueryRowContext(ctx, currencySQL))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return CurrencySetting{}, ErrNoCurrency
	case err != nil:
		return CurrencySetting{}, err
	case setting.Version != version:
		return CurrencySetting{}, ErrStale
	}
	return setting, nil
}

// readChanged checks that res changed the one row and reads the currency
// back into setting: the database raised the version after the update.
func readChanged(ctx context.Context, tx *sql.Tx, res sql.Result, setting *CurrencySetting) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStale
	}
	*setting, err = scanSetting(tx.QueryRowContext(ctx, currencySQL))
	return err
}

// insertCurrency stores the first currency, or returns ErrStale if one is
// already set.
func insertCurrency(ctx context.Context, tx *sql.Tx, cur currency.Currency, symbol string) (CurrencySetting, error) {
	_, err := scanSetting(tx.QueryRowContext(ctx, currencySQL))
	switch {
	case err == nil:
		return CurrencySetting{}, ErrStale
	case !errors.Is(err, sql.ErrNoRows):
		return CurrencySetting{}, err
	}
	// No rows here, from the conflict clause, also reads as stale.
	return scanSetting(tx.QueryRowContext(ctx, insertCurrencySQL, cur.Code, cur.Exponent, symbol, time.Now().UnixMilli()))
}

// checkSymbol returns symbol trimmed, or ErrInvalidSymbol.
func checkSymbol(symbol string) (string, error) {
	if !utf8.ValidString(symbol) {
		return "", ErrInvalidSymbol
	}
	symbol = strings.TrimSpace(symbol)
	if n := utf8.RuneCountInString(symbol); n < 1 || n > maxSymbolLen {
		return "", ErrInvalidSymbol
	}
	if strings.ContainsFunc(symbol, unicode.IsControl) {
		return "", ErrInvalidSymbol
	}
	return symbol, nil
}

// rowScanner is a *sql.Row or *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

// scanSetting reads code, exponent, symbol, version and whether a price is
// stored, in that order.
func scanSetting(row rowScanner) (CurrencySetting, error) {
	var s CurrencySetting
	err := row.Scan(&s.Currency.Code, &s.Currency.Exponent, &s.Symbol, &s.Version, &s.InUse)
	return s, err
}
