package web

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// The feed turns recorded actions and item versions into the rows the audit,
// account and item history pages draw. Every value is plain text exactly as
// it was stored, so the template's escaping stays the one defense. What a
// viewer may not see is left out of the row, never hidden by the template.

// feedPageSize is how many rows a feed page shows.
const feedPageSize = 20

// Kinds of row, for the tile a template draws.
const (
	feedKindSetup   = "setup"
	feedKindVersion = "version"
)

// Tones of an item history's version tile.
const (
	toneEdit    = "edit"
	toneCreated = "created"
	toneNone    = "none"
)

// feedName is a name, linked when Href is set and plain otherwise.
type feedName struct {
	Name string
	Href string
}

// sentencePart is a run of a row's sentence. Truncate marks the object, drawn
// on one line and cut, its whole text in the title. Mono marks an ID. After
// an actor, the first part starts with the space that follows the name.
type sentencePart struct {
	Text     string
	Href     string
	Truncate bool
	Mono     bool
}

// feedRef is what an action touched and the version it made. Text is empty
// when only the version is shown; either href is empty for plain text.
type feedRef struct {
	Text        string
	Href        string
	Version     int64
	VersionHref string
}

// effectGroup is the effects of one name on one action. Other marks an
// effect the feed has no words for: the template shows its Name.
type effectGroup struct {
	Name     string
	Resource string
	Label    string
	Other    bool
	// Value and its link: the currency code a setup set.
	Value     string
	ValueHref string
	IDs       []int64
	Count     int
	// IDHref links each ID, or is empty for plain IDs. Hrefs, when set,
	// links each ID to a page of its own instead, in the order of IDs.
	IDHref string
	Hrefs  []string
}

// recostedEffect is the effect of a sale, waste or stocktake re-costed by a
// change to a purchase.
const recostedEffect = "cost.recosted"

// recostedKind is how a re-costed document of one resource is named: its
// label for a group, its words for a count, and where its page is.
type recostedKind struct {
	Label    string
	One      string
	Many     string
	BasePath func(id int64) string
}

// recostedKindOf is the kind of document an effect re-costed, a sale for any
// resource it does not know.
func recostedKindOf(resource string) recostedKind {
	switch resource {
	case "waste":
		return recostedKind{Label: "Wastes re-costed", One: "waste", Many: "wastes", BasePath: wastePath}
	case "stocktakes":
		return recostedKind{
			Label:    "Stocktakes re-costed",
			One:      "stocktake",
			Many:     "stocktakes",
			BasePath: stocktakePath,
		}
	}
	return recostedKind{Label: "Sales re-costed", One: "sale", Many: "sales", BasePath: salePath}
}

// Href is where the ID at i leads, or empty for a plain ID.
func (g effectGroup) Href(i int) string {
	if i < len(g.Hrefs) {
		return g.Hrefs[i]
	}
	return g.IDHref
}

// recostedHref is the version of the document a re-cost made, or the
// document itself when the effect names no version.
func recostedHref(ef audit.Effect) string {
	base := recostedKindOf(ef.Resource).BasePath(ef.ResourceID)
	if ef.Version == nil {
		return base
	}
	return base + "/history/" + strconv.FormatInt(*ef.Version, 10)
}

// howWhere is how and from where an action was done, given only to a viewer
// allowed to see it. Token.Name is empty when the token has been pruned, and
// Address is empty when none was kept.
type howWhere struct {
	Through   string
	SessionID int64
	TokenID   int64
	Token     feedName
	Address   string
}

// versionTile is an item history row's tile: its version, the anchor it
// holds and the link to the version's page.
type versionTile struct {
	Version int64
	Anchor  string
	Href    string
	Tone    string
}

// feedRow is one action, or one item version, in a feed.
type feedRow struct {
	Key  string
	At   time.Time
	Kind string
	// Actor is zero when You is set or nobody was recorded.
	Actor feedName
	You   bool
	Verb  []sentencePart
	// Plain is the whole sentence as text.
	Plain      string
	Via        string
	ShowVia    bool
	TokenLabel feedName
	Ref        *feedRef
	Hint       string
	Note       string
	Changes    []fieldChange
	// ChangesFrom is the version Changes compare against, 0 for none.
	ChangesFrom int64
	// Created marks the first version: there is nothing to compare.
	Created bool
	// NoEarlier marks a version whose earlier one is not recorded.
	NoEarlier bool
	// Unrecorded marks a version with no recorded action: who made it and
	// how are unknown.
	Unrecorded bool
	Effects    []effectGroup
	// EffectsCount is how many effects the action has in all, and
	// EffectsHref the page that lists them; both are set on /audit only, when
	// the row lists fewer.
	EffectsCount int
	EffectsHref  string
	// How is nil when this viewer may not see how or from where.
	How         *howWhere
	ViewHref    string
	VersionTile *versionTile
	// Values is the item as a version that has no changes to show held it,
	// and ValuesPrice its price as shown, empty for none.
	Values      *catalog.Item
	ValuesPrice string
}

