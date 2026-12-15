package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
	"github.com/AhmdSkr/invend/internal/problem"
)

// itemBody is an item as the API shows it. Optional text that is absent is
// null, never "".
type itemBody struct {
	ID                int64    `json:"id"`
	SKU               string   `json:"sku"`
	Name              string   `json:"name"`
	Description       *string  `json:"description"`
	Unit              string   `json:"unit"`
	Category          *string  `json:"category"`
	Tags              []string `json:"tags"`
	SellingPrice      *string  `json:"selling_price"`
	Currency          *string  `json:"currency"`
	LowStockThreshold *int64   `json:"low_stock_threshold"`
	HasImage          bool     `json:"has_image"`
	ImageID           *int64   `json:"image_id"`
	ArchivedAt        *string  `json:"archived_at"`
	CreatedAt         string   `json:"created_at"`
	UpdatedAt         string   `json:"updated_at"`
}

// newItemRequest is the body that creates an item. A missing sku, name or
// unit reaches the store as "", which it refuses as required.
type newItemRequest struct {
	SKU               string   `json:"sku"`
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Unit              string   `json:"unit"`
	Category          string   `json:"category"`
	Tags              []string `json:"tags"`
	SellingPrice      *string  `json:"selling_price"`
	LowStockThreshold *whole   `json:"low_stock_threshold"`
}

// patchItemRequest is the body that changes an item: each field is kept
// when absent, cleared by null and set by a value.
type patchItemRequest struct {
	SKU               change[string]   `json:"sku"`
	Name              change[string]   `json:"name"`
	Description       change[string]   `json:"description"`
	Unit              change[string]   `json:"unit"`
	Category          change[string]   `json:"category"`
	Tags              change[[]string] `json:"tags"`
	SellingPrice      change[string]   `json:"selling_price"`
	LowStockThreshold change[int64]    `json:"low_stock_threshold"`
}

// change is one field of a patch. encoding/json calls UnmarshalJSON only for
// a key the body holds, so its zero value keeps the field; null clears it
// and any other value sets it.
type change[T any] struct {
	c catalog.Change[T]
}

func (ch *change[T]) UnmarshalJSON(b []byte) error {
	if bytes.Equal(b, []byte("null")) {
		ch.c = catalog.Clear[T]()
		return nil
	}
	var v T
	var err error
	if n, ok := any(&v).(*int64); ok {
		err = (*whole)(n).UnmarshalJSON(b)
	} else {
		err = json.Unmarshal(b, &v)
	}
	if err != nil {
		return fmt.Errorf("decode field: %w", err)
	}
	ch.c = catalog.Set(v)
	return nil
}

// whole is a whole number a body gave. An integer too large for int64 is not
// a wrong type: it decodes to the nearest int64, which the store refuses as
// out of range like any other value past its limits.
type whole int64

func (w *whole) UnmarshalJSON(b []byte) error {
	var n int64
	err := json.Unmarshal(b, &n)
	if te, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && te.Value != "" {
		digits := strings.TrimPrefix(string(b), "-")
		if digits != "" && strings.Trim(digits, "0123456789") == "" {
			n, err = math.MaxInt64, nil
			if b[0] == '-' {
				n = math.MinInt64
			}
		}
	}
	*w = whole(n)
	return err
}

type currencyBody struct {
	Code     string `json:"code"`
	Decimals int    `json:"decimals"`
	Symbol   string `json:"symbol"`
	Version  int64  `json:"version"`
}

