package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/AhmdSkr/invend/internal/ledger"
)

// The history of a return is shown as a purchase's is, under the return's
// purchase: its versions newest first, each on a page of its own, read-only.
// Only the note, the voided flag and each line's quantity are shown, with the
// unit cost of the purchase line the goods go back to.

// returnDocument reads the purchase and the return in the path as a document:
// a return of another purchase is not found. ok is false when an error page
// was answered.
func (s *site) returnDocument(w http.ResponseWriter, r *http.Request) (document, bool) {
	purchaseID, ok := s.purchaseID(w, r)
	if !ok {
		return document{}, false
	}
	id, ok := s.returnID(w, r)
	if !ok {
		return document{}, false
	}
	ret, err := s.purchaseReturns.Get(r.Context(), id)
	if errors.Is(err, ledger.ErrNoPurchaseReturn) || (err == nil && ret.PurchaseID != purchaseID) {
		s.renderError(w, r, http.StatusNotFound, noSuchPage)
		return document{}, false
	}
	if err != nil {
		s.fail(w, r, err)
		return document{}, false
	}
	return document{documentKind: returnDocs, ID: id, ParentID: purchaseID}, true
}

func returnVersions(versions []ledger.PurchaseReturnVersion) []documentVersion {
	out := make([]documentVersion, 0, len(versions))
	for _, v := range versions {
		out = append(out, versionOfReturn(v))
	}
	return out
}

// purchaseReturnHistory shows a page of the versions of the return in the
// path.
func (s *site) purchaseReturnHistory(w http.ResponseWriter, r *http.Request) {
	d, ok := s.returnDocument(w, r)
	if !ok {
		return
	}
	s.showDocumentHistory(w, r, d,
		func(ctx context.Context, offset, limit int) ([]documentVersion, int, error) {
			versions, total, err := s.purchaseReturns.Versions(ctx, d.ID, offset, limit)
			return returnVersions(versions), total, err
		})
}

// purchaseReturnVersion shows version n of the return in the path.
func (s *site) purchaseReturnVersion(w http.ResponseWriter, r *http.Request) {
	d, ok := s.returnDocument(w, r)
	if !ok {
		return
	}
	s.showDocumentVersion(w, r, d,
		func(ctx context.Context, n int64) (documentVersion, *documentVersion, int64, error) {
			cur, prev, latest, err := s.purchaseReturns.Version(ctx, d.ID, n)
			if err != nil {
				return documentVersion{}, nil, 0, err
			}
			if prev == nil {
				return versionOfReturn(cur), nil, latest, nil
			}
			before := versionOfReturn(*prev)
			return versionOfReturn(cur), &before, latest, nil
		})
}

// returnReceiptAt is the receipt of version cur of a return, as it held it:
// its lines named by the items of the purchase lines they send back, read
// from the purchase once. A voided version holds no line, its void having
// removed them, so it shows those prev held, the version before it.
func (s *site) returnReceiptAt(ctx context.Context, cur documentVersion, prev *documentVersion, money prices) (returnReceipt, error) {
	held := *cur.ret
	if !held.VoidedAt.IsZero() && prev != nil && prev.ret != nil {
		held.Lines = prev.ret.Lines
	}
	purchase, err := s.purchases.Get(ctx, held.PurchaseID)
	if err != nil {
		return returnReceipt{}, fmt.Errorf("read purchase %d for return %d: %w", held.PurchaseID, held.ID, err)
	}
	lines, total := heldReturnLines(held, purchase)
	return returnReceipt{prices: money, Return: held, Lines: lines, Total: total, Version: held.Version}, nil
}
