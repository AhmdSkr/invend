package web

import (
	"context"
	"net/http"
	"strconv"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// versionOfStocktake is version v of a stocktake. A stocktake shows no cost,
// so a line's typed unit cost change is dropped from its fields and only
// flagged, and the counts of each changed line are kept to say what it
// expected and counted.
func versionOfStocktake(v ledger.StocktakeVersion) documentVersion {
	live := make(map[int64]documentLine, len(v.Stocktake.Lines))
	for _, l := range v.Stocktake.Lines {
		live[l.LineNo] = documentLine{unit: l.Unit, quantity: l.Counted, cause: l.Cause}
	}
	lines := make([]ledger.LineChange, 0, len(v.Lines))
	counts := make(map[int64]lineCounts, len(v.Lines))
	typedCost := make(map[int64]bool, len(v.Lines))
	for _, c := range v.Lines {
		change := c.LineChange
		change.Fields = make([]ledger.FieldChange, 0, len(c.Fields))
		for _, f := range c.Fields {
			if f.Field == "unit_cost" {
				typedCost[c.LineNo] = true
				continue
			}
			change.Fields = append(change.Fields, f)
		}
		lines = append(lines, change)
		counts[c.LineNo] = lineCounts{expected: c.Expected, old: c.OldCounted, new: c.NewCounted}
	}
	return documentVersion{
		number: v.Stocktake.Version, at: v.Stocktake.UpdatedAt, action: v.Action, recostBy: v.RecostBy,
		header: v.Header, lines: lines, live: live, stocktake: &v.Stocktake, counts: counts, typedCost: typedCost,
	}
}

func stocktakeVersions(versions []ledger.StocktakeVersion) []documentVersion {
	out := make([]documentVersion, 0, len(versions))
	for _, v := range versions {
		out = append(out, versionOfStocktake(v))
	}
	return out
}

// stocktakeContext says what a stocktake line expected and counted, as a
// version's line change shows it: a changed line shows its counted before and
// after as a field, so only the expected count is context, unless the line was
// brought back by a restore. An added line has the count of the version, a
// removed one the count it had before.
func stocktakeContext(kind string, isRestored bool, c lineCounts, unit string) string {
	count := c.new
	if kind == ledger.LineRemoved {
		count = c.old
	}
	expected := quantityText(strconv.FormatInt(c.expected, 10), unit)
	if kind == ledger.LineChanged && !isRestored {
		return "Expected " + expected
	}
	return "Expected " + expected + ", counted " + quantityText(strconv.FormatInt(count, 10), unit) +
		", change " + signedCount(count-c.expected)
}

// stocktakeHistory shows a page of the versions of the stocktake in the path.
func (s *site) stocktakeHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := s.stocktakeID(w, r)
	if !ok {
		return
	}
	s.showDocumentHistory(w, r, document{documentKind: stocktakeDocs, ID: id},
		func(ctx context.Context, offset, limit int) ([]documentVersion, int, error) {
			versions, total, err := s.stocktakes.Versions(ctx, id, offset, limit)
			return stocktakeVersions(versions), total, err
		})
}

// stocktakeVersion shows version n of the stocktake in the path.
func (s *site) stocktakeVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := s.stocktakeID(w, r)
	if !ok {
		return
	}
	s.showDocumentVersion(w, r, document{documentKind: stocktakeDocs, ID: id},
		func(ctx context.Context, n int64) (documentVersion, *documentVersion, int64, error) {
			cur, prev, latest, err := s.stocktakes.Version(ctx, id, n)
			if err != nil {
				return documentVersion{}, nil, 0, err
			}
			if prev == nil {
				return versionOfStocktake(cur), nil, latest, nil
			}
			before := versionOfStocktake(*prev)
			return versionOfStocktake(cur), &before, latest, nil
		})
}

// stocktakeReceiptAt is the receipt of version cur of a stocktake, prev being
// the version before it or nil. A version only holds the lines live at it, so
// the version that voided the stocktake shows the lines it held just before,
// which are the previous version's. Their counts are as that version held
// them, which a void does not change.
func stocktakeReceiptAt(cur documentVersion, prev *documentVersion) *stocktakeReceipt {
	stocktake := *cur.stocktake
	lines := stocktake.Lines
	if !stocktake.VoidedAt.IsZero() && len(lines) == 0 && prev != nil && prev.stocktake != nil {
		lines = prev.stocktake.Lines
	}
	return &stocktakeReceipt{Stocktake: stocktake, Version: stocktake.Version, lines: lines}
}
