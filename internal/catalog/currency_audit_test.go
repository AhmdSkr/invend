package catalog

import (
	"errors"
	"reflect"
	"testing"

	"github.com/AhmdSkr/invend/internal/db"
)

// currencyUpdates returns the audit rows of the currency.update action.
func currencyUpdates(t *testing.T, d *db.DB) []auditRow {
	t.Helper()
	var got []auditRow
	for _, r := range auditRows(t, d) {
		if r.action == "currency.update" {
			got = append(got, r)
		}
	}
	return got
}

func TestACurrencyChangeRecordsOneAction(t *testing.T) {
	tests := []struct {
		name string
		// symbolFirst gives the currency a custom symbol before the change,
		// so a code change has one to reset.
		symbolFirst string
		do          func(c *Currency, version int64) (CurrencySetting, error)
	}{
		{
			name: "a code change",
			do: func(c *Currency, v int64) (CurrencySetting, error) {
				return c.SetCode(t.Context(), actor, "EUR", v)
			},
		},
		{
			name:        "a code change that also resets the symbol",
			symbolFirst: "US$",
			do: func(c *Currency, v int64) (CurrencySetting, error) {
				return c.SetCode(t.Context(), actor, "JPY", v)
			},
		},
		{
			name: "a symbol change",
			do: func(c *Currency, v int64) (CurrencySetting, error) {
				return c.SetSymbol(t.Context(), actor, "US$", v)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			c := NewCurrency(d)
			current := mustSetCode(t, c, "USD", 0)
			if tt.symbolFirst != "" {
				var err error
				if current, err = c.SetSymbol(t.Context(), actor, tt.symbolFirst, current.Version); err != nil {
					t.Fatal(err)
				}
			}
			before := len(currencyUpdates(t, d))

			got, err := tt.do(c, current.Version)
			if err != nil {
				t.Fatal(err)
			}

			expected := auditRow{
				userID: actor.UserID, via: actor.Via, sessionID: actor.SessionID, address: &actor.Address,
				action: "currency.update", resource: "currency", resourceID: 1, version: &got.Version,
			}
			rows := currencyUpdates(t, d)
			if len(rows) != before+1 || !reflect.DeepEqual(rows[before], expected) {
				t.Errorf("rows = %+v, want one more than %d ending in %+v", rows, before, expected)
			}
			if got.Version != current.Version+1 {
				t.Errorf("version = %d, want %d", got.Version, current.Version+1)
			}
		})
	}
}

func TestACurrencyRequestThatChangesNothingOrIsRefusedRecordsNothing(t *testing.T) {
	tests := []struct {
		name string
		// hasPrice stores a price, which locks the code.
		hasPrice bool
		// isUnset leaves the database with no currency.
		isUnset bool
		version int64
		do      func(c *Currency, version int64) error
		wantErr error
	}{
		{
			name: "the code it has", version: 1,
			do: func(c *Currency, v int64) error { _, err := c.SetCode(t.Context(), actor, " usd ", v); return err },
		},
		{
			name: "the symbol it has", version: 1,
			do: func(c *Currency, v int64) error { _, err := c.SetSymbol(t.Context(), actor, " $ ", v); return err },
		},
		{
			name: "a code at a stale version", version: 7, wantErr: ErrStale,
			do: func(c *Currency, v int64) error { _, err := c.SetCode(t.Context(), actor, "EUR", v); return err },
		},
		{
			name: "a symbol at a stale version", version: 7, wantErr: ErrStale,
			do: func(c *Currency, v int64) error { _, err := c.SetSymbol(t.Context(), actor, "US$", v); return err },
		},
		{
			name: "a code once a price is stored", version: 1, hasPrice: true, wantErr: ErrPricesStored,
			do: func(c *Currency, v int64) error { _, err := c.SetCode(t.Context(), actor, "EUR", v); return err },
		},
		{
			name: "a symbol that is too long", version: 1, wantErr: ErrInvalidSymbol,
			do: func(c *Currency, v int64) error {
				_, err := c.SetSymbol(t.Context(), actor, "123456789", v)
				return err
			},
		},
		{
			name: "a symbol with no currency set", version: 1, isUnset: true, wantErr: ErrNoCurrency,
			do: func(c *Currency, v int64) error { _, err := c.SetSymbol(t.Context(), actor, "$", v); return err },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			c := NewCurrency(d)
			if !tt.isUnset {
				mustSetCode(t, c, "USD", 0)
			}
			if tt.hasPrice {
				storePrice(t, d)
			}
			audits, history := countRows(t, d, "action_audit"), currencyHistory(t, d)

			err := tt.do(c, tt.version)

			if !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			if got := countRows(t, d, "action_audit"); got != audits {
				t.Errorf("%d audit rows, want %d", got, audits)
			}
			if got := currencyHistory(t, d); !reflect.DeepEqual(got, history) {
				t.Errorf("history = %+v, want %+v", got, history)
			}
		})
	}
}

func TestACurrencyChangeWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	tests := []struct {
		name string
		do   func(c *Currency, version int64) error
	}{
		{
			name: "a code change",
			do:   func(c *Currency, v int64) error { _, err := c.SetCode(t.Context(), actor, "EUR", v); return err },
		},
		{
			name: "a symbol change",
			do:   func(c *Currency, v int64) error { _, err := c.SetSymbol(t.Context(), actor, "US$", v); return err },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			c := NewCurrency(d)
			stored := mustSetCode(t, c, "USD", 0)
			audits, history := countRows(t, d, "action_audit"), currencyHistory(t, d)
			_, err := d.ExecContext(t.Context(), `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
				BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)
			if err != nil {
				t.Fatal(err)
			}

			if err := tt.do(c, stored.Version); err == nil {
				t.Fatal("the change succeeded although its audit row could not be written")
			}

			wantStored(t, c, stored)
			if got := countRows(t, d, "action_audit"); got != audits {
				t.Errorf("%d audit rows, want %d", got, audits)
			}
			if got := currencyHistory(t, d); !reflect.DeepEqual(got, history) {
				t.Errorf("history = %+v, want %+v", got, history)
			}
		})
	}
}
