package web

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// Every value here is plain text exactly as it was stored. Escaping is left
// to the template, so that it stays the one defense against hostile text.

// changeKind says how a changed field is drawn.
type changeKind string

const (
	// changeInline is a short value: old, then new, on one line.
	changeInline changeKind = "inline"
	// changeWords is a long value, drawn as its word diff.
	changeWords changeKind = "words"
	// changeTags lists the tags removed and the tags added.
	changeTags changeKind = "tags"
	// changeImage shows the old and the new image.
	changeImage changeKind = "image"
	// changeText says what happened in New alone, for a value never shown,
	// such as a replaced key.
	changeText changeKind = "text"
)

// inlineLimit is the longest value, in characters, still shown whole on
// one line; a longer one is shown as a word diff.
const inlineLimit = 40

// maxDiffCells bounds the work of one word diff: the words that differ on
// each side, multiplied. Past it the diff shows the whole difference as one
// removed and one added part. Two 2000-character descriptions fit when an
// edit leaves their start and end alone, which most edits do.
const maxDiffCells = 1 << 20

// lineBreak is the text of a diff part that is a line break.
const lineBreak = "\n"

// diffState says whether a part is in both texts, only the old or only the
// new.
type diffState string

const (
	diffSame    diffState = "same"
	diffRemoved diffState = "removed"
	diffAdded   diffState = "added"
)

// diffPart is a run of words in one state, joined by single spaces, or a
// line break alone. A template puts one space between two parts unless one
// of them is a line break.
type diffPart struct {
	Text  string
	State diffState
}

// fieldChange is one field that differs between two versions. Old and New
// are empty for an absent value. OldImage and NewImage are 0 for no image.
type fieldChange struct {
	Label       string
	Kind        changeKind
	Old, New    string
	Words       []diffPart
	RemovedTags []string
	AddedTags   []string
	OldImage    int64
	NewImage    int64
}

// itemChanges lists the fields that differ from prev to cur, prices shown in
// money. The first version, prev nil, has nothing to compare.
func itemChanges(prev, cur *catalog.Item, money prices) []fieldChange {
	out := []fieldChange{}
	if prev == nil || cur == nil {
		return out
	}
	out = appendText(out, "Name", prev.Name, cur.Name)
	out = appendText(out, "SKU", prev.SKU, cur.SKU)
	out = appendText(out, "Category", prev.Category, cur.Category)
	out = appendText(out, "Unit", prev.Unit, cur.Unit)
	if !samePrice(prev.SellingPrice, cur.SellingPrice) {
		out = append(out, fieldChange{
			Label: "Selling price",
			Kind:  changeInline,
			Old:   priceText(money, prev.SellingPrice),
			New:   priceText(money, cur.SellingPrice),
		})
	}
	out = appendText(out, "Low-stock threshold", thresholdText(prev.LowStockThreshold), thresholdText(cur.LowStockThreshold))
	out = appendText(out, "Description", prev.Description, cur.Description)
	if c, ok := tagChange(prev.Tags, cur.Tags); ok {
		out = append(out, c)
	}
	if oldImage, newImage := imageOf(prev), imageOf(cur); oldImage != newImage {
		out = append(out, fieldChange{Label: "Image", Kind: changeImage, OldImage: oldImage, NewImage: newImage})
	}
	if prev.IsArchived() != cur.IsArchived() {
		out = append(out, fieldChange{
			Label: "Status",
			Kind:  changeInline,
			Old:   itemStatus(prev),
			New:   itemStatus(cur),
		})
	}
	return out
}

// userChanges lists what differs from prev to cur. A key is never shown: a
// new key version says only that the key was replaced.
func userChanges(prev, cur *auth.User) []fieldChange {
	out := []fieldChange{}
	if prev == nil || cur == nil {
		return out
	}
	out = appendText(out, "Name", prev.Name, cur.Name)
	if prev.Active() != cur.Active() {
		out = append(out, fieldChange{
			Label: "Status",
			Kind:  changeInline,
			Old:   userStatus(prev),
			New:   userStatus(cur),
		})
	}
	if prev.KeyVersion != cur.KeyVersion {
		out = append(out, fieldChange{Label: "Key", Kind: changeText, New: "Replaced"})
	}
	return out
}

// currencyChanges lists what differs in the currency from prev to cur.
func currencyChanges(prev, cur *catalog.CurrencySetting) []fieldChange {
	out := []fieldChange{}
	if prev == nil || cur == nil {
		return out
	}
	out = appendText(out, "Currency", prev.Currency.Code, cur.Currency.Code)
	return appendText(out, "Symbol", prev.Symbol, cur.Symbol)
}

// appendText adds a text field to out when it changed: whole on one line
// while both values are short, as a word diff otherwise.
func appendText(out []fieldChange, label, old, cur string) []fieldChange {
	if old == cur {
		return out
	}
	c := fieldChange{Label: label, Kind: changeInline, Old: old, New: cur}
	if max(utf8.RuneCountInString(old), utf8.RuneCountInString(cur)) > inlineLimit {
		c.Kind = changeWords
		c.Words = wordDiff(old, cur)
	}
	return append(out, c)
}

