package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// docPartNames are the shared pieces the tests render.
var docPartNames = []string{
	"doc-header", "doc-actions", "doc-context", "doc-banner-voided", "doc-banner-version",
	"doc-banner-recost", "doc-banner-error", "doc-notes", "doc-lines", "doc-summary",
	"doc-related", "doc-form-header", "doc-form", "doc-form-line", "doc-timeline-item", "doc-breadcrumbs",
}

// docPartPage renders one shared piece as a whole page, by name.
type docPartPage struct {
	Name string
	Data any
}

func (docPartPage) templateName() string { return "doc-part" }

// docPartRenderer parses the real shell templates with a page that shows
// the piece a docPartPage names, the way the site parses its own pages.
func docPartRenderer(t *testing.T) *renderer {
	t.Helper()
	fsys := fstest.MapFS{}
	shells, err := fs.Glob(embeddedTemplates, "templates/shell/*.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range shells {
		b, err := fs.ReadFile(embeddedTemplates, name)
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: b}
	}
	var src strings.Builder
	src.WriteString(`{{define "page"}}`)
	for i, name := range docPartNames {
		keyword := "if"
		if i > 0 {
			keyword = "else if"
		}
		src.WriteString(`{{` + keyword + ` eq .Name "` + name + `"}}{{template "` + name + `" .Data}}`)
	}
	src.WriteString("{{end}}{{end}}")
	fsys["templates/doc-part.html"] = &fstest.MapFile{Data: []byte(src.String())}
	r, err := newRenderer(fsys, siteStatic)
	if err != nil {
		t.Fatalf("newRenderer: %v", err)
	}
	return r
}

// renderDocPart renders the shared piece name with data.
func renderDocPart(t *testing.T, name string, data any) string {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := docPartRenderer(t).render(rec, http.StatusOK, docPartPage{Name: name, Data: data}); err != nil {
		t.Fatalf("render %s: %v", name, err)
	}
	return rec.Body.String()
}

// wantDocMarkup fails for each of want that body lacks and each of unwanted
// that it holds.
func wantDocMarkup(t *testing.T, body string, want, unwanted []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q in\n%s", w, body)
		}
	}
	for _, u := range unwanted {
		if strings.Contains(body, u) {
			t.Errorf("unexpected %q in\n%s", u, body)
		}
	}
}

var docMoment = time.Date(2026, 12, 7, 20, 26, 0, 0, time.UTC)

func docSale13() docRef { return docRef{Kind: "Sale", Number: "#0013", Href: "/sales/13"} }

func docPrice(amount string) *shownPrice { return &shownPrice{Symbol: "$", Amount: amount} }

func docSaleRows() []docLineRow {
	return []docLineRow{
		{Name: "Desk lamp", SKU: "LMP", Unit: "pcs", Price: docPrice("24.50"), Quantity: 12, Net: 12, Amount: docPrice("294.00")},
		{Name: "USB cable", SKU: "USB-C", Unit: "pcs", Price: docPrice("5.00"), Quantity: 30, Back: 3, Net: 27, Amount: docPrice("150.00")},
		{Name: "Extension cable", SKU: "EXT", Unit: "pcs", Price: docPrice("18.75"), Quantity: 4, Back: 4, Net: 0, Amount: docPrice("75.00"), IsAllBack: true},
	}
}

func TestDocHeaderShowsTheStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		header docHeader
		want   []string
		not    []string
	}{
		{
			name:   "live",
			header: docHeader{Kind: "Sale", Number: "#0013", At: docMoment, MadeBy: "root"},
			want: []string{
				`<header class="flex flex-col gap-3">`,
				`<h2 class="text-2xl font-bold">Sale&nbsp;#0013</h2>`,
				`<span class="badge badge-success badge-soft">Live</span>`,
				`<p class="text-sm text-base-content/70"><time datetime="2026-12-07T20:26:00Z">7 Dec 2026, 20:26 UTC</time> &middot; Made by root</p>`,
			},
			not: []string{"Voided", "Version"},
		},
		{
			name:   "voided",
			header: docHeader{Kind: "Sale", Number: "#0013", At: docMoment, MadeBy: "root", IsVoided: true, VoidedAt: docMoment},
			want: []string{
				`<span class="badge badge-error badge-soft">Voided</span> <time datetime="2026-12-07T20:26:00Z" class="text-sm text-base-content/70 whitespace-nowrap">7 Dec 2026, 20:26 UTC</time>`,
			},
			not: []string{"Live", "Voided with"},
		},
		{
			name: "voided with its parent",
			header: docHeader{
				Kind: "Refund", Number: "#0009", At: docMoment, MadeBy: "Marta Cruz", IsVoided: true,
				VoidedWith: &docRef{Kind: "Sale", Number: "#0013", Href: "/sales/13"},
			},
			want: []string{
				`<h2 class="text-2xl font-bold">Refund&nbsp;#0009</h2>`,
				`<span class="badge badge-error badge-soft h-auto whitespace-normal py-1 text-left">Voided with <a href="/sales/13" class="link">Sale&nbsp;#0013</a></span>`,
			},
			not: []string{"Live"},
		},
		{
			name:   "old version",
			header: docHeader{Kind: "Sale", Number: "#0009", At: docMoment, MadeBy: "root", Version: 2},
			want: []string{
				`<span class="badge badge-success badge-soft">Live</span>`,
				`<span class="badge badge-neutral badge-soft font-mono">Version 2</span>`,
			},
		},
		{
			name: "with its context and actions",
			header: docHeader{
				Kind: "Refund", Number: "#0011", At: docMoment, MadeBy: "root",
				Context: &docContext{Verb: "Refund of", Icon: "sales", Ref: docSale13(), At: docMoment},
				Actions: &docActions{Base: "/sales/13/refunds/11"},
			},
			want: []string{`<span class="text-base-content/60">Refund of</span>`, `<div class="no-print flex items-center gap-2">`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantDocMarkup(t, renderDocPart(t, "doc-header", tt.header), tt.want, tt.not)
		})
	}
}

