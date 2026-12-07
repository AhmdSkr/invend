package api

import (
	"errors"
	"net/http"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
)

// purchaseVersionBody is a purchase as one version held it, with the action
// that made that version and what it changed. A version made by the void or the
// restore of the purchase of a return, or by a return, has no action of its
// own: RecostBy names the action that made it, and is null for any other
// version. It holds no address, session or token.
type purchaseVersionBody struct {
	purchaseBody
	Action   *versionActionBody  `json:"action"`
	RecostBy *recostByBody       `json:"recost_by"`
	Changes  purchaseChangesBody `json:"changes"`
}

// recostByBody is the action whose cascade made a version that no action of
// its own made: the resource it acted on, at the version it made.
type recostByBody struct {
	Resource   string            `json:"resource"`
	ResourceID int64             `json:"resource_id"`
	Version    int64             `json:"version"`
	Action     versionActionBody `json:"action"`
}

// purchaseChangesBody is what a version changed: the header fields, and the
// lines it added, removed or changed, in line order.
type purchaseChangesBody struct {
	Header []fieldChangeBody `json:"header"`
	Lines  []lineChangeBody  `json:"lines"`
}

// fieldChangeBody is one field a version changed, with its value before and
// after as the API shows it; an absent value is null.
type fieldChangeBody struct {
	Field string  `json:"field"`
	Old   *string `json:"old"`
	New   *string `json:"new"`
}

// lineChangeBody is one line a version added, removed or changed. SKU and
// name are the item's as they are now. Fields lists what a changed line
// changed, and is empty for an added or a removed line.
type lineChangeBody struct {
	LineNo   int64             `json:"line_no"`
	ItemID   int64             `json:"item_id"`
	ItemSKU  string            `json:"item_sku"`
	ItemName string            `json:"item_name"`
	Kind     string            `json:"kind"`
	Fields   []fieldChangeBody `json:"fields"`
}

// listPurchaseVersions pages through a purchase's versions, newest first, as
// an item's are paged.
func (a *api) listPurchaseVersions(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	p, err := readPage(r)
	if err != nil {
		return err
	}
	versions, err := a.o.Purchases.VersionsBefore(r.Context(), id, p.after, p.limit+1)
	if err != nil {
		return purchaseProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	rows := make([]purchaseVersionBody, 0, len(versions))
	for _, v := range versions {
		body, err := newPurchaseVersionBody(v, cur)
		if err != nil {
			return err
		}
		rows = append(rows, body)
	}
	return writeJSON(w, newPage(r, p, rows, func(b purchaseVersionBody) int64 { return b.Version }))
}

// getPurchaseVersion answers one version of a purchase. An unknown purchase,
// a version not recorded, or one not written as this API writes numbers, is
// 404.
func (a *api) getPurchaseVersion(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	n, ok := canonicalID(r.PathValue("n"))
	if !ok {
		return errNotFound
	}
	v, _, _, err := a.o.Purchases.Version(r.Context(), id, n)
	if errors.Is(err, ledger.ErrNoVersion) {
		return errNotFound
	}
	if err != nil {
		return purchaseProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	body, err := newPurchaseVersionBody(v, cur)
	if err != nil {
		return err
	}
	return writeJSON(w, body)
}

func newPurchaseVersionBody(v ledger.PurchaseVersion, cur *currency.Currency) (purchaseVersionBody, error) {
	purchase, err := newPurchaseBody(v.Purchase, cur)
	if err != nil {
		return purchaseVersionBody{}, err
	}
	body := purchaseVersionBody{
		purchaseBody: purchase,
		Action:       newVersionActionBody(v.Action),
		RecostBy:     newRecostByBody(v.RecostBy),
		Changes: purchaseChangesBody{
			Header: newFieldChangeBodies(v.Header),
			Lines:  make([]lineChangeBody, 0, len(v.Lines)),
		},
	}
	for _, c := range v.Lines {
		body.Changes.Lines = append(body.Changes.Lines, newLineChangeBody(c))
	}
	return body, nil
}

// newVersionActionBody shows action, or nil, sent as null, for none.
func newVersionActionBody(action *catalog.VersionAction) *versionActionBody {
	if action == nil {
		return nil
	}
	return &versionActionBody{
		UserID: action.UserID,
		Via:    action.Via,
		At:     timestamp(action.At),
		Action: action.Name,
	}
}

// newRecostByBody shows by, or nil, sent as null, for none.
func newRecostByBody(by *ledger.RecostBy) *recostByBody {
	if by == nil {
		return nil
	}
	return &recostByBody{
		Resource:   by.Resource,
		ResourceID: by.ResourceID,
		Version:    by.Version,
		Action:     *newVersionActionBody(&by.Action),
	}
}

func newFieldChangeBodies(changes []ledger.FieldChange) []fieldChangeBody {
	bodies := make([]fieldChangeBody, 0, len(changes))
	for _, c := range changes {
		bodies = append(bodies, fieldChangeBody{Field: c.Field, Old: optionalText(c.Old), New: optionalText(c.New)})
	}
	return bodies
}

func newLineChangeBody(c ledger.LineChange) lineChangeBody {
	return lineChangeBody{
		LineNo:   c.LineNo,
		ItemID:   c.ItemID,
		ItemSKU:  c.ItemSKU,
		ItemName: c.ItemName,
		Kind:     c.Kind,
		Fields:   newFieldChangeBodies(c.Fields),
	}
}