// feedData is what the feed reads, loaded beforehand. Root is the viewer's
// role.
type feedData struct {
	Root          bool
	UserNames     map[int64]string
	ItemNames     map[int64]string
	Tokens        map[int64]auth.TokenRef
	ItemPairs     map[catalog.VersionRef][2]*catalog.Item
	UserPairs     map[auth.VersionRef][2]*auth.User
	CurrencyPairs map[int64][2]*catalog.CurrencySetting
	Money         prices
}

var viaLabels = map[string]string{
	audit.ViaSession: "Session",
	audit.ViaToken:   "Token",
	audit.ViaCLI:     "Command line",
	audit.ViaSetup:   "Setup",
}

// feedPage says which page a row is built for.
type feedPage int

const (
	feedAuditPage feedPage = iota
	feedAccountPage
)

// auditRows builds root's /audit rows. Any other viewer gets none.
func auditRows(entries []audit.Entry, data feedData) []feedRow {
	rows := []feedRow{}
	if !data.Root {
		return rows
	}
	for _, e := range entries {
		rows = append(rows, entryRow(e, sentenceCtx{entry: e, page: feedAuditPage, data: data}))
	}
	return rows
}

// accountRows builds viewerID's account history: the actions they took and
// the ones they are a subject of. Any other entry is left out.
func accountRows(entries []audit.Entry, viewerID int64, data feedData) []feedRow {
	rows := []feedRow{}
	for _, e := range entries {
		c := sentenceCtx{entry: e, page: feedAccountPage, viewer: viewerID, data: data}
		if !c.you() && !c.subject() {
			continue
		}
		rows = append(rows, entryRow(e, c))
	}
	return rows
}

// sentenceCtx is what a row's sentence depends on.
type sentenceCtx struct {
	entry  audit.Entry
	page   feedPage
	viewer int64
	data   feedData
}

// you reports whether the viewer took the action, on the account page.
func (c sentenceCtx) you() bool { return c.page == feedAccountPage && c.entry.UserID == c.viewer }

// subject reports whether the action is about the viewer, on the account page.
func (c sentenceCtx) subject() bool {
	if c.page != feedAccountPage {
		return false
	}
	return slices.ContainsFunc(c.entry.Subjects, func(s audit.Subject) bool { return s.UserID == c.viewer })
}

// aboutYou reports whether the action acts on the viewer's own account.
func (c sentenceCtx) aboutYou() bool {
	return c.page == feedAccountPage && c.entry.Resource == "users" && c.entry.ResourceID == c.viewer
}

func entryRow(e audit.Entry, c sentenceCtx) feedRow {
	verb, _ := sentenceFor(c)
	row := feedRow{
		Key:     "a" + strconv.FormatInt(e.ID, 10),
		At:      e.At,
		Kind:    entryKind(e),
		You:     c.you(),
		Verb:    verb,
		Via:     viaLabel(e.Via),
		ShowVia: e.Via != "",
		Ref:     entryRef(c),
		Effects: effectGroups(c),
	}
	if !row.You {
		row.Actor = userName(c.data, e.UserID, c.data.Root)
	}
	row.Plain = plainSentence(row)
	// The effects page is root's, so only /audit leads to it.
	if c.page == feedAuditPage && e.EffectsCount > len(e.Effects) {
		row.EffectsCount = e.EffectsCount
		row.EffectsHref = auditEffectsPath(e.ID)
	}
	if e.Version != nil {
		row.Changes, row.ChangesFrom, row.Created, row.NoEarlier = entryChanges(e, c.data)
		if e.Resource == "items" {
			row.ViewHref = itemVersionHref(e.ResourceID, *e.Version)
		}
	}
	row.Hint = feedHint(row.Changes, row.Effects)
	if c.subject() {
		for _, s := range e.Subjects {
			if s.UserID == c.viewer {
				row.Note = s.Note
			}
		}
	}
	// How, the token used and the address are root's on /audit and the
	// actor's own on their account page; anyone else gets none of them.
	if c.page == feedAuditPage || row.You {
		row.How = entryHow(c)
		row.TokenLabel = usedToken(c)
	}
	return row
}

func entryKind(e audit.Entry) string {
	if e.Action == "setup" {
		return feedKindSetup
	}
	return e.Resource
}

