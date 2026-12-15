package web

import (
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
)

const (
	feedRoot  int64 = 1
	feedMona  int64 = 3
	feedSam   int64 = 5
	feedItem  int64 = 42
	feedToken int64 = 9
)

var feedAt = time.Date(2026, 11, 17, 14, 2, 0, 0, time.UTC)

// feedLookups is the loaded data the feed tests share; root sets the viewer's
// role.
func feedLookups(root bool) feedData {
	return feedData{
		Root:      root,
		UserNames: map[int64]string{feedRoot: "root", feedMona: "mona", feedSam: "sam"},
		ItemNames: map[int64]string{feedItem: "Claw hammer"},
		Tokens:    map[int64]auth.TokenRef{feedToken: {Label: "Stock-count scanner", UserID: feedMona}},
		ItemPairs: map[catalog.VersionRef][2]*catalog.Item{},
		UserPairs: map[auth.VersionRef][2]*auth.User{},
		CurrencyPairs: map[int64][2]*catalog.CurrencySetting{
			1: {nil, {Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$", Version: 1}},
		},
	}
}

// bySession is an action user took in session 77 from an address.
func bySession(user int64, action, resource string, resourceID int64) audit.Entry {
	return audit.Entry{
		ID: 100, At: feedAt, UserID: user, Via: audit.ViaSession, SessionID: ptr(77), Address: "203.0.113.7",
		Action: action, Resource: resource, ResourceID: resourceID,
		Effects: []audit.Effect{}, EffectCounts: map[string]int{}, Subjects: []audit.Subject{},
	}
}

// byToken is an action user took with token tokenID from an address.
func byToken(user, tokenID int64, label, action, resource string, resourceID int64) audit.Entry {
	e := bySession(user, action, resource, resourceID)
	e.Via, e.SessionID, e.TokenID, e.TokenLabel = audit.ViaToken, nil, ptr(tokenID), label
	return e
}

func about(e audit.Entry, user int64, note string) audit.Entry {
	e.Subjects = append(e.Subjects, audit.Subject{UserID: user, Note: note})
	return e
}

func withVersion(e audit.Entry, v int64) audit.Entry {
	e.Version = ptr(v)
	return e
}

func onlyRow(t *testing.T, rows []feedRow) feedRow {
	t.Helper()
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	return rows[0]
}

func TestEveryActionHasASentence(t *testing.T) {
	t.Parallel()
	viewers := []struct {
		name string
		ctx  func(e audit.Entry) sentenceCtx
	}{
		{name: "root on the audit page", ctx: func(e audit.Entry) sentenceCtx {
			return sentenceCtx{entry: e, page: feedAuditPage, data: feedLookups(true)}
		}},
		{name: "the actor on their account", ctx: func(e audit.Entry) sentenceCtx {
			return sentenceCtx{entry: e, page: feedAccountPage, viewer: feedRoot, data: feedLookups(true)}
		}},
		{name: "the subject on their account", ctx: func(e audit.Entry) sentenceCtx {
			return sentenceCtx{entry: about(e, feedMona, "note"), page: feedAccountPage, viewer: feedMona,
				data: feedLookups(false)}
		}},
	}
	names := audit.ActionNames()
	if len(sentences) != len(names) {
		t.Errorf("sentence table has %d actions, audit has %d", len(sentences), len(names))
	}
	for _, action := range names {
		for _, v := range viewers {
			t.Run(action+" for "+v.name, func(t *testing.T) {
				parts, ok := sentenceFor(v.ctx(bySession(feedRoot, action, "users", feedMona)))
				if !ok || len(parts) == 0 {
					t.Fatalf("sentenceFor(%q) = %+v, %v; want a sentence of its own", action, parts, ok)
				}
			})
		}
	}
	t.Run("an unknown action falls back to its name and resource", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{bySession(feedMona, "item.frob", "items", 5)}, feedLookups(true)))
		if want := "mona item.frob on items #5"; row.Plain != want {
			t.Errorf("Plain = %q, want %q", row.Plain, want)
		}
	})
}