func TestDocActionsOfferWhatTheDocumentAllows(t *testing.T) {
	t.Parallel()
	const (
		printBtn   = `<button type="button" class="btn btn-primary btn-sm gap-1.5">`
		editLink   = `<a href="/sales/13/edit" class="btn btn-sm">Edit</a>`
		history    = `<a href="/sales/13/history" class="btn btn-sm gap-1.5 hidden sm:inline-flex">`
		menu       = `<div class="dropdown dropdown-end sm:hidden"><div tabindex="0" role="button" class="btn btn-sm btn-square" aria-label="More actions">`
		voidButton = `class="btn btn-error btn-soft btn-sm ml-auto">Void</button>`
		restore    = `class="btn btn-sm">Restore</button>`
	)
	tests := []struct {
		name    string
		actions docActions
		want    []string
		not     []string
	}{
		{
			name:    "live",
			actions: docActions{Base: "/sales/13", CanEdit: true, CanVoid: true, HasHistory: true},
			want:    []string{`<div class="no-print flex items-center gap-2">`, printBtn, editLink, history, menu, voidButton},
			not:     []string{"Restore"},
		},
		{
			name:    "voided sale or purchase",
			actions: docActions{Base: "/sales/13", CanRestore: true, HasHistory: true},
			want:    []string{printBtn, restore, history},
			not:     []string{"Edit", "Void"},
		},
		{
			name:    "voided refund or return",
			actions: docActions{Base: "/sales/13/refunds/11", HasHistory: true},
			want:    []string{printBtn, `/sales/13/refunds/11/history`},
			not:     []string{"Edit", "Void", "Restore"},
		},
		{
			name:    "read-only version",
			actions: docActions{Base: "/sales/13"},
			want:    []string{printBtn},
			not:     []string{"Edit", "Void", "Restore", "History", "dropdown"},
		},
		{
			name: "dialogs and the print hook",
			actions: docActions{
				Base: "/sales/13", PrintID: "receipt-print", CanVoid: true, CanRestore: true,
				VoidDialog: "confirm-void", RestoreDialog: "confirm-restore",
			},
			want: []string{
				`<button type="button" id="receipt-print" hidden class="btn btn-primary btn-sm gap-1.5">`,
				`command="show-modal" commandfor="confirm-void" class="btn btn-error btn-soft btn-sm ml-auto">Void`,
				`command="show-modal" commandfor="confirm-restore" class="btn btn-sm">Restore`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantDocMarkup(t, renderDocPart(t, "doc-actions", tt.actions), tt.want, tt.not)
		})
	}
}