func viaLabel(via string) string {
	if label, ok := viaLabels[via]; ok {
		return label
	}
	return via
}

// userName is a user's current name, linked to root's audit of them when
// link is set.
func userName(data feedData, id int64, link bool) feedName {
	name, ok := data.UserNames[id]
	if !ok {
		name = "user #" + strconv.FormatInt(id, 10)
	}
	if !link {
		return feedName{Name: name}
	}
	return feedName{Name: name, Href: "/audit?user=" + strconv.FormatInt(id, 10)}
}

// plainSentence is the row's sentence as text, for a button's name.
func plainSentence(row feedRow) string {
	var b strings.Builder
	switch {
	case row.You:
		b.WriteString("You")
	case row.Actor.Name != "":
		b.WriteString(row.Actor.Name)
	}
	for _, p := range row.Verb {
		b.WriteString(p.Text)
	}
	return strings.TrimSpace(b.String())
}

// entryRef is what the row touched: on /audit, a link to the audit of it and
// the version it made; on the account page, the item version or the
// viewer's own session or token.
func entryRef(c sentenceCtx) *feedRef {
	e := c.entry
	ref := &feedRef{}
	if e.Version != nil {
		ref.Version = *e.Version
		if e.Resource == "items" {
			ref.VersionHref = itemVersionHref(e.ResourceID, *e.Version)
		}
	}
	id := strconv.FormatInt(e.ResourceID, 10)
	if c.page == feedAuditPage {
		ref.Text = e.Resource + " #" + id
		switch e.Resource {
		case "purchases":
			ref.Text = e.Resource + " " + purchaseNumber(e.ResourceID)
		case "sales":
			ref.Text = e.Resource + " " + saleNumber(e.ResourceID)
		case "refunds":
			ref.Text = e.Resource + " " + refundNumber(e.ResourceID)
		case "returns":
			ref.Text = e.Resource + " " + returnNumber(e.ResourceID)
		}
		ref.Href = "/audit?" + url.Values{"resource": {e.Resource}, "resource_id": {id}}.Encode()
		return ref
	}
	switch {
	case e.Resource == "items" && ref.Version != 0:
		return ref
	case c.you() && e.Resource == "sessions":
		return &feedRef{Text: "session #" + id}
	case c.you() && e.Resource == "tokens":
		return &feedRef{Text: "token #" + id}
	}
	return nil
}

func itemVersionHref(itemID, version int64) string {
	return fmt.Sprintf("/items/%d/history/%d", itemID, version)
}

// entryChanges compares the version the action made with the one before it.
func entryChanges(e audit.Entry, data feedData) (changes []fieldChange, from int64, created, noEarlier bool) {
	v := *e.Version
	if v <= 1 {
		return nil, 0, true, false
	}
	var prevOK, curOK bool
	switch e.Resource {
	case "items":
		pair := data.ItemPairs[catalog.VersionRef{ID: e.ResourceID, Version: v}]
		prevOK, curOK = pair[0] != nil, pair[1] != nil
		if prevOK && curOK {
			changes = itemChanges(pair[0], pair[1], data.Money)
		}
	case "users":
		pair := data.UserPairs[auth.VersionRef{ID: e.ResourceID, Version: v}]
		prevOK, curOK = pair[0] != nil, pair[1] != nil
		if prevOK && curOK {
			changes = userChanges(pair[0], pair[1])
		}
	case "currency":
		pair := data.CurrencyPairs[v]
		prevOK, curOK = pair[0] != nil, pair[1] != nil
		if prevOK && curOK {
			changes = currencyChanges(pair[0], pair[1])
		}
	default:
		return nil, 0, false, false
	}
	if !prevOK {
		return nil, 0, false, true
	}
	if !curOK {
		return nil, 0, false, false
	}
	return changes, v - 1, false, false
}

// effectGroups gathers the action's listed effects by name, in the order first
// seen, each with their IDs and how many the action has of that name in all.
// Re-costed documents are grouped by their resource too, as each kind has its
// own pages; the effects past the listed ones are known by name only, so they
// are counted with the last group of that name.
func effectGroups(c sentenceCtx) []effectGroup {
	groups := []effectGroup{}
	at := map[string]int{}
	lastRecosted := -1
	for _, ef := range c.entry.Effects {
		key := ef.Name
		if ef.Name == recostedEffect {
			key += "/" + ef.Resource
		}
		i, ok := at[key]
		if !ok {
			i = len(groups)
			at[key] = i
			groups = append(groups, newEffectGroup(c, ef))
			groups[i].Count = c.entry.EffectCounts[ef.Name]
			if ef.Name == recostedEffect {
				groups[i].Count = 0
				lastRecosted = i
			}
		}
		groups[i].IDs = append(groups[i].IDs, ef.ResourceID)
		if ef.Name == recostedEffect {
			groups[i].Count++
			groups[i].Hrefs = append(groups[i].Hrefs, recostedHref(ef))
		}
	}
	if lastRecosted >= 0 {
		listed := 0
		for _, g := range groups {
			if g.Name == recostedEffect {
				listed += g.Count
			}
		}
		if rest := c.entry.EffectCounts[recostedEffect] - listed; rest > 0 {
			groups[lastRecosted].Count += rest
		}
	}
	return groups
}

