package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/AhmdSkr/invend/internal/catalog"
)

// newItemPath is the new item form.
const newItemPath = itemsPath + "/new"

// newItemUnit is the unit a fresh new item form starts with.
const newItemUnit = "pcs"

// Each refusal on the item forms is worded here, never by the error's own
// text, which carries the wrapping of the layers below. A refused field says
// why beside it, in the catalog's own sentence.
const (
	itemFormRefused   = "The item was not saved. Check the fields marked below."
	itemSKUTaken      = "That SKU is taken, so the item was not saved."
	itemSKUTakenField = "Another item already has this SKU."
	itemFormTooLarge  = "The form was too large to read, so nothing was saved. An image is at most 500 KiB."
	itemArchivedEdit  = "This item is archived. Unarchive it to edit it."
	itemImageNotSaved = "The item was saved, but its image could not be stored. Upload it again here."
	itemImageDropped  = "The image wasn't kept; choose it again."
)

// itemFields are the values an item form shows: what is stored, or what a
// refused form sent. Tags are one comma-separated line, as the form takes
// them; a tag can't hold a comma, so the line reads back unchanged.
type itemFields struct {
	SKU         string
	Name        string
	Description string
	Unit        string
	Category    string
	Tags        string
	Price       string
	Threshold   string
}

// newItemForm shows the new item form, empty but for its unit, with why the
// last one was refused in a toast when one waits to be shown.
func (s *site) newItemForm(w http.ResponseWriter, r *http.Request) {
	p := itemFormPage{viewer: viewerOf(r.Context()), Fields: itemFields{Unit: newItemUnit}}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(newItemPath)); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillItemForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, http.StatusOK, p)
}

// createItem stores the item the new form sent with the image chosen with
// it, in one write, and goes to the new item's page. The whole body is held
// in memory. An image that is refused is checked before the item is stored,
// which is then stored without it, and its page says why the image was not
// stored.
func (s *site) createItem(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(multipartMemory); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		s.refuseUnreadForm(w, r, err, newItemPath, itemFormTooLarge)
		return
	}
	if r.MultipartForm != nil {
		// The form is held in memory, so there are no files to remove; this
		// only guards against that ever changing.
		defer func() { _ = r.MultipartForm.RemoveAll() }()
	}
	f := itemFieldsFrom(r)
	in := catalog.NewItem{
		SKU:         f.SKU,
		Name:        f.Name,
		Description: f.Description,
		Unit:        f.Unit,
		Category:    f.Category,
		Tags:        splitTags(f.Tags),

		LowStockThreshold: thresholdOf(f.Threshold),
	}
	if strings.TrimSpace(f.Price) != "" {
		in.SellingPrice = &f.Price
	}
	data, isChosen, imageErr := chosenImage(r)
	if isChosen && imageErr == nil {
		imageErr = catalog.CheckImage(data)
	}
	if isChosen && imageErr == nil {
		in.Image = data
	}

	item, err := s.items.Create(r.Context(), s.actorOf(r), in)
	if err != nil {
		// A browser can't refill a file input, so the form says the image
		// it had is gone.
		p := itemFormPage{Fields: f}
		if isChosen {
			p.ImageReason = itemImageDropped
		}
		s.refuseItemForm(w, r, p, err)
		return
	}
	if imageErr != nil {
		message := imageRefusal(imageErr)
		if message == "" {
			s.log.ErrorContext(r.Context(), "store a new item's image", "item_id", item.ID, "error", imageErr)
			message = itemImageNotSaved
		}
		s.refuse(w, r, &url.URL{Path: itemPath(item.ID)}, message, "", nil)
		return
	}
	http.Redirect(w, r, itemPath(item.ID), http.StatusSeeOther)
}

// editItemForm shows the item's fields to change, with the version they
// were read at. An archived item can't be edited, so its page is shown
// instead, saying so.
func (s *site) editItemForm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.itemID(w, r)
	if !ok {
		return
	}
	item, err := s.items.Get(r.Context(), id)
	if err != nil {
		s.refuseItemChange(w, r, id, err, "")
		return
	}
	if item.IsArchived() {
		s.refuse(w, r, &url.URL{Path: itemPath(id)}, itemArchivedEdit, "", nil)
		return
	}
	p := itemFormPage{
		viewer:   viewerOf(r.Context()),
		ItemID:   id,
		ItemName: item.Name,
		ItemSKU:  item.SKU,
		Version:  item.Version,
	}
	who, _ := userFrom(r.Context())
	if re, ok := s.refusals.takeForPage(w, r, who.session.ID, refusalOn(itemEditPath(id))); ok {
		p.Toasts = []toast{{Text: re.message, IsError: true}}
	}
	if err := s.fillItemForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	p.Fields = storedFields(item, p.prices)
	s.show(w, r, http.StatusOK, p)
}

