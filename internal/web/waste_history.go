package web

import (
	"context"
	"net/http"

	"github.com/AhmdSkr/invend/internal/ledger"
)

func wasteVersions(versions []ledger.WasteVersion) []documentVersion {
	out := make([]documentVersion, 0, len(versions))
	for _, v := range versions {
		out = append(out, versionOfWaste(v))
	}
	return out
}

// wasteHistory shows a page of the versions of the waste in the path.
func (s *site) wasteHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := s.wasteID(w, r)
	if !ok {
		return
	}
	s.showDocumentHistory(w, r, document{documentKind: wasteDocs, ID: id},
		func(ctx context.Context, offset, limit int) ([]documentVersion, int, error) {
			versions, total, err := s.wastes.Versions(ctx, id, offset, limit)
			return wasteVersions(versions), total, err
		})
}

// wasteVersion shows version n of the waste in the path.
func (s *site) wasteVersion(w http.ResponseWriter, r *http.Request) {
	id, ok := s.wasteID(w, r)
	if !ok {
		return
	}
	s.showDocumentVersion(w, r, document{documentKind: wasteDocs, ID: id},
		func(ctx context.Context, n int64) (documentVersion, *documentVersion, int64, error) {
			cur, prev, latest, err := s.wastes.Version(ctx, id, n)
			if err != nil {
				return documentVersion{}, nil, 0, err
			}
			if prev == nil {
				return versionOfWaste(cur), nil, latest, nil
			}
			before := versionOfWaste(*prev)
			return versionOfWaste(cur), &before, latest, nil
		})
}

// wasteReceiptAt is the receipt of version cur of a waste, prev being the
// version before it or nil. A version only holds the lines live at it, so the
// version that voided the waste shows the lines it held just before, which are
// the previous version's.
func wasteReceiptAt(cur documentVersion, prev *documentVersion, money prices) *wasteReceipt {
	waste := *cur.waste
	lines := waste.Lines
	if !waste.VoidedAt.IsZero() && len(lines) == 0 && prev != nil && prev.waste != nil {
		lines = prev.waste.Lines
	}
	return &wasteReceipt{prices: money, Waste: waste, Version: waste.Version, lines: lines}
}