func newEffectGroup(c sentenceCtx, ef audit.Effect) effectGroup {
	name := ef.Name
	g := effectGroup{Name: name, Resource: ef.Resource, IDs: []int64{}, Hrefs: []string{}}
	switch name {
	case recostedEffect:
		g.Label = recostedKindOf(ef.Resource).Label
	case "session.ended":
		g.Label = "Sessions ended"
	case "token.revoked":
		g.Label = "Tokens revoked"
		g.IDHref = effectTokensHref(c)
	case "currency.set":
		g.Label = "Currency set"
		g.ValueHref = "/currency"
		if pair, ok := c.data.CurrencyPairs[1]; ok && pair[1] != nil {
			g.Label = "Currency set to"
			g.Value = pair[1].Currency.Code
		}
	default:
		g.Label = "Effect"
		g.Other = true
	}
	return g
}

// effectTokensHref is where revoked tokens are listed: the owner's tokens
// page for root, the viewer's own tokens on their account.
func effectTokensHref(c sentenceCtx) string {
	e := c.entry
	if e.Resource != "users" {
		return ""
	}
	if c.page == feedAccountPage && e.ResourceID == c.viewer {
		return "/account#table-tokens"
	}
	if c.data.Root {
		return "/users/" + strconv.FormatInt(e.ResourceID, 10) + "/tokens"
	}
	return ""
}

// feedHint is a row's few words on what happened: its effects, or else the
// fields it changed.
func feedHint(changes []fieldChange, effects []effectGroup) string {
	if len(effects) > 0 {
		return effectsHint(effects)
	}
	if len(changes) > 3 {
		return strconv.Itoa(len(changes)) + " fields"
	}
	return strings.Join(changeLabels(changes), ", ")
}

// effectsHint names the first two kinds of effect and counts the rest. The
// documents a re-cost changed are one kind, however many of each they are.
func effectsHint(effects []effectGroup) string {
	kinds := [][]effectGroup{}
	recosted := -1
	for _, g := range effects {
		if g.Name != recostedEffect {
			kinds = append(kinds, []effectGroup{g})
			continue
		}
		if recosted < 0 {
			recosted = len(kinds)
			kinds = append(kinds, []effectGroup{})
		}
		kinds[recosted] = append(kinds[recosted], g)
	}
	parts := []string{}
	for _, k := range kinds[:min(2, len(kinds))] {
		g := k[0]
		switch g.Name {
		case "session.ended":
			parts = append(parts, counted(g.Count, "session", "sessions")+" ended")
		case "token.revoked":
			parts = append(parts, counted(g.Count, "token", "tokens")+" revoked")
		case "currency.set":
			parts = append(parts, "Currency set")
		case recostedEffect:
			parts = append(parts, recostedPhrase(k)+" re-costed")
		default:
			parts = append(parts, fmt.Sprintf("%s (%d)", g.Name, g.Count))
		}
	}
	if rest := len(kinds) - 2; rest > 0 {
		parts = append(parts, strconv.Itoa(rest)+" more")
	}
	return strings.Join(parts, ", ")
}