// updateItem changes the item to what the edit form sent, at the version
// it was read at, and returns to the item's page. Every field on the form
// is sent, so each is set, and an empty optional one is cleared. The price
// is left alone only when it was not sent: the form disables it while no
// currency is set.
func (s *site) updateItem(w http.ResponseWriter, r *http.Request) {
	id, ok := s.itemID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.refuseUnreadForm(w, r, err, itemEditPath(id), itemFormTooLarge)
		return
	}
	version, ok := s.formVersion(w, r)
	if !ok {
		return
	}
	f := itemFieldsFrom(r)
	_, isPriceSent := r.PostForm[catalog.FieldSellingPrice]
	_, err := s.items.Patch(r.Context(), s.actorOf(r), id, patchOf(f, isPriceSent), version)
	switch {
	case err == nil:
		http.Redirect(w, r, itemPath(id), http.StatusSeeOther)
	case errors.Is(err, catalog.ErrStale):
		// Nothing sent is kept: the form comes back with the item as it is now.
		s.refuse(w, r, &url.URL{Path: itemEditPath(id)}, itemStale, "", nil)
	case errors.Is(err, catalog.ErrArchived):
		s.refuseItemChange(w, r, id, err, itemArchivedEdit)
	case errors.Is(err, catalog.ErrNoItem):
		s.refuseItemChange(w, r, id, err, "")
	default:
		item, getErr := s.items.Get(r.Context(), id)
		if getErr != nil {
			s.refuseItemChange(w, r, id, getErr, "")
			return
		}
		p := itemFormPage{ItemID: id, ItemName: item.Name, ItemSKU: item.SKU, Version: version, Fields: f}
		s.refuseItemForm(w, r, p, err)
	}
}

// refuseItemForm shows the form p again with what was sent, each refused
// field's reason beside it and one toast saying the item was not saved. An
// error that is not a refusal is a failure.
func (s *site) refuseItemForm(w http.ResponseWriter, r *http.Request, p itemFormPage, err error) {
	var status int
	switch invalid, isInvalid := errors.AsType[*catalog.ValidationError](err); {
	case isInvalid:
		status = http.StatusUnprocessableEntity
		p.Reasons = reasonsOf(invalid)
		p.Toasts = []toast{{Text: itemFormRefused, IsError: true}}
	case errors.Is(err, catalog.ErrSKUTaken):
		status = http.StatusConflict
		p.Reasons = map[string]string{catalog.FieldSKU: itemSKUTakenField}
		p.Toasts = []toast{{Text: itemSKUTaken, IsError: true}}
	default:
		s.fail(w, r, err)
		return
	}
	p.viewer = viewerOf(r.Context())
	if err := s.fillItemForm(r.Context(), &p); err != nil {
		s.fail(w, r, err)
		return
	}
	s.show(w, r, status, p)
}

// refuseUnreadForm answers a form body that could not be read. One over the
// size limit goes back to the form at path, which says tooLarge; the rest of it
// was never read, so nothing sent can be kept.
func (s *site) refuseUnreadForm(w http.ResponseWriter, r *http.Request, err error, path, tooLarge string) {
	if _, isTooLarge := errors.AsType[*http.MaxBytesError](err); isTooLarge {
		s.refuse(w, r, &url.URL{Path: path}, tooLarge, "", nil)
		return
	}
	s.renderError(w, r, http.StatusBadRequest, "The request could not be read.")
}

// fillItemForm reads what an item form offers besides its fields: the
// currency prices are in, and the categories, units and tags in use.
func (s *site) fillItemForm(ctx context.Context, p *itemFormPage) error {
	var err error
	if p.prices, p.NeedsCurrency, err = s.readPrices(ctx); err != nil {
		return err
	}
	if p.Categories, err = s.items.Categories(ctx); err != nil {
		return err
	}
	if p.Units, err = s.items.Units(ctx); err != nil {
		return err
	}
	p.TagSuggestions, err = s.items.Tags(ctx)
	return err
}

