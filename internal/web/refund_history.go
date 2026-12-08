package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// The history of a refund is shown as a sale's is, under the refund's sale:
// its versions newest first, each on a page of its own, read-only. Only the
// note, the voided flag and each line's quantity are shown, and never a cost.

// refundDocument reads the sale and the refund in the path as a document: a
// refund of another sale is not found. ok is false when an error page was
// answered.
func (s *site) refundDocument(w http.ResponseWriter, r *http.Request) (document, bool) {
	saleID, ok := s.saleID(w, r)
	if !ok {
		return document{}, false
	}
	id, ok := s.refundID(w, r)
	if !ok {
		return document{}, false
	}
	refund, err := s.refunds.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoRefund) || (err == nil && refund.SaleID != saleID) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return document{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return document{}, false
	}
	return document{documentKind: refundDocs, ID: id, ParentID: saleID}, true
}

// saleLineUnits is the unit of each line of sale, by line number.
func saleLineUnits(sale ledger.Sale) map[int64]string {
	units := make(map[int64]string, len(sale.Lines))
	for _, l := range sale.Lines {
		units[l.LineNo] = l.ItemUnit
	}
	return units
}

func refundVersions(versions []ledger.RefundVersion, units map[int64]string) []documentVersion {
	out := make([]documentVersion, 0, len(versions))
	for _, v := range versions {
		out = append(out, versionOfRefund(v, units))
	}
	return out
}

// refundHistory shows a page of the versions of the refund in the path.
func (s *site) refundHistory(w http.ResponseWriter, r *http.Request) {
	d, ok := s.refundDocument(w, r)
	if !ok {
		return
	}
	units, ok := s.refundUnits(w, r, d)
	if !ok {
		return
	}
	s.showDocumentHistory(w, r, d,
		func(ctx context.Context, offset, limit int) ([]documentVersion, int, error) {
			versions, total, err := s.refunds.Versions(ctx, d.ID, offset, limit)
			return refundVersions(versions, units), total, err
		})
}

// refundUnits reads the sale of the refund d and answers the unit of each of
// its lines. ok is false when an error page was answered.
func (s *site) refundUnits(w http.ResponseWriter, r *http.Request, d document) (map[int64]string, bool) {
	sale, err := s.sales.Get(r.Context(), d.ParentID)
	if err != nil {
		s.fail(w, r, fmt.Errorf("read sale %d for the history of refund %d: %w", d.ParentID, d.ID, err))
		return nil, false
	}
	return saleLineUnits(sale), true
}

// refundVersion shows version n of the refund in the path.
func (s *site) refundVersion(w http.ResponseWriter, r *http.Request) {
	d, ok := s.refundDocument(w, r)
	if !ok {
		return
	}
	units, ok := s.refundUnits(w, r, d)
	if !ok {
		return
	}
	s.showDocumentVersion(w, r, d,
		func(ctx context.Context, n int64) (documentVersion, *documentVersion, int64, error) {
			cur, prev, latest, err := s.refunds.Version(ctx, d.ID, n)
			if err != nil {
				return documentVersion{}, nil, 0, err
			}
			if prev == nil {
				return versionOfRefund(cur, units), nil, latest, nil
			}
			before := versionOfRefund(*prev, units)
			return versionOfRefund(cur, units), &before, latest, nil
		})
}

// refundReceiptAt is the receipt of version cur of a refund, as it held it:
// its lines named by the items of the sale lines they bring back, read from
// the sale once. A voided version holds no line, its void having removed
// them, so it shows those prev held, the version before it.
func (s *site) refundReceiptAt(ctx context.Context, cur documentVersion, prev *documentVersion, money prices) (refundReceipt, error) {
	held := *cur.refund
	if !held.VoidedAt.IsZero() && prev != nil && prev.refund != nil {
		held.Lines = prev.refund.Lines
	}
	sale, err := s.sales.Get(ctx, held.SaleID)
	if err != nil {
		return refundReceipt{}, fmt.Errorf("read sale %d for refund %d: %w", held.SaleID, held.ID, err)
	}
	lines, total := heldRefundLines(held, sale)
	return refundReceipt{prices: money, Refund: held, Lines: lines, Total: total, SaleAt: sale.CreatedAt, Version: held.Version}, nil
}