// recostedPhrase counts the re-costed documents of each kind, as "2 sales and
// 1 waste".
func recostedPhrase(groups []effectGroup) string {
	items := make([]string, 0, len(groups))
	for _, g := range groups {
		k := recostedKindOf(g.Resource)
		items = append(items, counted(g.Count, k.One, k.Many))
	}
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

func counted(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

func changeLabels(changes []fieldChange) []string {
	out := make([]string, 0, len(changes))
	for _, ch := range changes {
		out = append(out, ch.Label)
	}
	return out
}

// entryHow is how and from where the action was done. The caller decides
// whether the viewer may see it.
func entryHow(c sentenceCtx) *howWhere {
	e := c.entry
	h := &howWhere{Address: e.Address}
	switch e.Via {
	case audit.ViaSession:
		h.Through = "Signed-in session"
		h.SessionID = deref(e.SessionID)
	case audit.ViaToken:
		h.Through = "API token"
		h.TokenID = deref(e.TokenID)
		h.Token = usedToken(c)
		if _, ok := c.data.Tokens[h.TokenID]; !ok {
			h.Token = feedName{}
		}
	case audit.ViaCLI:
		h.Through = "Command line on the server"
	case audit.ViaSetup:
		h.Through = "Setup page, which opened session"
		h.SessionID = deref(e.SessionID)
	default:
		h.Through = e.Via
	}
	return h
}

// usedToken names the token an action was done with: its label as it was
// then, linked to where the token is listed; "API token #id" in plain text
// once it has been pruned.
func usedToken(c sentenceCtx) feedName {
	e := c.entry
	if e.Via != audit.ViaToken || e.TokenID == nil {
		return feedName{}
	}
	ref, ok := c.data.Tokens[*e.TokenID]
	if !ok {
		return feedName{Name: "API token #" + strconv.FormatInt(*e.TokenID, 10)}
	}
	return feedName{Name: e.TokenLabel, Href: tokenHref(c, ref.UserID)}
}

// tokenHref is where a token of owner is listed, for this viewer, or empty
// when there is no such page for them.
func tokenHref(c sentenceCtx, owner int64) string {
	if c.page == feedAccountPage && owner == c.viewer {
		return "/account#table-tokens"
	}
	if c.data.Root {
		return "/users/" + strconv.FormatInt(owner, 10) + "/tokens"
	}
	return ""
}

func deref(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// sentences says, after the actor's name, what each action did.
var sentences = map[string]func(c sentenceCtx) []sentencePart{
	"setup":            func(sentenceCtx) []sentencePart { return textParts("set up Invend") },
	"session.sign_in":  func(sentenceCtx) []sentencePart { return textParts("signed in") },
	"session.sign_out": func(sentenceCtx) []sentencePart { return textParts("signed out") },
	"session.end": func(c sentenceCtx) []sentencePart {
		return []sentencePart{{Text: " ended "}, {Text: "session #" + idText(c), Mono: true}}
	},
	"session.end_others": func(c sentenceCtx) []sentencePart {
		if c.you() {
			return textParts("ended your other sessions")
		}
		return textParts("ended their other sessions")
	},
	"token.create": func(c sentenceCtx) []sentencePart {
		return append(textParts("created API token "), tokenObject(c))
	},
	"token.revoke": func(c sentenceCtx) []sentencePart {
		if c.subject() {
			return append(textParts("revoked your API token "), tokenObject(c))
		}
		out := append(textParts("revoked API token "), tokenObject(c))
		if len(c.entry.Subjects) > 0 {
			owner := c.entry.Subjects[0].UserID
			out = append(out, sentencePart{Text: " of user "}, userObject(c, owner))
		}
		return out
	},
	"user.add":        userSentence("added"),
	"user.rename":     userSentence("renamed"),
	"user.deactivate": userSentence("deactivated"),
	"user.reactivate": userSentence("reactivated"),
	"user.new_key": func(c sentenceCtx) []sentencePart {
		switch {
		case c.aboutYou() && c.you():
			return textParts("issued yourself a new key")
		case c.aboutYou():
			return textParts("issued you a new key")
		}
		return []sentencePart{{Text: " issued user "}, userObject(c, c.entry.ResourceID), {Text: " a new key"}}
	},
	"user.replace_key": func(c sentenceCtx) []sentencePart {
		if c.you() {
			return textParts("replaced your own key")
		}
		return textParts("replaced their own key")
	},
	"user.reset_key": func(c sentenceCtx) []sentencePart {
		if c.aboutYou() {
			return textParts("reset your key on the command line")
		}
		return []sentencePart{
			{Text: " reset the key of user "}, userObject(c, c.entry.ResourceID), {Text: " on the command line"},
		}
	},
	"item.create":       itemSentence("created item "),
	"item.edit":         itemSentence("edited item "),
	"item.archive":      itemSentence("archived item "),
	"item.unarchive":    itemSentence("unarchived item "),
	"item.set_image":    itemSentence("set the image of item "),
	"item.remove_image": itemSentence("removed the image of item "),
	"purchase.create": func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: " created purchase "},
			{Text: purchaseNumber(c.entry.ResourceID), Href: purchasePath(c.entry.ResourceID), Mono: true},
		}
	},
	"purchase.edit": func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: " edited purchase "},
			{Text: purchaseNumber(c.entry.ResourceID), Href: purchasePath(c.entry.ResourceID), Mono: true},
		}
	},
	"purchase.void": func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: " voided purchase "},
			{Text: purchaseNumber(c.entry.ResourceID), Href: purchasePath(c.entry.ResourceID), Mono: true},
		}
	},
	"purchase.restore": func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: " restored purchase "},
			{Text: purchaseNumber(c.entry.ResourceID), Href: purchasePath(c.entry.ResourceID), Mono: true},
		}
	},
	"sale.create": func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: " created sale "},
			{Text: saleNumber(c.entry.ResourceID), Href: salePath(c.entry.ResourceID), Mono: true},
		}
	},
	"sale.edit": func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: " edited sale "},
			{Text: saleNumber(c.entry.ResourceID), Href: salePath(c.entry.ResourceID), Mono: true},
		}
	},
	"sale.void": func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: " voided sale "},
			{Text: saleNumber(c.entry.ResourceID), Href: salePath(c.entry.ResourceID), Mono: true},
		}
	},
	"sale.restore": func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: " restored sale "},
			{Text: saleNumber(c.entry.ResourceID), Href: salePath(c.entry.ResourceID), Mono: true},
		}
	},
	"waste.create":      wasteSentence(" created waste "),
	"waste.edit":        wasteSentence(" edited waste "),
	"waste.void":        wasteSentence(" voided waste "),
	"waste.restore":     wasteSentence(" restored waste "),
	"stocktake.create":  stocktakeSentence(" created stocktake "),
	"stocktake.edit":    stocktakeSentence(" edited stocktake "),
	"stocktake.void":    stocktakeSentence(" voided stocktake "),
	"stocktake.restore": stocktakeSentence(" restored stocktake "),
	"refund.create":     refundSentence(" created refund "),
	"refund.edit":       refundSentence(" edited refund "),
	"refund.void":       refundSentence(" voided refund "),
	"return.create":     returnSentence(" created return "),
	"return.edit":       returnSentence(" edited return "),
	"return.void":       returnSentence(" voided return "),
	"currency.update": func(sentenceCtx) []sentencePart {
		return []sentencePart{{Text: " changed the "}, {Text: "currency", Href: "/currency"}}
	},
}