func TestDocContextNamesTheParent(t *testing.T) {
	t.Parallel()
	const bar = `<div class="flex flex-wrap items-center gap-x-2 gap-y-1 rounded-box bg-base-200/60 px-3 py-2 text-sm">`
	tests := []struct {
		name    string
		context docContext
		want    []string
		not     []string
	}{
		{
			name:    "refund",
			context: docContext{Verb: "Refund of", Icon: "sales", Ref: docSale13(), At: docMoment},
			want: []string{
				bar, `<span class="text-base-content/60">Refund of</span>`,
				`<a href="/sales/13" class="link font-medium">Sale&nbsp;#0013</a>`,
				`<span class="text-base-content/60">&middot; <time datetime="2026-12-07T20:26:00Z">7 Dec 2026, 20:26 UTC</time></span>`,
			},
			not: []string{"Voided"},
		},
		{
			name:    "refund of a voided sale",
			context: docContext{Verb: "Refund of", Icon: "sales", Ref: docSale13(), At: docMoment, IsVoided: true, VoidedAt: docMoment},
			want: []string{
				`Sale&nbsp;#0013</a> <span class="badge badge-error badge-soft badge-sm">Voided</span> <time datetime="2026-12-07T20:26:00Z" class="text-xs text-base-content/60 whitespace-nowrap">7 Dec 2026, 20:26 UTC</time>`,
			},
		},
		{
			name: "return",
			context: docContext{
				Verb: "Return of", Icon: "purchases", At: docMoment,
				Ref: docRef{Kind: "Purchase", Number: "#0021", Href: "/purchases/21"},
			},
			want: []string{`Return of</span>`, `Purchase&nbsp;#0021</a>`},
		},
		{
			name:    "new refund",
			context: docContext{Verb: "New refund of", Icon: "sales", Ref: docSale13(), At: docMoment},
			want:    []string{`New refund of</span>`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantDocMarkup(t, renderDocPart(t, "doc-context", tt.context), tt.want, tt.not)
		})
	}
}

func TestDocBannersSayWhatHappened(t *testing.T) {
	t.Parallel()
	t.Run("voided", func(t *testing.T) {
		body := renderDocPart(t, "doc-banner-voided", docBanner{
			Noun: "sale", VoidedAt: docMoment, VoidedBy: "root", Extra: "Its refund was voided with it.",
		})
		wantDocMarkup(t, body, []string{
			`<div role="status" class="alert alert-error alert-soft">`,
			`<p class="font-semibold text-base-content">This sale is voided.</p>`,
			`Voided <time datetime="2026-12-07T20:26:00Z">7 Dec 2026, 20:26 UTC</time> by root. The lines are shown as they were just before. Its refund was voided with it.`,
		}, []string{"Restore the"})
	})
	t.Run("voided on its own", func(t *testing.T) {
		body := renderDocPart(t, "doc-banner-voided", docBanner{Noun: "refund", VoidedAt: docMoment, VoidedBy: "root", OnItsOwn: true})
		wantDocMarkup(t, body, []string{
			`Voided on its own <time datetime="2026-12-07T20:26:00Z">7 Dec 2026, 20:26 UTC</time> by root.`,
		}, []string{"Restore the"})
	})
	t.Run("voided with a parent", func(t *testing.T) {
		body := renderDocPart(t, "doc-banner-voided", docBanner{
			Noun: "refund", ParentNoun: "sale", Parent: &docRef{Kind: "Sale", Number: "#0013", Href: "/sales/13"},
			VoidedAt: docMoment, VoidedBy: "root",
		})
		wantDocMarkup(t, body, []string{
			`<p class="font-semibold text-base-content">This refund is voided.</p>`,
			`Voided with <a href="/sales/13" class="link">Sale&nbsp;#0013</a>, which root voided on <time datetime="2026-12-07T20:26:00Z">7 Dec 2026, 20:26 UTC</time>. Restore the sale to bring this refund back.`,
		}, []string{"just before"})
	})
	t.Run("read-only old version", func(t *testing.T) {
		body := renderDocPart(t, "doc-banner-version", docBanner{Version: 2, Versions: 6, CurrentHref: "/sales/13"})
		wantDocMarkup(t, body, []string{
			`<div role="status" class="alert alert-info alert-soft alert-vertical sm:alert-horizontal no-print">`,
			`<span class="font-semibold">version 2 of 6</span> (a past version, read-only).`,
			`<a href="/sales/13" class="btn btn-sm">Go to the current receipt</a>`,
		}, nil)
	})
	t.Run("re-cost warning", func(t *testing.T) {
		body := renderDocPart(t, "doc-banner-recost", docBanner{Title: "Voiding this sale re-costs 2 later sales.", Detail: "Nothing is changed until you press Confirm."})
		wantDocMarkup(t, body, []string{
			`<div role="alert" class="alert alert-warning alert-soft alert-vertical sm:alert-horizontal">`,
			`<p class="font-semibold text-base-content">Voiding this sale re-costs 2 later sales.</p>`,
			`<p class="text-sm text-base-content">Nothing is changed until you press Confirm.</p>`,
		}, nil)
	})
	t.Run("error toast", func(t *testing.T) {
		body := renderDocPart(t, "doc-banner-error", docBanner{Message: "The refund was not saved."})
		wantDocMarkup(t, body, []string{
			`<div role="alert" class="alert alert-error max-w-sm shadow-lg"><span>The refund was not saved.</span>`,
			`aria-label="Close message"`,
		}, nil)
	})
}