// tagChange compares tags ignoring case, so a tag whose casing alone changed
// counts as kept. ok is false when no tag was removed or added.
func tagChange(old, cur []string) (c fieldChange, ok bool) {
	removed, added := tagsMissing(old, cur), tagsMissing(cur, old)
	if len(removed) == 0 && len(added) == 0 {
		return fieldChange{}, false
	}
	return fieldChange{Label: "Tags", Kind: changeTags, RemovedTags: removed, AddedTags: added}, true
}

// tagsMissing lists the tags of from that are not in in, ignoring case,
// each once, sorted as tags are stored.
func tagsMissing(from, in []string) []string {
	kept := make(map[string]bool, len(in))
	for _, t := range in {
		kept[strings.ToLower(t)] = true
	}
	out := []string{}
	for _, t := range from {
		key := strings.ToLower(t)
		if kept[key] {
			continue
		}
		kept[key] = true
		out = append(out, t)
	}
	slices.SortStableFunc(out, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	return out
}

func samePrice(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// priceText is a price as the price template shows it, the symbol held to
// the amount by a no-break space; empty for no price. Without a currency,
// which no stored price lacks, it falls back to the minor units.
func priceText(money prices, minorUnits *int64) string {
	if minorUnits == nil {
		return ""
	}
	p := money.Price(minorUnits)
	if p == nil {
		return strconv.FormatInt(*minorUnits, 10)
	}
	return p.Symbol + noBreakSpace + p.Amount
}

// thresholdText is a low-stock threshold in digits; empty for none.
func thresholdText(n *int64) string {
	if n == nil {
		return ""
	}
	return strconv.FormatInt(*n, 10)
}

func imageOf(it *catalog.Item) int64 {
	if it.ImageID == nil {
		return 0
	}
	return *it.ImageID
}

func itemStatus(it *catalog.Item) string {
	if it.IsArchived() {
		return "Archived"
	}
	return "Active"
}

func userStatus(u *auth.User) string {
	if u.Active() {
		return "Active"
	}
	return "Deactivated"
}

// wordDiff marks the words removed from old and added in cur. Words are
// split on spaces; line breaks are kept as parts of their own so that text
// written on several lines is shown on as many. The words both share at the
// start and the end are set aside first; past maxDiffCells the rest is shown
// as one removed and one added run.
func wordDiff(old, cur string) []diffPart {
	a, b := diffTokens(old), diffTokens(cur)
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	var p partBuilder
	p.add(a[:head], diffSame)
	p.middle(a[head:len(a)-tail], b[head:len(b)-tail])
	p.add(a[len(a)-tail:], diffSame)
	return p.finish()
}

// diffTokens splits s into words and line breaks.
func diffTokens(s string) []string {
	out := []string{}
	for i, line := range strings.Split(s, lineBreak) {
		if i > 0 {
			out = append(out, lineBreak)
		}
		out = append(out, strings.Fields(line)...)
	}
	return out
}

// partBuilder gathers tokens into parts, joining neighbouring words of one
// state. Words wait in words and are joined once, so a long run costs no
// more than its length.
type partBuilder struct {
	parts []diffPart
	words []string
	state diffState
}

func (p *partBuilder) add(tokens []string, state diffState) {
	for _, t := range tokens {
		if t == lineBreak {
			p.flush()
			p.parts = append(p.parts, diffPart{Text: lineBreak, State: state})
			continue
		}
		if len(p.words) > 0 && p.state != state {
			p.flush()
		}
		p.words = append(p.words, t)
		p.state = state
	}
}

func (p *partBuilder) flush() {
	if len(p.words) == 0 {
		return
	}
	p.parts = append(p.parts, diffPart{Text: strings.Join(p.words, " "), State: p.state})
	p.words = p.words[:0]
}

// finish is the parts gathered, never nil.
func (p *partBuilder) finish() []diffPart {
	p.flush()
	if p.parts == nil {
		return []diffPart{}
	}
	return p.parts
}

// middle adds the diff of a and b, which share no first or last token: a
// longest common subsequence, or the whole of each past maxDiffCells.
func (p *partBuilder) middle(a, b []string) {
	if len(a) == 0 || len(b) == 0 || len(b) > maxDiffCells/len(a) {
		p.add(a, diffRemoved)
		p.add(b, diffAdded)
		return
	}
	// lcs[i*w+j] is the length of the longest common subsequence of a[i:]
	// and b[j:]. It fits uint16: it is at most the shorter side, which the
	// cap holds to 1024.
	w := len(b) + 1
	lcs := make([]uint16, (len(a)+1)*w)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			switch {
			case a[i] == b[j]:
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
			default:
				lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			p.add(a[i:i+1], diffSame)
			i, j = i+1, j+1
		case lcs[(i+1)*w+j] >= lcs[i*w+j+1]:
			p.add(a[i:i+1], diffRemoved)
			i++
		default:
			p.add(b[j:j+1], diffAdded)
			j++
		}
	}
	p.add(a[i:], diffRemoved)
	p.add(b[j:], diffAdded)
}

// noBreakSpace is U+00A0, written as a code point so it can be seen.
const noBreakSpace = string(rune(0x00A0))