var (
	errPreconditionRequired = &problem.Problem{
		Status: http.StatusPreconditionRequired,
		Detail: "This request needs If-Match holding the one ETag the resource was read with.",
	}
	errStale = &problem.Problem{
		Status: http.StatusPreconditionFailed,
		Detail: "The item changed since that ETag was read; read it again for its current ETag.",
	}
	errArchived = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The item is archived; unarchive it to change it.",
	}
	errWrongState = &problem.Problem{
		Status: http.StatusConflict,
		Detail: "The item is already in that state.",
	}
	errSKUTaken = &problem.Problem{Status: http.StatusConflict, Detail: "That SKU is taken."}
	errSearch   = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "q is at most 200 characters, given once.",
	}
	errCategory       = &problem.Problem{Status: http.StatusBadRequest, Detail: "category must be given once."}
	errArchivedFilter = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "archived takes only the value include, given once.",
	}
	errLowStockFilter = &problem.Problem{
		Status: http.StatusBadRequest,
		Detail: "low_stock takes only the value true, given once.",
	}
	errNoCurrency = &problem.Problem{Status: http.StatusNotFound, Detail: "No currency is set yet."}
)

// listItems pages through the items by ID, filtered by q, category,
// archived=include and low_stock=true.
func (a *api) listItems(w http.ResponseWriter, r *http.Request) error {
	p, err := readPage(r)
	if err != nil {
		return err
	}
	f, err := readFilter(r)
	if err != nil {
		return err
	}
	items, err := a.o.Items.ListAfter(r.Context(), f, p.after, p.limit+1)
	if err != nil {
		return itemProblem(err)
	}
	cur, err := a.currency(r.Context())
	if err != nil {
		return err
	}
	rows := make([]itemBody, 0, len(items))
	for _, it := range items {
		body, err := newItemBody(it, cur)
		if err != nil {
			return err
		}
		rows = append(rows, body)
	}
	return writeJSON(w, newPage(r, p, rows, func(b itemBody) int64 { return b.ID }))
}

// createItem stores a new item and answers 201 with it.
func (a *api) createItem(w http.ResponseWriter, r *http.Request) error {
	var in newItemRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	item, err := a.o.Items.Create(r.Context(), a.actorOf(r), catalog.NewItem{
		SKU:               in.SKU,
		Name:              in.Name,
		Description:       in.Description,
		Unit:              in.Unit,
		Category:          in.Category,
		Tags:              in.Tags,
		SellingPrice:      in.SellingPrice,
		LowStockThreshold: (*int64)(in.LowStockThreshold),
	})
	if err != nil {
		return itemProblem(err)
	}
	body, err := a.itemBody(r.Context(), item)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/api/v1/items/"+strconv.FormatInt(item.ID, 10))
	w.Header().Set("ETag", etag(item.Version))
	return writeJSONStatus(w, http.StatusCreated, body)
}

// getItem answers one item with its ETag.
func (a *api) getItem(w http.ResponseWriter, r *http.Request) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	item, err := a.o.Items.Get(r.Context(), id)
	if err != nil {
		return itemProblem(err)
	}
	return a.writeItem(w, r, item)
}

// patchItem changes the fields the body holds. The checks run in the order
// a client is answered: If-Match first, then the body, then the store's own
// refusals in its order.
func (a *api) patchItem(w http.ResponseWriter, r *http.Request) error {
	version, err := matchedVersion(r)
	if err != nil {
		return err
	}
	var in patchItemRequest
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	item, err := a.o.Items.Patch(r.Context(), a.actorOf(r), id, catalog.Patch{
		SKU:               in.SKU.c,
		Name:              in.Name.c,
		Description:       in.Description.c,
		Unit:              in.Unit.c,
		Category:          in.Category.c,
		Tags:              in.Tags.c,
		SellingPrice:      in.SellingPrice.c,
		LowStockThreshold: in.LowStockThreshold.c,
	}, version)
	if err != nil {
		return itemProblem(err)
	}
	return a.writeItem(w, r, item)
}

func (a *api) archiveItem(w http.ResponseWriter, r *http.Request) error {
	return setArchived(w, r, a.actorOf(r), a.o.Items.Archive)
}

func (a *api) unarchiveItem(w http.ResponseWriter, r *http.Request) error {
	return setArchived(w, r, a.actorOf(r), a.o.Items.Unarchive)
}