// sentenceFor is the action's sentence after the actor's name; ok is false
// when the action is unknown and the fallback is used.
func sentenceFor(c sentenceCtx) (parts []sentencePart, ok bool) {
	build, ok := sentences[c.entry.Action]
	if !ok {
		return []sentencePart{
			{Text: " " + c.entry.Action + " on " + c.entry.Resource + " "},
			{Text: "#" + idText(c), Mono: true},
		}, false
	}
	return build(c), true
}

// textParts is a sentence of plain text, led by the space after the actor.
func textParts(text string) []sentencePart { return []sentencePart{{Text: " " + text}} }

func idText(c sentenceCtx) string { return strconv.FormatInt(c.entry.ResourceID, 10) }

func userSentence(verb string) func(c sentenceCtx) []sentencePart {
	return func(c sentenceCtx) []sentencePart {
		if c.aboutYou() {
			return textParts(verb + " your account")
		}
		return []sentencePart{{Text: " " + verb + " user "}, userObject(c, c.entry.ResourceID)}
	}
}

// saleRefundedEffect is the effect an action on a refund records on the sale
// it refunds.
const saleRefundedEffect = "sale.refunded"

// refundSentence is the sentence of an action on a refund: text, then the
// refund's number, linked to its page. The page is under the refund's sale,
// which the action's own effect on that sale names, so the link costs no
// further read. An action whose effects do not name it links nowhere.
func refundSentence(text string) func(c sentenceCtx) []sentencePart {
	return func(c sentenceCtx) []sentencePart {
		number := sentencePart{Text: refundNumber(c.entry.ResourceID), Mono: true}
		for _, ef := range c.entry.Effects {
			if ef.Name == saleRefundedEffect && ef.Resource == "sales" {
				number.Href = refundPath(ef.ResourceID, c.entry.ResourceID)
				break
			}
		}
		return []sentencePart{{Text: text}, number}
	}
}

// purchaseReturnedEffect is the effect an action on a purchase return records
// on the purchase it sends goods back from.
const purchaseReturnedEffect = "purchase.returned"

// returnSentence is the sentence of an action on a purchase return: text,
// then the return's number, linked to its page. The page is under the return's
// purchase, which the action's own effect on that purchase names, so the link
// costs no further read. An action whose effects do not name it links nowhere.
func returnSentence(text string) func(c sentenceCtx) []sentencePart {
	return func(c sentenceCtx) []sentencePart {
		number := sentencePart{Text: returnNumber(c.entry.ResourceID), Mono: true}
		for _, ef := range c.entry.Effects {
			if ef.Name == purchaseReturnedEffect && ef.Resource == "purchases" {
				number.Href = purchaseReturnPath(ef.ResourceID, c.entry.ResourceID)
				break
			}
		}
		return []sentencePart{{Text: text}, number}
	}
}

