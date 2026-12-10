package ledger

import (
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
)

// The kinds of LineChange.
const (
	LineAdded   = "added"
	LineRemoved = "removed"
	LineChanged = "changed"
)

// errNoCurrency means a version holds a changed amount of money while no
// currency is set, which the store's triggers rule out.
var errNoCurrency = errors.New("an amount changed but no currency is set")

// RecostBy is the action that made a version of a document that no action of
// its own made: one whose cascade re-costed a sale or that refunded it, a
// return that sent goods back from a purchase, or a sale's or a purchase's
// void or restore that voided or restored its refund or return. It names the
// resource the action acted on, at the version it made.
//
// On a version of a sale, ParentID is the sale a refund belongs to or the
// purchase a return belongs to, and IsCascade says the version is the cascade's
// re-costing of this sale, as one of the later ones, rather than a refund
// writing it onto its own sale. Both are zero and false elsewhere.
type RecostBy struct {
	Resource   string
	ResourceID int64
	Version    int64
	Action     catalog.VersionAction
	ParentID   int64
	IsCascade  bool
}

// FieldChange is one field a version changed, named as the API spells it,
// with its value before and after, written as the API shows it: text as
// stored, a time in RFC 3339, a quantity as a whole number and money as a
// decimal in the stored currency. An absent value is empty.
type FieldChange struct {
	Field string
	Old   string
	New   string
}

// LineChange is one line a version added, removed or changed, matched across
// versions by its line number. ItemSKU and ItemName are the item's as they
// are now. Fields lists what a changed line changed, and is empty for an
// added or a removed line. CostChanged says a sale line's cost changed, and
// is never true on a purchase; the cost itself is never shown.
type LineChange struct {
	LineNo      int64
	ItemID      int64
	ItemSKU     string
	ItemName    string
	Kind        string
	Fields      []FieldChange
	CostChanged bool
}

// WasteLineChange is a LineChange of a waste, which also shows what its goods
// cost, formatted as a decimal in the stored currency like a changed amount of
// money. OldCost is the cost of the line in the version before, empty for an
// added line, and NewCost its cost in the version, empty for a removed line.
// Both are empty while no currency is set.
type WasteLineChange struct {
	LineChange
	OldCost string
	NewCost string
}

// StocktakeLineChange is a LineChange of a stocktake, which also shows its
// counts and its typed unit cost, never a stored cost. Expected is what the
// books held. OldCounted is what was counted in the version before, and is 0 for
// an added line; NewCounted is what the version counted, and is 0 for a removed
// line. OldUnitCost and NewUnitCost are the typed unit cost before and in the
// version, formatted as a price in the stored currency, and empty when none was
// typed or the line is added or removed respectively.
type StocktakeLineChange struct {
	LineChange
	Expected    int64
	OldCounted  int64
	NewCounted  int64
	OldUnitCost string
	NewUnitCost string
}

// versionAction is the action the columns name, or nil when userID is NULL.
func versionAction(userID sql.NullInt64, via, name sql.NullString, at sql.NullInt64) *catalog.VersionAction {
	if !userID.Valid {
		return nil
	}
	return &catalog.VersionAction{UserID: userID.Int64, Via: via.String, Name: name.String, At: time.UnixMilli(at.Int64)}
}

// lineKind says what a line row of version n did, from the version of the
// row before it, NULL for none, and whether that row and this one are
// removed.
func lineKind(prevVersion sql.NullInt64, wasRemoved, isRemoved bool) string {
	switch {
	case !prevVersion.Valid:
		return LineAdded
	case isRemoved && !wasRemoved:
		return LineRemoved
	default:
		return LineChanged
	}
}

// appendText appends a change of field when old and cur differ.
func appendText(changes []FieldChange, field string, old, cur sql.NullString) []FieldChange {
	if old.String == cur.String {
		return changes
	}
	return append(changes, FieldChange{Field: field, Old: old.String, New: cur.String})
}

// appendTime appends a change of field, a time in Unix milliseconds, when old
// and cur differ.
func appendTime(changes []FieldChange, field string, old, cur sql.NullInt64) []FieldChange {
	if old == cur {
		return changes
	}
	return append(changes, FieldChange{Field: field, Old: timeText(old), New: timeText(cur)})
}

// appendCount appends a change of field, a whole number, when old and cur
// differ.
func appendCount(changes []FieldChange, field string, old, cur int64) []FieldChange {
	if old == cur {
		return changes
	}
	return append(changes, FieldChange{Field: field, Old: strconv.FormatInt(old, 10), New: strconv.FormatInt(cur, 10)})
}

// appendMoney appends a change of field, in minor units of cur, when old and
// amount differ. cur is nil while no currency is set.
func appendMoney(changes []FieldChange, field string, old, amount int64, cur *currency.Currency) ([]FieldChange, error) {
	if old == amount {
		return changes, nil
	}
	if cur == nil {
		return changes, errNoCurrency
	}
	return append(changes, FieldChange{Field: field, Old: cur.Format(old), New: cur.Format(amount)}), nil
}

// timeText writes a time in Unix milliseconds as the API does, or empty for
// NULL.
func timeText(ms sql.NullInt64) string {
	if !ms.Valid {
		return ""
	}
	return time.UnixMilli(ms.Int64).UTC().Format(time.RFC3339)
}

// currencyOf is the currency the columns name, or nil when none is set.
func currencyOf(code sql.NullString, exponent sql.NullInt64) *currency.Currency {
	if !code.Valid {
		return nil
	}
	return &currency.Currency{Code: code.String, Exponent: int(exponent.Int64)}
}