// setArchived runs archive or unarchive on the item in the path and answers
// 204 with its new ETag.
func setArchived(
	w http.ResponseWriter,
	r *http.Request,
	who audit.Actor,
	set func(context.Context, audit.Actor, int64) (catalog.Item, error),
) error {
	id, ok := itemID(r)
	if !ok {
		return errNotFound
	}
	item, err := set(r.Context(), who, id)
	if err != nil {
		return itemProblem(err)
	}
	w.Header().Set("ETag", etag(item.Version))
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// getCurrency answers the deployment's currency, or 404 before one is set.
func (a *api) getCurrency(w http.ResponseWriter, r *http.Request) error {
	setting, err := a.o.Currency.Get(r.Context())
	if errors.Is(err, catalog.ErrNoCurrency) {
		return errNoCurrency
	}
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(setting.Version))
	return writeJSON(w, currencyBody{
		Code:     setting.Currency.Code,
		Decimals: setting.Currency.Exponent,
		Symbol:   setting.Symbol,
		Version:  setting.Version,
	})
}

// writeItem answers item as a 200 with its ETag.
func (a *api) writeItem(w http.ResponseWriter, r *http.Request, item catalog.Item) error {
	body, err := a.itemBody(r.Context(), item)
	if err != nil {
		return err
	}
	w.Header().Set("ETag", etag(item.Version))
	return writeJSON(w, body)
}

func (a *api) itemBody(ctx context.Context, item catalog.Item) (itemBody, error) {
	cur, err := a.currency(ctx)
	if err != nil {
		return itemBody{}, err
	}
	return newItemBody(item, cur)
}

// currency is the stored currency, read afresh for each request, or nil
// before one is set.
func (a *api) currency(ctx context.Context) (*currency.Currency, error) {
	setting, err := a.o.Currency.Get(ctx)
	if errors.Is(err, catalog.ErrNoCurrency) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &setting.Currency, nil
}

// newItemBody shows item, its price formatted in cur, which is nil before a
// currency is set.
func newItemBody(item catalog.Item, cur *currency.Currency) (itemBody, error) {
	body := itemBody{
		ID:                item.ID,
		SKU:               item.SKU,
		Name:              item.Name,
		Description:       optionalText(item.Description),
		Unit:              item.Unit,
		Category:          optionalText(item.Category),
		Tags:              item.Tags,
		LowStockThreshold: item.LowStockThreshold,
		HasImage:          item.HasImage,
		ImageID:           item.ImageID,
		ArchivedAt:        optionalTimestamp(item.ArchivedAt),
		CreatedAt:         timestamp(item.CreatedAt),
		UpdatedAt:         timestamp(item.UpdatedAt),
	}
	if body.Tags == nil {
		body.Tags = []string{}
	}
	if cur != nil {
		body.Currency = &cur.Code
	}
	if item.SellingPrice != nil {
		if cur == nil {
			return itemBody{}, fmt.Errorf("item %d has a price but no currency is set", item.ID)
		}
		price := cur.Format(*item.SellingPrice)
		body.SellingPrice = &price
	}
	return body, nil
}

// optionalText is nil, sent as null, for absent text.
func optionalText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// readFilter reads q, category, archived and low_stock from r's query, each
// at most once. readPage has already refused a query that can't be parsed.
func readFilter(r *http.Request) (catalog.Filter, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return catalog.Filter{}, errBadQuery
	}
	var f catalog.Filter
	if values, ok := q["q"]; ok {
		if len(values) != 1 {
			return catalog.Filter{}, errSearch
		}
		f.Q = values[0]
	}
	if values, ok := q["category"]; ok {
		if len(values) != 1 {
			return catalog.Filter{}, errCategory
		}
		f.Category = values[0]
	}
	if values, ok := q["archived"]; ok {
		if len(values) != 1 || values[0] != "include" {
			return catalog.Filter{}, errArchivedFilter
		}
		f.IncludeArchived = true
	}
	if values, ok := q["low_stock"]; ok {
		if len(values) != 1 || values[0] != "true" {
			return catalog.Filter{}, errLowStockFilter
		}
		f.LowStock = true
	}
	return f, nil
}

