package web

import (
	"database/sql"
	"net/http"
	"reflect"
	"testing"
)

// currencyUpdates returns the audit rows of the currency.update action.
func (s *testSite) currencyUpdates(t *testing.T) []auditRow {
	t.Helper()
	var got []auditRow
	for _, r := range s.auditRows(t) {
		if r.Action == "currency.update" {
			got = append(got, r)
		}
	}
	return got
}

// currencyHistoryCount is how many earlier versions of the currency are kept.
func (s *testSite) currencyHistoryCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM currency_history").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// currencyPost is one save of a currency form.
type currencyPost struct {
	form, value string
	version     int64
}

func TestACurrencyFormSaveRecordsOneAction(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// prior saves are made first and not checked.
		prior []currencyPost
		save  currencyPost
		// expected is the version the save produces.
		expected int64
	}{
		{name: "a code change", save: currencyPost{"code", "KWD", 1}, expected: 2},
		{name: "a symbol change", save: currencyPost{"symbol", "US$", 1}, expected: 2},
		{
			name:     "a code change that also resets the symbol",
			prior:    []currencyPost{{"symbol", "US$", 1}},
			save:     currencyPost{"code", "EUR", 2},
			expected: 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			_, token := s.setUp(t)
			user, sess, err := s.sessions.Lookup(t.Context(), token)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range tt.prior {
				wantRedirect(t, s.postCurrency(t, p.form, p.value, p.version, token), "/currency")
			}
			before := len(s.currencyUpdates(t))

			wantRedirect(t, s.postCurrency(t, tt.save.form, tt.save.value, tt.save.version, token), "/currency")

			expected := auditRow{
				UserID: user.ID, Via: "session", SessionID: sql.NullInt64{Int64: sess.ID, Valid: true},
				Address: sql.NullString{String: "192.0.2.1", Valid: true},
				Action:  "currency.update", Resource: "currency", ResourceID: 1,
				Version: sql.NullInt64{Int64: tt.expected, Valid: true},
			}
			rows := s.currencyUpdates(t)
			if len(rows) != before+1 || !reflect.DeepEqual(rows[before], expected) {
				t.Errorf("rows = %+v, want one more than %d ending in %+v", rows, before, expected)
			}
		})
	}
}

func TestACurrencyFormSaveThatChangesNothingOrIsRefusedRecordsNothing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// hasPrice stores a price, which locks the code.
		hasPrice bool
		save     currencyPost
		message  string
	}{
		{name: "the code it has", save: currencyPost{"code", "USD", 1}},
		{name: "the symbol it has", save: currencyPost{"symbol", "$", 1}},
		{name: "a code at a stale version", save: currencyPost{"code", "EUR", 5}, message: currencyStale},
		{name: "a symbol at a stale version", save: currencyPost{"symbol", "US$", 5}, message: currencyStale},
		{
			name: "a code once a price is stored", hasPrice: true,
			save: currencyPost{"code", "EUR", 1}, message: currencyPricesStored,
		},
		{name: "a symbol that is too long", save: currencyPost{"symbol", "123456789", 1}, message: currencyInvalidSymbol},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			_, token := s.setUp(t)
			if tt.hasPrice {
				s.storePrice(t)
			}
			audits, history := len(s.auditRows(t)), s.currencyHistoryCount(t)
			stored := s.storedCurrency(t)

			rec := s.postCurrency(t, tt.save.form, tt.save.value, tt.save.version, token)

			if tt.message == "" {
				wantRedirect(t, rec, "/currency")
			} else {
				s.wantCurrencyRefused(t, rec, token, tt.message)
			}
			if got := len(s.auditRows(t)); got != audits {
				t.Errorf("%d audit rows, want %d", got, audits)
			}
			if got := s.currencyHistoryCount(t); got != history {
				t.Errorf("%d history rows, want %d", got, history)
			}
			if got := s.storedCurrency(t); got != stored {
				t.Errorf("stored %+v, want %+v", got, stored)
			}
		})
	}
}

func TestACurrencyFormSaveWhoseAuditRowCannotBeWrittenLeavesNothingBehind(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		save currencyPost
	}{
		{name: "a code change", save: currencyPost{"code", "KWD", 1}},
		{name: "a symbol change", save: currencyPost{"symbol", "US$", 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			_, token := s.setUp(t)
			audits, history := len(s.auditRows(t)), s.currencyHistoryCount(t)
			stored := s.storedCurrency(t)
			const trigger = "CREATE TRIGGER test_refuses BEFORE INSERT ON action_audit" +
				" BEGIN SELECT RAISE(ABORT, 'refused'); END"
			if _, err := s.db.ExecContext(t.Context(), trigger); err != nil {
				t.Fatal(err)
			}

			rec := s.postCurrency(t, tt.save.form, tt.save.value, tt.save.version, token)

			if rec.Code != http.StatusInternalServerError {
				t.Errorf("status = %d, want 500", rec.Code)
			}
			if got := len(s.auditRows(t)); got != audits {
				t.Errorf("%d audit rows, want %d", got, audits)
			}
			if got := s.currencyHistoryCount(t); got != history {
				t.Errorf("%d history rows, want %d", got, history)
			}
			if got := s.storedCurrency(t); got != stored {
				t.Errorf("stored %+v, want %+v", got, stored)
			}
		})
	}
}