func TestFeedSentencesPerViewer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		rows func() []feedRow
		want string
	}{
		{name: "root sees the actor's name on the audit page", want: "mona edited item Claw hammer",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "item.edit", "items", feedItem)}, feedLookups(true))
			}},
		{name: "a purchase is named by its number", want: "mona created purchase #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "purchase.create", "purchases", 7)}, feedLookups(true))
			}},
		{name: "an edited purchase is named by its number", want: "mona edited purchase #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "purchase.edit", "purchases", 7)}, feedLookups(true))
			}},
		{name: "a voided purchase is named by its number", want: "mona voided purchase #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "purchase.void", "purchases", 7)}, feedLookups(true))
			}},
		{name: "a restored purchase is named by its number", want: "mona restored purchase #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "purchase.restore", "purchases", 7)}, feedLookups(true))
			}},
		{name: "a sale is named by its number", want: "mona created sale #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "sale.create", "sales", 7)}, feedLookups(true))
			}},
		{name: "an edited sale is named by its number", want: "mona edited sale #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "sale.edit", "sales", 7)}, feedLookups(true))
			}},
		{name: "a voided sale is named by its number", want: "mona voided sale #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "sale.void", "sales", 7)}, feedLookups(true))
			}},
		{name: "a restored sale is named by its number", want: "mona restored sale #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "sale.restore", "sales", 7)}, feedLookups(true))
			}},
		{name: "a created waste is named by its number", want: "mona created waste #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "waste.create", "waste", 7)}, feedLookups(true))
			}},
		{name: "an edited waste is named by its number", want: "mona edited waste #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "waste.edit", "waste", 7)}, feedLookups(true))
			}},
		{name: "a voided waste is named by its number", want: "mona voided waste #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "waste.void", "waste", 7)}, feedLookups(true))
			}},
		{name: "a restored waste is named by its number", want: "mona restored waste #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "waste.restore", "waste", 7)}, feedLookups(true))
			}},
		{name: "a created stocktake is named by its number", want: "mona created stocktake #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "stocktake.create", "stocktakes", 7)}, feedLookups(true))
			}},
		{name: "an edited stocktake is named by its number", want: "mona edited stocktake #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "stocktake.edit", "stocktakes", 7)}, feedLookups(true))
			}},
		{name: "a voided stocktake is named by its number", want: "mona voided stocktake #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "stocktake.void", "stocktakes", 7)}, feedLookups(true))
			}},
		{name: "a restored stocktake is named by its number", want: "mona restored stocktake #0007",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "stocktake.restore", "stocktakes", 7)}, feedLookups(true))
			}},
		{name: "a created refund is named by its number", want: "mona created refund #0003",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "refund.create", "refunds", 3)}, feedLookups(true))
			}},
		{name: "an edited refund is named by its number", want: "mona edited refund #0003",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "refund.edit", "refunds", 3)}, feedLookups(true))
			}},
		{name: "a voided refund is named by its number", want: "mona voided refund #0003",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "refund.void", "refunds", 3)}, feedLookups(true))
			}},
		{name: "a created return is named by its number", want: "mona created return #0003",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "return.create", "returns", 3)}, feedLookups(true))
			}},
		{name: "an edited return is named by its number", want: "mona edited return #0003",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "return.edit", "returns", 3)}, feedLookups(true))
			}},
		{name: "a voided return is named by its number", want: "mona voided return #0003",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "return.void", "returns", 3)}, feedLookups(true))
			}},
		{name: "the actor sees their own refund on their account", want: "You created refund #0003",
			rows: func() []feedRow {
				return accountRows([]audit.Entry{bySession(feedMona, "refund.create", "refunds", 3)}, feedMona,
					feedLookups(false))
			}},
		{name: "the actor sees You on their account", want: "You edited item Claw hammer",
			rows: func() []feedRow {
				return accountRows([]audit.Entry{bySession(feedMona, "item.edit", "items", feedItem)}, feedMona,
					feedLookups(false))
			}},
		{name: "a renamed user sees their account renamed", want: "root renamed your account",
			rows: func() []feedRow {
				e := about(bySession(feedRoot, "user.rename", "users", feedMona), feedMona, auth.NoteUserRenamed)
				return accountRows([]audit.Entry{e}, feedMona, feedLookups(false))
			}},
		{name: "a user given a new key is told so", want: "root issued you a new key",
			rows: func() []feedRow {
				e := about(bySession(feedRoot, "user.new_key", "users", feedMona), feedMona, auth.NoteKeyIssued)
				return accountRows([]audit.Entry{e}, feedMona, feedLookups(false))
			}},
		{name: "a token's owner sees their token revoked", want: "root revoked your API token Stock-count scanner",
			rows: func() []feedRow {
				e := about(bySession(feedRoot, "token.revoke", "tokens", feedToken), feedMona, auth.NoteTokenRevoked)
				return accountRows([]audit.Entry{e}, feedMona, feedLookups(false))
			}},
		{name: "root sees whose token was revoked", want: "root revoked API token Stock-count scanner of user mona",
			rows: func() []feedRow {
				e := about(bySession(feedRoot, "token.revoke", "tokens", feedToken), feedMona, auth.NoteTokenRevoked)
				return auditRows([]audit.Entry{e}, feedLookups(true))
			}},
		{name: "root sees a key reset on the command line", want: "root reset the key of user sam on the command line",
			rows: func() []feedRow {
				e := bySession(feedRoot, "user.reset_key", "users", feedSam)
				e.Via, e.SessionID, e.Address = audit.ViaCLI, nil, ""
				return auditRows([]audit.Entry{e}, feedLookups(true))
			}},
		{name: "the actor replaced their own key", want: "You replaced your own key",
			rows: func() []feedRow {
				return accountRows([]audit.Entry{bySession(feedMona, "user.replace_key", "users", feedMona)}, feedMona,
					feedLookups(false))
			}},
		{name: "root sees another user replace their key", want: "mona replaced their own key",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedMona, "user.replace_key", "users", feedMona)},
					feedLookups(true))
			}},
		{name: "the actor ended their other sessions", want: "You ended your other sessions",
			rows: func() []feedRow {
				return accountRows([]audit.Entry{bySession(feedMona, "session.end_others", "sessions", 77)}, feedMona,
					feedLookups(false))
			}},
		{name: "root sees the currency changed", want: "root changed the currency",
			rows: func() []feedRow {
				return auditRows([]audit.Entry{bySession(feedRoot, "currency.update", "currency", 1)}, feedLookups(true))
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := onlyRow(t, tt.rows()).Plain; got != tt.want {
				t.Errorf("Plain = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAccountRowsHideHowAnotherUserActed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		entry audit.Entry
	}{
		{name: "through a session", entry: bySession(feedRoot, "user.deactivate", "users", feedMona)},
		{name: "through a token", entry: byToken(feedRoot, 12, "root's script", "user.deactivate", "users", feedMona)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := about(tt.entry, feedMona, auth.NoteUserDeactivated)
			row := onlyRow(t, accountRows([]audit.Entry{e}, feedMona, feedLookups(false)))
			if row.How != nil {
				t.Errorf("How = %+v, want none", row.How)
			}
			if row.TokenLabel != (feedName{}) {
				t.Errorf("TokenLabel = %+v, want none", row.TokenLabel)
			}
			if !row.ShowVia || row.Via == "" {
				t.Errorf("Via = %q, ShowVia = %v; how it was done is still shown", row.Via, row.ShowVia)
			}
			if row.Actor != (feedName{Name: "root"}) {
				t.Errorf("Actor = %+v, want root's name as plain text", row.Actor)
			}
			if row.Note != auth.NoteUserDeactivated {
				t.Errorf("Note = %q, want %q", row.Note, auth.NoteUserDeactivated)
			}
		})
	}
	t.Run("an action neither by nor about the viewer is left out", func(t *testing.T) {
		e := about(bySession(feedRoot, "user.rename", "users", feedSam), feedSam, auth.NoteUserRenamed)
		if rows := accountRows([]audit.Entry{e}, feedMona, feedLookups(false)); len(rows) != 0 {
			t.Errorf("got %d rows, want none", len(rows))
		}
	})
}

func TestAuditLinksNamesTokensAndResources(t *testing.T) {
	t.Parallel()
	data := feedLookups(true)
	edit := withVersion(byToken(feedMona, feedToken, "Stock-count scanner", "item.edit", "items", feedItem), 14)
	row := onlyRow(t, auditRows([]audit.Entry{edit}, data))
	checks := []struct {
		name      string
		got, want any
	}{
		{name: "the actor links to their audit", got: row.Actor, want: feedName{Name: "mona", Href: "/audit?user=3"}},
		{name: "the token links to its owner's tokens", got: row.TokenLabel,
			want: feedName{Name: "Stock-count scanner", Href: "/users/3/tokens"}},
		{name: "the resource links to its audit", got: row.Ref.Href, want: "/audit?resource=items&resource_id=42"},
		{name: "the resource is named", got: row.Ref.Text, want: "items #42"},
		{name: "the version links to its page", got: row.Ref.VersionHref, want: "/items/42/history/14"},
		{name: "the item links to its page", got: row.Verb[len(row.Verb)-1],
			want: sentencePart{Text: "Claw hammer", Href: "/items/42", Truncate: true}},
		{name: "how links the token too", got: row.How.Token.Href, want: "/users/3/tokens"},
	}
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			if !reflect.DeepEqual(c.got, c.want) {
				t.Errorf("got %+v, want %+v", c.got, c.want)
			}
		})
	}
	t.Run("a purchase's line shows its padded number and links by its plain id", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{withVersion(bySession(feedMona, "purchase.create", "purchases", 51), 1)}, data))
		if got, want := row.Ref.Text, "purchases #0051"; got != want {
			t.Errorf("Ref.Text = %q, want %q", got, want)
		}
		if got, want := row.Ref.Href, "/audit?resource=purchases&resource_id=51"; got != want {
			t.Errorf("Ref.Href = %q, want %q", got, want)
		}
	})
	t.Run("a sale's line shows its padded number and links by its plain id", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{withVersion(bySession(feedMona, "sale.create", "sales", 51), 1)}, data))
		if got, want := row.Ref.Text, "sales #0051"; got != want {
			t.Errorf("Ref.Text = %q, want %q", got, want)
		}
		if got, want := row.Ref.Href, "/audit?resource=sales&resource_id=51"; got != want {
			t.Errorf("Ref.Href = %q, want %q", got, want)
		}
	})
	t.Run("a user named in the sentence links to their audit", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{bySession(feedRoot, "user.add", "users", feedSam)}, data))
		want := sentencePart{Text: "sam", Href: "/audit?user=5", Truncate: true}
		if got := row.Verb[len(row.Verb)-1]; got != want {
			t.Errorf("object = %+v, want %+v", got, want)
		}
	})
	t.Run("the currency links to its page", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{bySession(feedRoot, "currency.update", "currency", 1)}, data))
		if got := row.Verb[len(row.Verb)-1].Href; got != "/currency" {
			t.Errorf("currency href = %q, want /currency", got)
		}
	})
	t.Run("a purchase links to its receipt", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{bySession(feedMona, "purchase.create", "purchases", 7)}, data))
		want := sentencePart{Text: "#0007", Href: "/purchases/7", Mono: true}
		if got := row.Verb[len(row.Verb)-1]; got != want {
			t.Errorf("object = %+v, want %+v", got, want)
		}
	})
	t.Run("a refund links to its page under the sale its effect names", func(t *testing.T) {
		e := bySession(feedMona, "refund.create", "refunds", 3)
		e.Effects = []audit.Effect{{ID: 1, Name: "sale.refunded", Resource: "sales", ResourceID: 7, Version: ptr(int64(2))}}
		row := onlyRow(t, auditRows([]audit.Entry{e}, data))
		want := sentencePart{Text: "#0003", Href: "/sales/7/refunds/3", Mono: true}
		if got := row.Verb[len(row.Verb)-1]; got != want {
			t.Errorf("object = %+v, want %+v", got, want)
		}
	})
	t.Run("a refund whose effects name no sale links nowhere", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{bySession(feedMona, "refund.void", "refunds", 3)}, data))
		want := sentencePart{Text: "#0003", Mono: true}
		if got := row.Verb[len(row.Verb)-1]; got != want {
			t.Errorf("object = %+v, want %+v", got, want)
		}
	})
	t.Run("a return links to its page under the purchase its effect names", func(t *testing.T) {
		e := bySession(feedMona, "return.create", "returns", 3)
		e.Effects = []audit.Effect{{ID: 1, Name: "purchase.returned", Resource: "purchases", ResourceID: 7, Version: ptr(int64(2))}}
		row := onlyRow(t, auditRows([]audit.Entry{e}, data))
		want := sentencePart{Text: "#0003", Href: "/purchases/7/returns/3", Mono: true}
		if got := row.Verb[len(row.Verb)-1]; got != want {
			t.Errorf("object = %+v, want %+v", got, want)
		}
	})
	t.Run("a return whose effects name no purchase links nowhere", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{bySession(feedMona, "return.void", "returns", 3)}, data))
		want := sentencePart{Text: "#0003", Mono: true}
		if got := row.Verb[len(row.Verb)-1]; got != want {
			t.Errorf("object = %+v, want %+v", got, want)
		}
	})
	t.Run("a sale links to its receipt", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{bySession(feedMona, "sale.create", "sales", 7)}, data))
		want := sentencePart{Text: "#0007", Href: "/sales/7", Mono: true}
		if got := row.Verb[len(row.Verb)-1]; got != want {
			t.Errorf("object = %+v, want %+v", got, want)
		}
	})
	t.Run("the actor's own token links to their account", func(t *testing.T) {
		row := onlyRow(t, accountRows([]audit.Entry{edit}, feedMona, feedLookups(false)))
		if want := (feedName{Name: "Stock-count scanner", Href: "/account#table-tokens"}); row.TokenLabel != want {
			t.Errorf("TokenLabel = %+v, want %+v", row.TokenLabel, want)
		}
	})
	t.Run("another user's name is plain for a user who is not root", func(t *testing.T) {
		e := about(bySession(feedRoot, "user.rename", "users", feedMona), feedMona, auth.NoteUserRenamed)
		row := onlyRow(t, accountRows([]audit.Entry{e}, feedMona, feedLookups(false)))
		if row.Actor.Href != "" {
			t.Errorf("Actor = %+v, want plain text", row.Actor)
		}
	})
}