func TestDocNotesKeepLineBreaksAndEscape(t *testing.T) {
	t.Parallel()
	t.Run("a note with a line break", func(t *testing.T) {
		body := renderDocPart(t, "doc-notes", docNotes{Note: "first <b>line</b>\nsecond line"})
		wantDocMarkup(t, body, []string{
			`<dd class="min-w-0 text-right break-words whitespace-pre-wrap md:text-left"><bdi dir="auto">first &lt;b&gt;line&lt;/b&gt;` + "\n" + `second line</bdi></dd>`,
		}, []string{"<b>", "Client", "Reference"})
	})
	t.Run("a sale", func(t *testing.T) {
		body := renderDocPart(t, "doc-notes", docNotes{Party: "Client", Name: "Nadia's Hardware", Reference: "INV-2041", Note: "Deliver before noon."})
		wantDocMarkup(t, body, []string{
			`<dl class="grid grid-cols-1 gap-x-6 gap-y-2 text-sm md:grid-cols-3">`,
			`<dt class="text-base-content/60">Client</dt>`, `Nadia&#39;s Hardware`,
			`<dt class="text-base-content/60">Reference</dt>`, `<dt class="text-base-content/60">Note</dt>`,
		}, nil)
	})
	t.Run("a purchase", func(t *testing.T) {
		body := renderDocPart(t, "doc-notes", docNotes{Party: "Supplier", Name: "Brightway Supplies"})
		wantDocMarkup(t, body, []string{`<dt class="text-base-content/60">Supplier</dt>`}, []string{"Client", "Note"})
	})
	t.Run("nothing to show", func(t *testing.T) {
		wantDocMarkup(t, renderDocPart(t, "doc-notes", docNotes{Party: "Client"}), nil, []string{"<dl", "Client"})
	})
}

func TestDocLinesUseTheWordsOfTheirDocument(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		lines docLines
		want  []string
		not   []string
	}{
		{
			name:  "sold, refunded and net",
			lines: docLines{HasBack: true, Currency: "$", Rows: docSaleRows()},
			want: []string{
				`<th scope="col" class="text-right">Price ($)</th><th scope="col" class="text-right">Sold</th><th scope="col" class="text-right">Refunded</th><th scope="col" class="text-right">Net</th><th scope="col" class="text-right">Amount ($)</th>`,
				`<div class="hidden md:block overflow-x-auto">`, `<ul class="flex flex-col gap-3 md:hidden">`,
				`<span class="badge badge-neutral badge-soft badge-sm whitespace-nowrap">Fully refunded</span>`,
				`<span class="opacity-40">&mdash;</span>`,
				`<td class="text-right tabular-nums align-top font-semibold">27&nbsp;<span class="whitespace-normal wrap-anywhere text-base-content/60"><bdi dir="auto">pcs</bdi></span></td>`,
			},
			not: []string{"Bought", "Returned", "Unit cost", "Quantity", "opacity-60"},
		},
		{
			name: "bought, returned and net",
			lines: docLines{Purchase: true, HasBack: true, Currency: "$", Rows: []docLineRow{
				{Name: "Cable", SKU: "C", Unit: "pcs", Price: docPrice("3.20"), Quantity: 4, Back: 4, Amount: docPrice("12.80"), IsAllBack: true},
			}},
			want: []string{
				`<th scope="col" class="text-right">Unit cost ($)</th><th scope="col" class="text-right">Bought</th><th scope="col" class="text-right">Returned</th><th scope="col" class="text-right">Net</th>`,
				`Fully returned`,
			},
			not: []string{"Sold", "Refunded", "Price ("},
		},
		{
			name:  "plain sale",
			lines: docLines{Currency: "$", Rows: docSaleRows()[:2]},
			want: []string{
				`<th scope="col" class="text-right">Price ($)</th><th scope="col" class="text-right">Quantity</th><th scope="col" class="text-right">Amount ($)</th>`,
				`<div class="mt-3 text-sm"><div class="text-xs text-base-content/60">Quantity</div>`,
			},
			not: []string{"Refunded", "Net", "opacity-60"},
		},
		{
			name:  "plain with unit cost",
			lines: docLines{Purchase: true, Currency: "$", Rows: docSaleRows()[:2]},
			want:  []string{`<th scope="col" class="text-right">Unit cost ($)</th><th scope="col" class="text-right">Quantity</th>`},
			not:   []string{"Price ("},
		},
		{
			name:  "muted",
			lines: docLines{Muted: true, Currency: "$", Rows: docSaleRows()[:2]},
			want: []string{
				`<div class="hidden md:block overflow-x-auto opacity-60">`,
				`<ul class="flex flex-col gap-3 md:hidden opacity-60">`,
			},
		},
		{
			name:  "muted with refunds",
			lines: docLines{Muted: true, HasBack: true, Currency: "$", Rows: docSaleRows()},
			want:  []string{`overflow-x-auto opacity-60`, `md:hidden opacity-60`, `Refunded`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantDocMarkup(t, renderDocPart(t, "doc-lines", tt.lines), tt.want, tt.not)
		})
	}
}