// itemID reads the item ID in r's path. One that isn't written as this API
// writes IDs is answered as an unknown item.
func itemID(r *http.Request) (int64, bool) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != raw {
		return 0, false
	}
	return id, true
}

// etag is the strong ETag of an item's version.
func etag(version int64) string {
	return `"` + strconv.FormatInt(version, 10) + `"`
}

// matchedVersion reads the version r's If-Match names. Without one ETag, or
// with * or a list, it is a 428 problem. One that isn't a strong ETag this
// API gave, a weak one included, comes back as 0, which no item has, so
// the store refuses it as stale after checking the item exists.
func matchedVersion(r *http.Request) (int64, error) {
	tags := etagList(r.Header.Values("If-Match"))
	if len(tags) != 1 || tags[0] == "*" {
		return 0, errPreconditionRequired
	}
	inner, ok := strings.CutPrefix(tags[0], `"`)
	if !ok {
		return 0, nil
	}
	inner, ok = strings.CutSuffix(inner, `"`)
	if !ok {
		return 0, nil
	}
	version, err := strconv.ParseInt(inner, 10, 64)
	if err != nil || version < 1 || etag(version) != tags[0] {
		return 0, nil
	}
	return version, nil
}

// etagList splits If-Match header lines into their members, keeping a comma
// inside quotes, and drops empty members as an HTTP list allows.
func etagList(lines []string) []string {
	var tags []string
	for _, line := range lines {
		isQuoted := false
		start := 0
		for i := range len(line) {
			switch line[i] {
			case '"':
				isQuoted = !isQuoted
			case ',':
				if !isQuoted {
					tags = appendMember(tags, line[start:i])
					start = i + 1
				}
			}
		}
		tags = appendMember(tags, line[start:])
	}
	return tags
}

func appendMember(tags []string, member string) []string {
	if member = strings.TrimSpace(member); member != "" {
		return append(tags, member)
	}
	return tags
}

// itemProblem answers the store's refusals, each with a fixed sentence
// rather than the wrapped error's text. Anything else passes on as a
// server error.
func itemProblem(err error) error {
	switch {
	case errors.Is(err, catalog.ErrNoItem):
		return errNotFound
	case errors.Is(err, catalog.ErrStale):
		return errStale
	case errors.Is(err, catalog.ErrArchived):
		return errArchived
	case errors.Is(err, catalog.ErrWrongState):
		return errWrongState
	case errors.Is(err, catalog.ErrSKUTaken):
		return errSKUTaken
	case errors.Is(err, catalog.ErrSearchTooLong):
		return errSearch
	case errors.Is(err, catalog.ErrNoImage):
		return errNoImage
	case errors.Is(err, catalog.ErrImageType):
		return errImageType
	case errors.Is(err, catalog.ErrImageTooLarge):
		return errImageTooLarge
	}
	if ve, ok := errors.AsType[*catalog.ValidationError](err); ok {
		return validationProblem(ve)
	}
	return err
}

// validationProblem answers a store's refused fields as a 422, each named by
// a pointer made of "/" and the field's name.
func validationProblem(ve *fieldcheck.Error) *problem.Problem {
	fields := make([]problem.Field, 0, len(ve.Fields))
	for _, f := range ve.Fields {
		fields = append(fields, problem.Field{Pointer: "/" + f.Field, Detail: f.Reason})
	}
	return &problem.Problem{
		Status: http.StatusUnprocessableEntity,
		Detail: "Some fields hold values that can't be stored; errors says which and why.",
		Fields: fields,
	}
}