// A purchase's row carries the purchases icon in its tile, not the setup one.
func TestPurchaseRowTileHasThePurchasesIcon(t *testing.T) {
	t.Parallel()
	rows := auditRows([]audit.Entry{bySession(feedMona, "purchase.create", "purchases", 7)}, feedLookups(true))
	if got := rows[0].Kind; got != "purchases" {
		t.Fatalf("Kind = %q, want purchases", got)
	}
	body := renderPage(t, auditPage{viewer: viewer{Username: "root", IsRoot: true}, Feed: feedList{Rows: rows}}).Body.String()
	var icon strings.Builder
	if err := sitePages.pages["audit"].ExecuteTemplate(&icon, "icon", "purchases"); err != nil {
		t.Fatal(err)
	}
	tile := `bg-success/10 text-success" aria-hidden="true"><span class="block size-5 [&_svg]:stroke-[1.5]">` + icon.String()
	if !strings.Contains(body, tile) {
		t.Errorf("the purchase row's tile is not the purchases icon in the success tint")
	}
}

// The purchases icon is an inbox tray with an arrow down into it, not the
// shopping bag that stands for sales.
func TestPurchasesIconIsAnInboxArrow(t *testing.T) {
	t.Parallel()
	var icon strings.Builder
	if err := sitePages.pages["audit"].ExecuteTemplate(&icon, "icon", "purchases"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(icon.String(), "M12 3v8.25m0 0-3-3m3 3 3-3") || strings.Contains(icon.String(), "M15.75 10.5V6") {
		t.Errorf("the purchases icon is not the inbox arrow: %s", icon.String())
	}
}

func TestFeedGroupsEffectsByKind(t *testing.T) {
	t.Parallel()
	deactivate := about(bySession(feedRoot, "user.deactivate", "users", feedMona), feedMona, "note")
	for i := range int64(40) {
		deactivate.Effects = append(deactivate.Effects, audit.Effect{Name: "session.ended", Resource: "sessions",
			ResourceID: 120 + i})
		if i < 12 {
			deactivate.Effects = append(deactivate.Effects, audit.Effect{Name: "token.revoked", Resource: "tokens",
				ResourceID: 20 + i})
		}
	}
	deactivate.Effects = append(deactivate.Effects, audit.Effect{Name: "cache.flushed", Resource: "x", ResourceID: 501})
	deactivate.EffectCounts = map[string]int{"session.ended": 40, "token.revoked": 12, "cache.flushed": 1}
	setup := bySession(feedRoot, "setup", "users", feedRoot)
	setup.Effects = []audit.Effect{{Name: "currency.set", Resource: "currency", ResourceID: 1}}
	setup.EffectCounts = map[string]int{"currency.set": 1}

	tests := []struct {
		name     string
		entry    audit.Entry
		labels   []string
		counts   []int
		hint     string
		firstIDs []int64
	}{
		{name: "sessions, tokens and an unknown effect", entry: deactivate,
			labels: []string{"Sessions ended", "Tokens revoked", "Effect"}, counts: []int{40, 12, 1},
			hint: "40 sessions ended, 12 tokens revoked, 1 more", firstIDs: []int64{120, 121, 122}},
		{name: "the currency a setup set", entry: setup,
			labels: []string{"Currency set to"}, counts: []int{1}, hint: "Currency set", firstIDs: []int64{1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row := onlyRow(t, auditRows([]audit.Entry{tt.entry}, feedLookups(true)))
			var gotLabels []string
			var gotCounts []int
			for _, g := range row.Effects {
				gotLabels = append(gotLabels, g.Label)
				gotCounts = append(gotCounts, g.Count)
				if g.Count != len(g.IDs) {
					t.Errorf("%s Count = %d, holds %d IDs", g.Label, g.Count, len(g.IDs))
				}
			}
			if !reflect.DeepEqual(gotLabels, tt.labels) || !reflect.DeepEqual(gotCounts, tt.counts) {
				t.Errorf("effects = %v %v, want %v %v", gotLabels, gotCounts, tt.labels, tt.counts)
			}
			if got := row.Effects[0].IDs[:len(tt.firstIDs)]; !reflect.DeepEqual(got, tt.firstIDs) {
				t.Errorf("first IDs = %v, want %v", got, tt.firstIDs)
			}
			if row.Hint != tt.hint {
				t.Errorf("Hint = %q, want %q", row.Hint, tt.hint)
			}
		})
	}
	t.Run("a setup names the currency it set", func(t *testing.T) {
		g := onlyRow(t, auditRows([]audit.Entry{setup}, feedLookups(true))).Effects[0]
		if g.Value != "USD" || g.ValueHref != "/currency" {
			t.Errorf("currency effect = %+v, want USD linked to /currency", g)
		}
	})
	t.Run("an unknown effect keeps its name", func(t *testing.T) {
		g := onlyRow(t, auditRows([]audit.Entry{deactivate}, feedLookups(true))).Effects[2]
		if !g.Other || g.Name != "cache.flushed" {
			t.Errorf("unknown effect = %+v, want Other with its name", g)
		}
	})
	t.Run("revoked tokens link to their owner's tokens", func(t *testing.T) {
		g := onlyRow(t, auditRows([]audit.Entry{deactivate}, feedLookups(true))).Effects[1]
		if g.IDHref != "/users/3/tokens" {
			t.Errorf("IDHref = %q, want /users/3/tokens", g.IDHref)
		}
	})
}

func TestFeedNeverUsesTrustedHTML(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("feed.go")
	if err != nil {
		t.Fatalf("read feed.go: %v", err)
	}
	for _, banned := range []string{"template" + ".HTML", "html/" + "template"} {
		if strings.Contains(string(src), banned) {
			t.Errorf("feed.go uses %s; leave escaping to the template", banned)
		}
	}
}

func TestAuditRowsShowTheAddressOnlyToRoot(t *testing.T) {
	t.Parallel()
	entries := []audit.Entry{bySession(feedMona, "session.sign_in", "sessions", 77)}
	t.Run("root sees how and from where", func(t *testing.T) {
		row := onlyRow(t, auditRows(entries, feedLookups(true)))
		if row.How == nil || row.How.Address != "203.0.113.7" || row.How.SessionID != 77 {
			t.Errorf("How = %+v, want session 77 from 203.0.113.7", row.How)
		}
	})
	t.Run("any other viewer gets no row at all", func(t *testing.T) {
		if rows := auditRows(entries, feedLookups(false)); len(rows) != 0 {
			t.Errorf("got %d rows, want none", len(rows))
		}
	})
}

func TestAccountRowsShowTheAddressOnlyOnTheViewersOwnActions(t *testing.T) {
	t.Parallel()
	own := bySession(feedMona, "item.edit", "items", feedItem)
	other := about(bySession(feedRoot, "user.rename", "users", feedMona), feedMona, auth.NoteUserRenamed)
	rows := accountRows([]audit.Entry{own, other}, feedMona, feedLookups(false))
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	t.Run("the viewer's own action", func(t *testing.T) {
		if h := rows[0].How; h == nil || h.Address != "203.0.113.7" || h.SessionID != 77 {
			t.Errorf("How = %+v, want session 77 from 203.0.113.7", h)
		}
	})
	t.Run("another user's action on the viewer", func(t *testing.T) {
		if rows[1].How != nil {
			t.Errorf("How = %+v, want none", rows[1].How)
		}
	})
}

func TestPrunedTokenShowsItsIDNotALabel(t *testing.T) {
	t.Parallel()
	used := byToken(feedMona, 31, "Old scanner", "item.edit", "items", feedItem)
	tests := []struct {
		name string
		rows func() []feedRow
	}{
		{name: "on the audit page", rows: func() []feedRow { return auditRows([]audit.Entry{used}, feedLookups(true)) }},
		{name: "on the actor's account", rows: func() []feedRow {
			return accountRows([]audit.Entry{used}, feedMona, feedLookups(false))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row := onlyRow(t, tt.rows())
			if want := (feedName{Name: "API token #31"}); row.TokenLabel != want {
				t.Errorf("TokenLabel = %+v, want %+v", row.TokenLabel, want)
			}
			if row.How == nil || row.How.TokenID != 31 || row.How.Token != (feedName{}) {
				t.Errorf("How = %+v, want token 31 with no label or link", row.How)
			}
		})
	}
	t.Run("a pruned token acted on is named by its ID", func(t *testing.T) {
		row := onlyRow(t, auditRows([]audit.Entry{bySession(feedMona, "token.create", "tokens", 31)},
			feedLookups(true)))
		want := sentencePart{Text: "#31", Mono: true}
		if got := row.Verb[len(row.Verb)-1]; got != want {
			t.Errorf("object = %+v, want %+v", got, want)
		}
	})
}

func hammerVersion(v int64, name string, action *catalog.VersionAction) catalog.ItemVersion {
	return catalog.ItemVersion{
		Item: catalog.Item{
			ID: feedItem, SKU: "HAM-1", Name: name, Unit: "piece", Tags: []string{"tools"}, Version: v,
			UpdatedAt: feedAt.Add(time.Duration(v) * time.Minute),
		},
		Action: action,
	}
}

func monaEdit() *catalog.VersionAction {
	return &catalog.VersionAction{UserID: feedMona, Via: audit.ViaToken, Name: "item.edit", At: feedAt}
}

func TestItemHistoryRowsCarryNoAddressSessionOrToken(t *testing.T) {
	t.Parallel()
	versions := []catalog.ItemVersion{hammerVersion(2, "Claw hammer, forged", monaEdit()),
		hammerVersion(1, "Claw hammer", monaEdit())}
	for _, root := range []bool{true, false} {
		name := "a user who is not root"
		if root {
			name = "root"
		}
		t.Run(name, func(t *testing.T) {
			for _, row := range itemHistoryRows(versions, nil, feedItem, prices{}, feedLookups(root)) {
				if row.How != nil || row.TokenLabel != (feedName{}) {
					t.Errorf("row %s How = %+v, TokenLabel = %+v; want neither", row.Key, row.How, row.TokenLabel)
				}
				if !row.ShowVia || row.Via != "Token" {
					t.Errorf("row %s Via = %q, want Token shown", row.Key, row.Via)
				}
			}
		})
	}
}

func TestItemHistoryRowForAVersionWithNoActionSaysSo(t *testing.T) {
	t.Parallel()
	versions := []catalog.ItemVersion{hammerVersion(3, "Claw hammer, forged", nil),
		hammerVersion(2, "Claw hammer", monaEdit())}
	row := itemHistoryRows(versions, nil, feedItem, prices{}, feedLookups(false))[0]
	if !row.Unrecorded || row.Actor != (feedName{}) || row.ShowVia {
		t.Errorf("row = %+v, want unrecorded with no actor or via", row)
	}
	if want := "v3: Name was changed"; row.Plain != want {
		t.Errorf("Plain = %q, want %q", row.Plain, want)
	}
	if row.VersionTile == nil || row.VersionTile.Tone != toneNone {
		t.Errorf("VersionTile = %+v, want the quiet tone", row.VersionTile)
	}
}

func TestFirstRecordedVersionHasNothingToCompare(t *testing.T) {
	t.Parallel()
	t.Run("the first version is the item's creation", func(t *testing.T) {
		created := hammerVersion(1, "Claw hammer", &catalog.VersionAction{UserID: feedMona, Via: audit.ViaSession,
			Name: "item.create", At: feedAt})
		row := onlyRow(t, itemHistoryRows([]catalog.ItemVersion{created}, nil, feedItem, prices{}, feedLookups(false)))
		if !row.Created || row.Changes != nil || row.Values == nil || row.Values.Name != "Claw hammer" {
			t.Errorf("row = %+v, want created with its values and no changes", row)
		}
		if row.Plain != "v1: mona created this item" {
			t.Errorf("Plain = %q", row.Plain)
		}
	})
	t.Run("the oldest kept version says earlier ones were not recorded", func(t *testing.T) {
		oldest := hammerVersion(5, "Claw hammer", nil)
		row := onlyRow(t, itemHistoryRows([]catalog.ItemVersion{oldest}, nil, feedItem, prices{}, feedLookups(false)))
		if !row.NoEarlier || row.Changes != nil || row.ChangesFrom != 0 {
			t.Errorf("row = %+v, want no earlier version and no changes", row)
		}
		if row.Plain != "v5: Earlier versions weren't recorded" {
			t.Errorf("Plain = %q", row.Plain)
		}
	})
	t.Run("an audit row whose earlier version is not recorded says so", func(t *testing.T) {
		data := feedLookups(true)
		data.ItemPairs[catalog.VersionRef{ID: feedItem, Version: 5}] = [2]*catalog.Item{nil, {ID: feedItem}}
		e := withVersion(bySession(feedMona, "item.edit", "items", feedItem), 5)
		row := onlyRow(t, auditRows([]audit.Entry{e}, data))
		if !row.NoEarlier || row.Changes != nil {
			t.Errorf("row = %+v, want no earlier version and no changes", row)
		}
	})
	t.Run("an audit row compares its version with the one before", func(t *testing.T) {
		data := feedLookups(true)
		prev, cur := hammerVersion(4, "Claw hammer", nil).Item, hammerVersion(5, "Claw hammer, forged", nil).Item
		data.ItemPairs[catalog.VersionRef{ID: feedItem, Version: 5}] = [2]*catalog.Item{&prev, &cur}
		e := withVersion(bySession(feedMona, "item.edit", "items", feedItem), 5)
		row := onlyRow(t, auditRows([]audit.Entry{e}, data))
		if row.ChangesFrom != 4 || row.Hint != "Name" || len(row.Changes) != 1 {
			t.Errorf("row = %+v, want the name changed from v4", row)
		}
	})
}

func TestItemHistoryDiffsTheLastRowAgainstTheOlderVersion(t *testing.T) {
	t.Parallel()
	page := []catalog.ItemVersion{hammerVersion(5, "Hammer C", monaEdit()), hammerVersion(4, "Hammer B", monaEdit())}
	older := hammerVersion(3, "Hammer A", monaEdit())
	t.Run("with the older version from the next page", func(t *testing.T) {
		rows := itemHistoryRows(page, &older, feedItem, prices{}, feedLookups(false))
		last := rows[len(rows)-1]
		if last.ChangesFrom != 3 || len(last.Changes) != 1 || last.Changes[0].Old != "Hammer A" {
			t.Errorf("last row = %+v, want the name changed from v3", last)
		}
		if last.Hint != "Name Hammer A → Hammer B" {
			t.Errorf("Hint = %q", last.Hint)
		}
	})
	t.Run("without it the last row has nothing to compare", func(t *testing.T) {
		rows := itemHistoryRows(page, nil, feedItem, prices{}, feedLookups(false))
		if last := rows[len(rows)-1]; !last.NoEarlier || last.Changes != nil {
			t.Errorf("last row = %+v, want no earlier version", last)
		}
	})
}

func TestFeedKeepsHostileTextPlain(t *testing.T) {
	t.Parallel()
	unbroken := strings.Repeat("W", 180)
	tests := []struct {
		name string
		text string
	}{
		{name: "a script tag", text: `<script>alert("x")</script>`},
		{name: "quotes and an ampersand", text: `Tom & "Jerry's" &amp;`},
		{name: "right-to-left text", text: "مطرقة Claw hammer ‮evil"},
		{name: "an unbroken 180-character string", text: unbroken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := feedLookups(true)
			data.ItemNames[feedItem] = tt.text
			data.Tokens[feedToken] = auth.TokenRef{Label: tt.text, UserID: feedMona}
			edit := byToken(feedMona, feedToken, tt.text, "item.edit", "items", feedItem)
			row := onlyRow(t, auditRows([]audit.Entry{edit}, data))
			if got := row.Verb[len(row.Verb)-1].Text; got != tt.text {
				t.Errorf("item name = %q, want %q", got, tt.text)
			}
			if row.TokenLabel.Name != tt.text || row.How.Token.Name != tt.text {
				t.Errorf("token label = %q / %q, want %q", row.TokenLabel.Name, row.How.Token.Name, tt.text)
			}
			if !strings.HasSuffix(row.Plain, tt.text) {
				t.Errorf("Plain = %q, want it to end with %q", row.Plain, tt.text)
			}
			note := about(bySession(feedRoot, "user.rename", "users", feedMona), feedMona, tt.text)
			if got := onlyRow(t, accountRows([]audit.Entry{note}, feedMona, data)).Note; got != tt.text {
				t.Errorf("Note = %q, want %q", got, tt.text)
			}
		})
	}
}