func TestDocLinesKeepAmountsOnOneLine(t *testing.T) {
	t.Parallel()
	body := renderDocPart(t, "doc-lines", docLines{Currency: "$", Rows: docSaleRows()[:1]})
	wantDocMarkup(t, body, []string{
		`<td class="text-right tabular-nums align-top whitespace-nowrap"><bdi>$</bdi>&nbsp;24.50</td>`,
		`<td class="text-right tabular-nums align-top whitespace-nowrap"><bdi>$</bdi>&nbsp;294.00</td>`,
		`<span class="tabular-nums text-base-content/70 whitespace-nowrap"><bdi>$</bdi>&nbsp;24.50 each</span>`,
		`<span class="tabular-nums font-semibold whitespace-nowrap"><bdi>$</bdi>&nbsp;294.00</span>`,
	}, nil)
}

func TestDocLinesBreakALongSKUButNotTheName(t *testing.T) {
	t.Parallel()
	sku := strings.Repeat("S", 64)
	rows := []docLineRow{{Name: "Desk lamp", SKU: sku, Unit: "pcs", Price: docPrice("24.50"), Quantity: 1, Net: 1, Amount: docPrice("24.50")}}
	body := renderDocPart(t, "doc-lines", docLines{Currency: "$", Rows: rows})
	wantDocMarkup(t, body, []string{
		`<div class="font-mono text-xs text-base-content/60 break-all">` + sku + `</div>`,
		`<div class="font-medium">Desk lamp</div>`,
	}, nil)
	if got := strings.Count(body, `text-base-content/60 break-all">`+sku); got != 2 {
		t.Errorf("the SKU breaks anywhere in %d of the table and the cards, want both", got)
	}
}

func TestDocSummaryShowsTotalsAndMutes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		summary docSummary
		want    []string
		not     []string
	}{
		{
			name:    "total only",
			summary: docSummary{Currency: "$", Total: docPrice("519.00")},
			want: []string{
				`<div class="flex justify-between gap-6 text-lg font-bold"><dt>Total ($)</dt><dd class="tabular-nums whitespace-nowrap"><bdi>$</bdi>&nbsp;519.00</dd></div>`,
			},
			not: []string{"Refunded", "Net", "opacity-60"},
		},
		{
			name:    "total, refunded and net",
			summary: docSummary{HasBack: true, Currency: "$", Total: docPrice("519.00"), Back: docPrice("90.00"), Net: docPrice("429.00")},
			want: []string{
				`<dt class="text-base-content/70">Refunded ($)</dt><dd class="tabular-nums whitespace-nowrap">&minus;&nbsp;<bdi>$</bdi>&nbsp;90.00</dd>`,
				`<div class="flex justify-between gap-6 border-t border-base-300 pt-2 text-lg font-bold"><dt>Net ($)</dt><dd class="tabular-nums whitespace-nowrap"><bdi>$</bdi>&nbsp;429.00</dd></div>`,
			},
			not: []string{"Returned"},
		},
		{
			name:    "purchase with returns",
			summary: docSummary{Purchase: true, HasBack: true, Currency: "$", Total: docPrice("1.00"), Back: docPrice("1.00"), Net: docPrice("0.00")},
			want:    []string{`Returned ($)`},
			not:     []string{"Refunded"},
		},
		{
			name:    "muted",
			summary: docSummary{Muted: true, HasBack: true, Currency: "$", Total: docPrice("519.00"), Back: docPrice("90.00"), Net: docPrice("429.00")},
			want:    []string{`md:w-80 opacity-60">`},
		},
		{
			name:    "total only, muted",
			summary: docSummary{Muted: true, Currency: "$", Total: docPrice("519.00")},
			want:    []string{`md:w-80 opacity-60"><div class="flex justify-between gap-6 text-lg font-bold">`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantDocMarkup(t, renderDocPart(t, "doc-summary", tt.summary), tt.want, tt.not)
		})
	}
}

func docRefundRows() []docRelatedRow {
	return []docRelatedRow{
		{
			Number: "#0011", Href: "/sales/13/refunds/11", At: docMoment, Amount: docPrice("90.00"),
			Lines: []docRelatedLine{{Name: "Desk lamp", Unit: "pcs", Quantity: 4}, {Name: "USB cable", Unit: "m", Quantity: 3}},
		},
		{Number: "#0012", Href: "/sales/13/refunds/12", At: docMoment, Amount: docPrice("25.00"), IsVoided: true},
	}
}