// itemFieldsFrom reads the fields an item form sent. A unit or category
// typed in the box for a new one wins over the one picked; tags are tidied
// into the line the form shows them as.
func itemFieldsFrom(r *http.Request) itemFields {
	return itemFields{
		SKU:         r.PostFormValue(catalog.FieldSKU),
		Name:        r.PostFormValue(catalog.FieldName),
		Description: r.PostFormValue(catalog.FieldDescription),
		Unit:        pickedOrNew(r, catalog.FieldUnit),
		Category:    pickedOrNew(r, catalog.FieldCategory),
		Tags:        strings.Join(splitTags(r.PostFormValue(catalog.FieldTags)), ", "),
		Price:       r.PostFormValue(catalog.FieldSellingPrice),
		Threshold:   r.PostFormValue(catalog.FieldLowStockThreshold),
	}
}

// pickedOrNew is the value of a picker: the box named new_<field> when it
// holds anything, otherwise the select named field.
func pickedOrNew(r *http.Request, field string) string {
	if typed := strings.TrimSpace(r.PostFormValue("new_" + field)); typed != "" {
		return typed
	}
	return r.PostFormValue(field)
}

// splitTags splits a comma-separated line into its tags, trimmed, dropping
// empty ones. The store checks the rest.
func splitTags(line string) []string {
	tags := []string{}
	for tag := range strings.SplitSeq(line, ",") {
		if tag = strings.TrimSpace(tag); tag != "" {
			tags = append(tags, tag)
		}
	}
	return tags
}

// patchOf is the change the edit form's fields make.
func patchOf(f itemFields, isPriceSent bool) catalog.Patch {
	p := catalog.Patch{
		SKU:         catalog.Set(f.SKU),
		Name:        catalog.Set(f.Name),
		Description: optionalChange(f.Description),
		Unit:        catalog.Set(f.Unit),
		Category:    optionalChange(f.Category),
		Tags:        catalog.Set(splitTags(f.Tags)),

		LowStockThreshold: thresholdChange(f.Threshold),
	}
	if isPriceSent {
		p.SellingPrice = optionalChange(f.Price)
	}
	return p
}

// optionalChange sets an optional field to v, or clears it when v is empty.
func optionalChange(v string) catalog.Change[string] {
	if strings.TrimSpace(v) == "" {
		return catalog.Clear[string]()
	}
	return catalog.Set(v)
}

// thresholdOf is the threshold typed, nil when nothing was. What is not a
// whole number that fits, or leads with a plus sign, reads as -1, which the
// catalog refuses, so it is said why in the catalog's own sentence, along
// with any other field's.
func thresholdOf(typed string) *int64 {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil
	}
	n, err := strconv.ParseInt(typed, 10, 64)
	if err != nil || strings.HasPrefix(typed, "+") {
		n = -1
	}
	return &n
}

// thresholdChange sets the threshold to the one typed, or clears it when
// nothing was.
func thresholdChange(typed string) catalog.Change[int64] {
	if n := thresholdOf(typed); n != nil {
		return catalog.Set(*n)
	}
	return catalog.Clear[int64]()
}

// storedFields are item's fields as the edit form fills them, the price
// ungrouped as the form reads it back.
func storedFields(item catalog.Item, pr prices) itemFields {
	f := itemFields{
		SKU:         item.SKU,
		Name:        item.Name,
		Description: item.Description,
		Unit:        item.Unit,
		Category:    item.Category,
		Tags:        strings.Join(item.Tags, ", "),
	}
	if item.SellingPrice != nil && pr.setting != nil {
		f.Price = pr.setting.Currency.Format(*item.SellingPrice)
	}
	if item.LowStockThreshold != nil {
		f.Threshold = strconv.FormatInt(*item.LowStockThreshold, 10)
	}
	return f
}

// reasonsOf maps each refused field to why, joining the reasons of a field
// refused more than once.
func reasonsOf(invalid *catalog.ValidationError) map[string]string {
	reasons := map[string]string{}
	for _, fe := range invalid.Fields {
		if had, ok := reasons[fe.Field]; ok {
			reasons[fe.Field] = had + " " + fe.Reason
			continue
		}
		reasons[fe.Field] = fe.Reason
	}
	return reasons
}

// chosenImage reads the image chosen on the new item form. isChosen is
// false when none was: a form sent without a multipart body has none, and
// a browser sends an empty file input as a plain field, not a file.
func chosenImage(r *http.Request) (data []byte, isChosen bool, err error) {
	if r.MultipartForm == nil {
		return nil, false, nil
	}
	data, err = uploadedImage(r)
	if errors.Is(err, errNoImageFile) {
		return nil, false, nil
	}
	return data, true, err
}

// itemEditPath is the edit form of item id.
func itemEditPath(id int64) string {
	return itemPath(id) + "/edit"
}