func TestFeedSinceTextCountsMinutesHoursOrDays(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		ago  time.Duration
		want string
	}{
		{name: "under a minute", ago: 30 * time.Second, want: "0 min ago"},
		{name: "minutes", ago: 28 * time.Minute, want: "28 min ago"},
		{name: "hours", ago: 5*time.Hour + 10*time.Minute, want: "5 h ago"},
		{name: "one day, never yesterday", ago: 30 * time.Hour, want: "1 day ago"},
		{name: "days", ago: 75 * time.Hour, want: "3 days ago"},
		{name: "a time ahead of now", ago: -time.Hour, want: "0 min ago"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sinceText(feedAt, feedAt.Add(-tt.ago)); got != tt.want {
				t.Errorf("sinceText = %q, want %q", got, tt.want)
			}
		})
	}
}

// markedFeed is a page of rows whose every stored text is mark(field): an
// item's name, SKU, description and tags, a token's label, an address, a
// currency symbol and a subject's note.
func markedFeed(mark func(field string) string) []feedRow {
	data := feedLookups(true)
	data.ItemNames = map[int64]string{feedItem: mark("name")}
	data.Tokens = map[int64]auth.TokenRef{feedToken: {Label: mark("label"), UserID: feedMona}}
	const plain = "A plain lamp for the desk, the bench and the shelf"
	data.ItemPairs = map[catalog.VersionRef][2]*catalog.Item{
		{ID: feedItem, Version: 3}: {
			{ID: feedItem, SKU: "LMP-1", Name: "Lamp", Description: plain, Tags: []string{}, Version: 2},
			{ID: feedItem, SKU: mark("sku"), Name: "Lamp", Description: plain + " " + mark("description"),
				Tags: []string{mark("tags")}, Version: 3},
		},
	}
	data.CurrencyPairs[2] = [2]*catalog.CurrencySetting{
		{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$", Version: 1},
		{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: mark("symbol"), Version: 2},
	}
	edit := withVersion(byToken(feedMona, feedToken, mark("label"), "item.edit", "items", feedItem), 3)
	edit.ID, edit.Address = 3, mark("address")
	symbol := withVersion(bySession(feedRoot, "currency.update", "currency", 1), 2)
	symbol.ID = 2
	rows := auditRows([]audit.Entry{edit, symbol}, data)
	note := about(bySession(feedRoot, "user.deactivate", "users", feedMona), feedMona, mark("note"))
	note.ID = 1
	return append(rows, accountRows([]audit.Entry{note}, feedMona, data)...)
}

// auditPageOf is root's audit page holding rows.
func auditPageOf(rows []feedRow) auditPage {
	return auditPage{
		viewer: viewer{Username: rootName, IsRoot: true},
		Feed:   feedList{Label: "Actions, newest first", Rows: rows},
		Pager:  pager{Table: auditTable, Page: 1, Last: 1, Total: len(rows), From: 1, To: len(rows)},
	}
}

func TestFeedDetailsAreOpenWithoutScript(t *testing.T) {
	t.Parallel()
	body := renderPage(t, auditPageOf(markedFeed(func(string) string { return "x" }))).Body.String()
	for _, key := range []string{"a3", "a2", "a1"} {
		panel := regexp.MustCompile(`<div id="feed-` + key + `"[^>]*>`).FindString(body)
		if panel == "" || strings.Contains(panel, "hidden") || !strings.Contains(panel, "data-feed-panel") {
			t.Errorf("row %s's panel is %q, want one shown without script", key, panel)
		}
		button := regexp.MustCompile(`<button [^>]*aria-controls="feed-` + key + `"[^>]*>`).FindString(body)
		if !strings.Contains(button, "data-feed-toggle hidden") || !strings.Contains(button, `aria-expanded="false"`) {
			t.Errorf("row %s's Details button is %q, want it hidden until feed.js shows it", key, button)
		}
	}
	if strings.Contains(body, "data-feed-day") && !strings.Contains(body, "<template data-feed-day-template>") {
		t.Error("the server draws day headings; only feed.js does")
	}
}

func TestFeedEscapesEveryField(t *testing.T) {
	t.Parallel()
	mark := func(field string) string { return "<script>" + field + `</script>"'&` }
	body := renderPage(t, auditPageOf(markedFeed(mark))).Body.String()
	for _, field := range []string{"name", "sku", "label", "note", "description", "tags", "symbol", "address"} {
		t.Run(field, func(t *testing.T) {
			if strings.Contains(body, "<script>"+field) {
				t.Errorf("the %s is written unescaped", field)
			}
			if !strings.Contains(body, "&lt;script&gt;"+field+"&lt;/script&gt;") {
				t.Errorf("the %s is not shown, escaped", field)
			}
		})
	}
}

func TestAppCSSHasTheFeedClasses(t *testing.T) {
	t.Parallel()
	css := string(embeddedFile(t, "app.css"))
	for _, want := range []string{
		".list-row", ".list-col-wrap", ".wrap-anywhere", `.data-clamped\:line-clamp-3[data-clamped]`,
		`.group-aria-expanded\:rotate-90`, `.aria-expanded\:bg-base-200[aria-expanded=true]`, `.max-sm\:btn-square`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css is missing %s", want)
		}
	}
}