// withParent is rows, each marked as voided with its parent.
func withParent(rows []docRelatedRow) []docRelatedRow {
	out := slices.Clone(rows)
	for i := range out {
		out[i].IsVoidedWithParent = true
	}
	return out
}

func TestDocRelatedOffersTheButtonOnlyWhenItCan(t *testing.T) {
	t.Parallel()
	const button = `<a href="/sales/13/refunds/new" class="btn btn-sm btn-soft btn-primary">Refund</a>`
	tests := []struct {
		name    string
		related docRelated
		want    []string
		not     []string
	}{
		{
			name:    "refunds of a sale",
			related: docRelated{CanAdd: true, NewHref: "/sales/13/refunds/new", Currency: "$", Rows: docRefundRows()},
			want: []string{
				`<h3 class="font-semibold">Refunds <span class="badge badge-neutral badge-soft badge-sm">2</span></h3>`, button,
				`<a href="/sales/13/refunds/11" class="link">Refund&nbsp;#0011</a>`,
				`<tr class="opacity-60">`,
				`<span class="badge badge-success badge-soft badge-sm whitespace-nowrap">Live</span>`,
				`<span class="badge badge-error badge-soft badge-sm whitespace-nowrap">Voided</span>`,
				`<td class="text-right tabular-nums whitespace-nowrap"><bdi>$</bdi>&nbsp;90.00</td>`,
				`<bdi dir="auto">Desk lamp</bdi> <span class="whitespace-nowrap tabular-nums [&_span]:whitespace-nowrap [&_span]:wrap-normal">4&nbsp;<span`,
				`<bdi dir="auto">USB cable</bdi> <span class="whitespace-nowrap tabular-nums [&_span]:whitespace-nowrap [&_span]:wrap-normal">3&nbsp;<span`,
				`<th scope="col" class="hidden sm:table-cell">Items</th>`,
			},
			not: []string{"7 units", "Voided with"},
		},
		{
			name: "returns of a purchase",
			related: docRelated{Purchase: true, CanAdd: true, NewHref: "/purchases/21/returns/new", Currency: "$", Rows: []docRelatedRow{
				{Number: "#0010", Href: "/purchases/21/returns/10", At: docMoment, Amount: docPrice("32.00")},
			}},
			want: []string{
				`Returns <span class="badge badge-neutral badge-soft badge-sm">1</span>`,
				`class="btn btn-sm btn-soft btn-primary">Return</a>`, `Return&nbsp;#0010`,
			},
			not: []string{"Refund"},
		},
		{
			name:    "a voided sale offers no button and mutes every row",
			related: docRelated{CanAdd: true, ParentVoided: true, NewHref: "/sales/13/refunds/new", Currency: "$", Rows: withParent(docRefundRows())},
			want: []string{
				`Voided with sale</span>`, `<tr class="opacity-60">`,
			},
			not: []string{"btn-primary", "/refunds/new", `badge-success`, `>Voided</span>`},
		},
		{
			name: "a mixed table says Voided for a row voided on its own",
			related: docRelated{CanAdd: true, ParentVoided: true, NewHref: "/sales/13/refunds/new", Rows: []docRelatedRow{
				{Number: "#0011", Href: "/sales/13/refunds/11", At: docMoment, Amount: docPrice("90.00"), IsVoided: true},
				{Number: "#0012", Href: "/sales/13/refunds/12", At: docMoment, Amount: docPrice("25.00"), IsVoided: true, IsVoidedWithParent: true},
			}},
			want: []string{
				`whitespace-nowrap">Voided</span>`, `whitespace-nowrap">Voided with sale</span>`,
			},
			not: []string{"btn-primary", `badge-success`},
		},
		{
			name:    "a heading set by the caller replaces the default",
			related: docRelated{Heading: "Refunds that will be voided", Rows: docRefundRows()[:1]},
			want: []string{
				`<h3 class="font-semibold">Refunds that will be voided <span class="badge badge-neutral badge-soft badge-sm">1</span></h3>`,
				`Refund&nbsp;#0011`,
			},
		},
		{
			name:    "a voided purchase says purchase",
			related: docRelated{Purchase: true, ParentVoided: true, Rows: withParent(docRefundRows()[:1])},
			want:    []string{`Voided with purchase</span>`},
			not:     []string{"btn-primary"},
		},
		{
			name:    "empty and refundable",
			related: docRelated{CanAdd: true, NewHref: "/sales/13/refunds/new"},
			want: []string{
				`<span class="badge badge-neutral badge-soft badge-sm">0</span>`, button,
				`<p class="mt-2 text-sm text-base-content/60">No refunds yet.</p>`,
			},
			not: []string{"<table"},
		},
		{
			name:    "empty and nothing to refund",
			related: docRelated{},
			want:    []string{`No refunds yet.`},
			not:     []string{"btn-primary", "<a "},
		},
		{
			name:    "empty and its sale voided",
			related: docRelated{CanAdd: true, ParentVoided: true, NewHref: "/sales/13/refunds/new"},
			want:    []string{`No refunds yet.`},
			not:     []string{"btn-primary"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wantDocMarkup(t, renderDocPart(t, "doc-related", tt.related), tt.want, tt.not)
		})
	}
}