// returnNumber is how a purchase return is named: its ID padded to four
// digits, as a purchase's number is.
func returnNumber(id int64) string { return fmt.Sprintf("#%04d", id) }

// saleNumber is how a sale is named: its ID padded to four digits, as a
// purchase's number is.
func saleNumber(id int64) string { return fmt.Sprintf("#%04d", id) }

// salePath is the receipt of sale id.
func salePath(id int64) string { return "/sales/" + strconv.FormatInt(id, 10) }

func itemSentence(verb string) func(c sentenceCtx) []sentencePart {
	return func(c sentenceCtx) []sentencePart {
		id := c.entry.ResourceID
		name, ok := c.data.ItemNames[id]
		if !ok {
			return []sentencePart{{Text: " " + verb}, {Text: "#" + idText(c), Href: itemHref(id), Mono: true}}
		}
		return []sentencePart{{Text: " " + verb}, {Text: name, Href: itemHref(id), Truncate: true}}
	}
}

func itemHref(id int64) string { return "/items/" + strconv.FormatInt(id, 10) }

// userObject names a user in a sentence: linked for root, plain otherwise.
func userObject(c sentenceCtx, id int64) sentencePart {
	n := userName(c.data, id, c.data.Root)
	return sentencePart{Text: n.Name, Href: n.Href, Truncate: true}
}

// tokenObject names the token an action acted on by its current label, or
// by its ID once it has been pruned.
func tokenObject(c sentenceCtx) sentencePart {
	id := c.entry.ResourceID
	ref, ok := c.data.Tokens[id]
	if !ok {
		return sentencePart{Text: "#" + idText(c), Mono: true}
	}
	return sentencePart{Text: ref.Label, Href: tokenHref(c, ref.UserID), Truncate: true}
}

// itemHistoryRows builds an item's history page from its versions, newest
// first. olderOfLast is the version before the last one given, from the next
// page, or nil when there is none. The rows carry no address, session or
// token.
func itemHistoryRows(
	versions []catalog.ItemVersion, olderOfLast *catalog.ItemVersion, itemID int64, money prices, data feedData,
) []feedRow {
	rows := []feedRow{}
	for i, v := range versions {
		var prev *catalog.Item
		switch {
		case i+1 < len(versions):
			prev = &versions[i+1].Item
		case olderOfLast != nil:
			prev = &olderOfLast.Item
		}
		if prev != nil && prev.Version != v.Item.Version-1 {
			prev = nil
		}
		rows = append(rows, versionRow(v, prev, itemID, money, data))
	}
	return rows
}

func versionRow(v catalog.ItemVersion, prev *catalog.Item, itemID int64, money prices, data feedData) feedRow {
	n := v.Item.Version
	tag := "v" + strconv.FormatInt(n, 10)
	row := feedRow{
		Key:         tag,
		At:          v.Item.UpdatedAt,
		Kind:        feedKindVersion,
		ViewHref:    itemVersionHref(itemID, n),
		VersionTile: &versionTile{Version: n, Anchor: tag, Href: itemVersionHref(itemID, n), Tone: toneEdit},
		Effects:     []effectGroup{},
	}
	if v.Action != nil {
		row.At = v.Action.At
		row.Actor = userName(data, v.Action.UserID, data.Root)
		row.Via = viaLabel(v.Action.Via)
		row.ShowVia = v.Action.Via != ""
	} else {
		row.Unrecorded = true
		row.VersionTile.Tone = toneNone
	}
	var sentence string
	switch {
	case n <= 1:
		row.Created = true
		row.VersionTile.Tone = toneCreated
		row.Values = cloneItem(v.Item)
		sentence = "created this item"
		if row.Unrecorded {
			sentence = "This item was created"
		}
	case prev == nil:
		row.NoEarlier = true
		row.VersionTile.Tone = toneNone
		row.Values = cloneItem(v.Item)
		sentence = "made this version; earlier versions weren't recorded"
		if row.Unrecorded {
			sentence = "Earlier versions weren't recorded"
		}
	default:
		row.Changes = itemChanges(prev, &v.Item, money)
		row.ChangesFrom = n - 1
		row.Hint = versionHint(row.Changes)
		sentence = versionSentence(row.Changes, prev, &v.Item, row.Unrecorded)
	}
	if row.Values != nil {
		row.ValuesPrice = priceText(money, row.Values.SellingPrice)
	}
	row.Verb = []sentencePart{{Text: sentence}}
	if !row.Unrecorded {
		row.Verb = textParts(sentence)
	}
	row.Plain = tag + ": " + plainSentence(row)
	return row
}