func TestEffectsHintCountsEachKindOfRecostedDocument(t *testing.T) {
	t.Parallel()
	recosted := func(resource string, count int) effectGroup {
		return effectGroup{Name: recostedEffect, Resource: resource, Count: count}
	}
	tests := []struct {
		name    string
		effects []effectGroup
		want    string
	}{
		{name: "sales only", effects: []effectGroup{recosted("sales", 3)}, want: "3 sales re-costed"},
		{name: "one sale", effects: []effectGroup{recosted("sales", 1)}, want: "1 sale re-costed"},
		{name: "one waste", effects: []effectGroup{recosted("waste", 1)}, want: "1 waste re-costed"},
		{name: "stocktakes only", effects: []effectGroup{recosted("stocktakes", 2)}, want: "2 stocktakes re-costed"},
		{
			name:    "sales and a waste",
			effects: []effectGroup{recosted("sales", 2), recosted("waste", 1)},
			want:    "2 sales and 1 waste re-costed",
		},
		{
			name:    "all three",
			effects: []effectGroup{recosted("sales", 2), recosted("waste", 1), recosted("stocktakes", 4)},
			want:    "2 sales, 1 waste and 4 stocktakes re-costed",
		},
		{
			name: "with another effect",
			effects: []effectGroup{
				recosted("sales", 2), recosted("waste", 1), {Name: "session.ended", Count: 1}, {Name: "token.revoked", Count: 1},
			},
			want: "2 sales and 1 waste re-costed, 1 session ended, 1 more",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := effectsHint(tt.effects); got != tt.want {
				t.Errorf("hint %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAVersionHintSaysWhenAValueIsEmpty(t *testing.T) {
	t.Parallel()
	got := versionHint([]fieldChange{
		{Label: "Low-stock threshold", Kind: changeInline, New: "1000"},
		{Label: "Category", Kind: changeInline, Old: "Toys"},
	})
	if want := "Low-stock threshold (empty) → 1000 · Category Toys → (empty)"; got != want {
		t.Errorf("hint %q, want %q", got, want)
	}
}