func docFormContext(verb string) *docContext {
	return &docContext{Verb: verb, Icon: "sales", Ref: docSale13(), At: docMoment}
}

func TestDocFormHeaderDiffersForNewAndEdit(t *testing.T) {
	t.Parallel()
	body := renderDocPart(t, "doc-form-header", docFormHeader{Title: "New refund", Context: docFormContext("New refund of")})
	wantDocMarkup(t, body, []string{
		`New refund of</span>`,
	}, []string{`<h2`, `<p class="text-sm text-base-content/70"><time`, "Made by"})

	body = renderDocPart(t, "doc-form-header", docFormHeader{
		Title: "Edit Refund", Number: "#0014", At: docMoment, MadeBy: "Marta Cruz", Context: docFormContext("Refund of"),
	})
	wantDocMarkup(t, body, []string{
		`&middot; Made by Marta Cruz</p>`, `<span class="text-base-content/60">Refund of</span>`,
	}, []string{`<h2`})

	wantDocMarkup(t, renderDocPart(t, "doc-form-header", docFormHeader{Title: "New sale"}), nil, []string{`<h2`, `<header`, "New sale"})
}

func TestDocFormWrapsItsLines(t *testing.T) {
	t.Parallel()
	form := docForm{
		Action: "/sales/13/refunds", HiddenName: "key", HiddenValue: "7f3c9a",
		Header:       docFormHeader{Title: "New refund", Context: docFormContext("New refund of")},
		LinesHeading: "Units to refund", Note: "kept <i>note</i>", NotePlaceholder: "Why the goods came back",
		Submit: "Save refund", CancelHref: "/sales/13",
		Lines: []docFormLine{{Field: "q1", Name: "Desk lamp", SKU: "LMP", Unit: "pcs", Total: 6, Done: 2, Left: 4, Value: "1"}},
	}
	body := renderDocPart(t, "doc-form", form)
	wantDocMarkup(t, body, []string{
		`<form method="post" action="/sales/13/refunds" class="card bg-base-100 border border-base-300 shadow-sm"><div class="card-body gap-6 p-4 sm:p-6">`,
		`<input type="hidden" name="key" value="7f3c9a">`,
		`<section class="flex flex-col gap-3" aria-labelledby="f-lines"><h3 id="f-lines" class="font-semibold">Units to refund</h3>`,
		`placeholder="Why the goods came back"`, `kept &lt;i&gt;note&lt;/i&gt;</textarea>`,
		`<button type="submit" class="btn btn-primary btn-lg w-full">Save refund</button>`,
		`<a href="/sales/13" class="btn btn-ghost w-full">Cancel</a>`,
		`<label for="q1" class="block">`,
	}, nil)

	form.HiddenName, form.HiddenValue, form.Submit = "version", "3", "Save changes"
	wantDocMarkup(t, renderDocPart(t, "doc-form", form), []string{`name="version" value="3"`, `Save changes</button>`}, []string{`name="key"`})
}