// fieldWords is how a sentence names each field a version changed.
var fieldWords = map[string]string{
	"Name": "name", "SKU": "SKU", "Category": "category", "Unit": "unit", "Selling price": "price",
	"Low-stock threshold": "low-stock threshold",
	"Description":         "description", "Tags": "tags", "Image": "image", "Status": "status",
}

// versionSentence says what a version changed, after its maker's name, or
// on its own when nobody was recorded.
func versionSentence(changes []fieldChange, prev, cur *catalog.Item, unrecorded bool) string {
	if len(changes) == 0 {
		if unrecorded {
			return "Nothing was changed"
		}
		return "saved this item unchanged"
	}
	fields := make([]string, 0, len(changes))
	for _, ch := range changes {
		w, ok := fieldWords[ch.Label]
		if !ok {
			w = strings.ToLower(ch.Label)
		}
		fields = append(fields, w)
	}
	if unrecorded {
		s := andList(fields)
		verb := " were changed"
		if len(fields) == 1 {
			verb = " was changed"
		}
		r, size := utf8.DecodeRuneInString(s)
		return strings.ToUpper(string(r)) + s[size:] + verb
	}
	switch {
	case len(changes) == 1 && changes[0].Label == "Status":
		if cur.IsArchived() {
			return "archived this item"
		}
		return "unarchived this item"
	case len(changes) == 1 && changes[0].Label == "Image":
		switch {
		case cur.ImageID == nil:
			return "removed the image"
		case prev.ImageID == nil:
			return "added an image"
		}
		return "replaced the image"
	case len(changes) > 3:
		return "changed " + strconv.Itoa(len(changes)) + " fields"
	}
	return "changed " + andList(fields)
}

func andList(items []string) string {
	if len(items) == 1 {
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// shortHintValue is the longest value, in characters, a version hint shows.
const shortHintValue = 20

// versionHint is a version row's few words: the fields when there are many,
// else each short value old to new, an absent one as "(empty)".
func versionHint(changes []fieldChange) string {
	if len(changes) > 3 {
		return strings.Join(changeLabels(changes), ", ")
	}
	parts := []string{}
	for _, ch := range changes {
		if ch.Kind != changeInline || ch.Label == "Status" {
			continue
		}
		if max(utf8.RuneCountInString(ch.Old), utf8.RuneCountInString(ch.New)) > shortHintValue {
			continue
		}
		parts = append(parts, ch.Label+" "+orEmpty(ch.Old)+" → "+orEmpty(ch.New))
	}
	return strings.Join(parts, " · ")
}

// orEmpty is v, or the words shown for no value.
func orEmpty(v string) string {
	if v == "" {
		return "(empty)"
	}
	return v
}

// cloneItem copies it so a row never shares the caller's slices or values.
func cloneItem(it catalog.Item) *catalog.Item {
	out := it
	out.Tags = slices.Clone(it.Tags)
	if out.Tags == nil {
		out.Tags = []string{}
	}
	if it.SellingPrice != nil {
		p := *it.SellingPrice
		out.SellingPrice = &p
	}
	if it.LowStockThreshold != nil {
		n := *it.LowStockThreshold
		out.LowStockThreshold = &n
	}
	if it.ImageID != nil {
		id := *it.ImageID
		out.ImageID = &id
	}
	return &out
}

// sinceText says how long ago t was, from now: minutes, hours or days.
func sinceText(now, t time.Time) string {
	d := max(now.Sub(t), 0)
	switch {
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " min ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + " h ago"
	}
	return counted(int(d/(24*time.Hour)), "day", "days") + " ago"
}

// wasteSentence is the sentence of an action on a waste: the verb, then the
// waste's number, linked to its page.
func wasteSentence(verb string) func(sentenceCtx) []sentencePart {
	return func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: verb},
			{Text: wasteNumber(c.entry.ResourceID), Href: wastePath(c.entry.ResourceID), Mono: true},
		}
	}
}

// stocktakeSentence is the sentence of an action on a stocktake: the verb,
// then the stocktake's number, linked to its page.
func stocktakeSentence(verb string) func(sentenceCtx) []sentencePart {
	return func(c sentenceCtx) []sentencePart {
		return []sentencePart{
			{Text: verb},
			{
				Text: fmt.Sprintf("#%04d", c.entry.ResourceID),
				Href: "/stocktakes/" + strconv.FormatInt(c.entry.ResourceID, 10), Mono: true,
			},
		}
	}
}