func TestDocFormLineStates(t *testing.T) {
	t.Parallel()
	base := docFormLine{Field: "q1", Name: "Desk lamp", SKU: "LMP", Unit: "pcs", Total: 6, Done: 2, Left: 4, Value: "1"}
	tests := []struct {
		name string
		edit func(l *docFormLine)
		want []string
		not  []string
	}{
		{
			name: "normal",
			edit: func(*docFormLine) {},
			want: []string{
				`<li class="border-b border-base-300 p-4 last:border-b-0">`,
				`<dt class="text-xs text-base-content/60">Sold</dt>`, `Already refunded</dt>`, `Left to refund</dt>`,
				`<dd class="tabular-nums font-semibold">4&nbsp;`,
				`<label class="input input-lg w-full tabular-nums"><input type="number" id="q1" name="q1" value="1" min="0" max="4" inputmode="numeric" autocomplete="off" aria-label="Quantity: Desk lamp" class="grow text-right"><span class="label">pcs</span></label>`,
				`<p class="mt-1 text-xs text-base-content/60">From 0 to 4&nbsp;`,
			},
			not: []string{"input-error", "aria-invalid", "disabled", `role="alert"`},
		},
		{
			name: "error",
			edit: func(l *docFormLine) {
				l.Value, l.IsText, l.Error = "abc", true, "Enter a whole number of units, 0 or more."
			},
			want: []string{
				`tabular-nums input-error"><input type="text" id="q1" name="q1" value="abc"`,
				`aria-label="Quantity: Desk lamp" aria-invalid="true" class="grow text-right">`,
				`<p class="mt-1 text-sm text-error" role="alert">Enter a whole number of units, 0 or more.</p>`,
			},
			not: []string{"From 0 to"},
		},
		{
			name: "nothing left",
			edit: func(l *docFormLine) {
				l.Done, l.Left, l.Value, l.IsDisabled, l.WhyDisabled = 6, 0, "0", true, "All of this line is refunded."
			},
			want: []string{
				`last:border-b-0 bg-base-200/50">`, `<dd class="tabular-nums font-semibold text-base-content/60">0&nbsp;`,
				`aria-label="Quantity: Desk lamp" disabled class="grow text-right">`,
				`<p class="mt-1 flex items-start gap-1.5 text-sm text-base-content/70">`, `<span>All of this line is refunded.</span>`,
			},
			not: []string{"From 0 to"},
		},
		{
			name: "archived item",
			edit: func(l *docFormLine) { l.Value, l.IsDisabled, l.WhyDisabled = "0", true, "This item is archived." },
			want: []string{`bg-base-200/50`, `<dd class="tabular-nums font-semibold">4&nbsp;`, `<span>This item is archived.</span>`},
		},
		{
			name: "return wording",
			edit: func(l *docFormLine) { l.Purchase = true },
			want: []string{`>Bought</dt>`, `Already returned</dt>`, `Left to return</dt>`},
			not:  []string{"Sold", "refund"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			line := base
			tt.edit(&line)
			wantDocMarkup(t, renderDocPart(t, "doc-form-line", line), tt.want, tt.not)
		})
	}
}

func TestDocTimelineItemShowsAVersion(t *testing.T) {
	t.Parallel()
	item := docTimelineItem{
		Version: 3, By: "root", Via: "Web", At: docMoment, ViewHref: "/sales/13/history/3",
		Verb: []docVerbPart{{Text: "Quantity", IsBold: true}, {Text: "edited"}},
		Changes: []docChange{
			{Label: "Desk lamp quantity", Was: docChangeValue{IsQuantity: true, Quantity: 12, Unit: "pcs"}, Now: docChangeValue{IsQuantity: true, Quantity: 10, Unit: "pcs"}},
			{Label: "Total", Was: docChangeValue{Price: docPrice("519.00")}, Now: docChangeValue{Price: docPrice("470.00")}},
			{Label: "Client", Was: docChangeValue{Text: "<old>"}, Now: docChangeValue{Text: "Nadia"}},
		},
	}
	body := renderDocPart(t, "doc-timeline-item", item)
	wantDocMarkup(t, body, []string{
		`<li class="group grid grid-cols-[2.75rem_minmax(0,1fr)] gap-x-3 sm:gap-x-4">`,
		`<span class="sr-only">Version </span>v3</span>`,
		`<p class="min-w-0 break-words"><span class="font-semibold">Quantity</span> edited</p>`,
		`<a href="/sales/13/history/3" class="link link-hover whitespace-nowrap text-sm">View version 3</a>`,
		`<span class="whitespace-nowrap">root</span><span aria-hidden="true">&middot;</span><span class="whitespace-nowrap">Web</span>`,
		`<del class="text-base-content/50 line-through"><span class="sr-only">was </span>12&nbsp;`,
		`<ins class="no-underline"><span class="sr-only">now </span><bdi>$</bdi>&nbsp;470.00</ins>`,
		`&lt;old&gt;`,
	}, []string{"<old>"})

	item.Verb = []docVerbPart{{Text: "Refund #0003", Href: "/sales/13/refunds/3"}, {Text: "written", IsBold: true}}
	item.Changes = nil
	body = renderDocPart(t, "doc-timeline-item", item)
	wantDocMarkup(t, body, []string{
		"<a href=\"/sales/13/refunds/3\" class=\"link link-hover font-medium\">Refund #0003</a> <span class=\"font-semibold\">written</span>",
	}, []string{"<dl"})
}

func TestDocBreadcrumbsEndOnThePage(t *testing.T) {
	t.Parallel()
	body := renderDocPart(t, "doc-breadcrumbs", []docCrumb{
		{Label: "Sales", Href: "/sales"}, {Label: "Sale #0016", Href: "/sales/16"}, {Label: "New refund"},
	})
	wantDocMarkup(t, body, []string{
		`<div class="breadcrumbs mb-4 text-sm no-print"><ul><li><a href="/sales">Sales</a></li><li><a href="/sales/16">Sale #0016</a></li><li>New refund</li></ul></div>`,
	}, nil)
}
