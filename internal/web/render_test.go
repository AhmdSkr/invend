package web

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/ledger"
	"github.com/AhmdSkr/invend/internal/report"
)

// hostile is markup a user could put in a field. Every page renders it, so the
// no-<script> check below also proves it is escaped.
const hostile = `"><script>alert(1)</script><style>`

var signedIn = time.Date(2026, 3, 1, 9, 30, 0, 0, time.UTC)

// samplePages holds one of every page, with the data that exercises it.
var samplePages = []struct {
	name string
	page page
	want []string
}{
	{name: "reports", page: reportsPage{
		viewer: viewer{Username: "clerk"}, Defs: report.Defs(), From: "2026-02-01", To: "2026-03-01",
	}, want: []string{`href="/reports/profit"`, `action="/reports/download/lines.csv"`, `value="2026-02-01"`, "Reports · Invend"}},
	{name: "report", page: sampleReport(nil), want: []string{
		"&#34;&gt;&lt;script&gt;", `<tfoot`, `href="/items/3"`, `href="/reports/profit.csv"`, `href="/reports/profit/print"`, "Profit · Invend",
	}},
	{name: "report with a bad date", page: sampleReport([]report.FieldError{{Param: "from", Detail: hostile}}), want: []string{
		`role="alert"`, "from: &#34;&gt;&lt;script&gt;",
	}},
	{name: "report print", page: reportPrintPage{sampleReport(nil)}, want: []string{
		`id="report-print"`, `<tfoot`, "&#34;&gt;&lt;script&gt;", "Profit · Invend",
	}},
	{name: "sign-in", page: signInPage{}, want: []string{`action="/sign-in"`, `name="username"`, `name="key"`, "<title>Sign in · Invend</title>"}},
	{name: "sign-in after a failure", page: signInPage{Username: hostile, Error: hostile}, want: []string{`role="alert"`, "&lt;script&gt;"}},
	{name: "setup", page: setupPage{Error: hostile, Currency: "EUR"}, want: []string{
		`action="/setup"`, `name="code"`, `name="username"`, `name="currency"`, `<option value="EUR" selected>EUR</option>`,
	}},
	{name: "own key", page: keyPage{
		viewer: viewer{Username: hostile}, newKey: newKey{Owner: hostile, Key: "inu_" + strings.Repeat("cd", 32), IsOwn: true}, Next: "/account",
	}, want: []string{
		`value="inu_cdcd`, "readonly", "It will not be shown again", "Your new access key", "Sign in with it from now on.",
		`<a href="/account" class="btn btn-primary btn-sm">Continue</a>`, `<svg xmlns="http://www.w3.org/2000/svg"`, `role="img"`,
		`<button type="button" data-copy class="btn join-item">Copy</button>`, "Account · Invend",
	}},
	{name: "key gone", page: errorPage{viewer: viewer{Username: hostile, IsRoot: true}, Status: http.StatusGone, Message: keyGone}, want: []string{
		"Key no longer available", "already shown or has expired", `class="problem-icon tone-warning`,
		`<a href="/account" class="btn btn-primary">Go to Account</a>`, `<a href="/users" class="btn">Go to Users</a>`,
	}},
	{name: "home", page: homePage{viewer: viewer{Username: hostile}}, want: []string{`action="/sign-out"`, `href="/account"`, "menu-active", "Home · Invend"}},
	{name: "home with something to show", page: homePage{
		viewer:        viewer{Username: "clerk"},
		prices:        prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		LowStock:      []catalog.LowStockItem{{ID: 3, Name: hostile, Stock: 4, Threshold: 5}},
		LowStockTotal: 1,
		Latest:        []homeDocumentRow{{Label: "Sale", Number: "#0001", Href: "/sales/1", At: signedIn}},
	}, want: []string{`href="/items/3"`, "&#34;&gt;&lt;script&gt;", `<span class="badge badge-warning badge-soft text-base-content badge-sm">4 left</span> &middot; threshold 5`, `href="/sales/1"`, `datetime="2026-03-01T09:30:00Z"`}},
	{name: "account", page: accountPage{viewer: viewer{Username: hostile}, Sessions: []sessionRow{
		{ID: 1, Device: hostile, Started: signedIn, LastUsed: signedIn, Current: true},
		{ID: 42, Device: "Firefox on Linux", Started: signedIn, LastUsed: signedIn.Add(time.Hour)},
	}}, want: []string{
		`action="/sign-out"`, `href="/account"`, "This device", `action="/account/sessions/42/end"`,
		`action="/account/sessions/end-others"`, `action="/account/key"`, "1 Mar 2026, 10:30 UTC", `datetime="2026-03-01T09:30:00Z"`,
	}},
	{name: "account with tokens", page: accountPage{
		viewer:     viewer{Username: "clerk"},
		Sessions:   []sessionRow{{ID: 1, Device: "Firefox on Linux", Started: signedIn, LastUsed: signedIn, Current: true}},
		Toasts:     []toast{{Text: hostile, IsError: true}},
		TokenLabel: hostile,
		Tokens: tokenList{Base: "/account/tokens", Pager: pager{Table: "tokens", Page: 1, Last: 1, Total: 3, From: 1, To: 3}, Rows: []tokenRow{
			{ID: 5, Label: hostile, Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenLive},
			{ID: 6, Label: "backup", Scope: auth.ScopeReadWrite, Created: signedIn, Expires: signedIn.Add(30 * 24 * time.Hour), LastUsed: signedIn.Add(time.Hour), Status: auth.TokenExpired},
			{ID: 7, Label: "old", Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenRevoked},
		}},
	}, want: []string{
		`action="/account/tokens"`, `name="label"`, `name="scope"`, `name="expiry"`, `<option value="never">Never</option>`,
		`id="table-tokens"`, `action="/account/tokens/5/revoke"`, `<td><span class="badge badge-soft badge-success">Live</span></td>`,
		`<td><span class="badge badge-soft badge-warning text-base-content">Expired</span></td>`, `<td><span class="badge badge-soft badge-neutral">Revoked</span></td>`, "Read and write",
		`datetime="2026-03-31T09:30:00Z"`, "Showing 1–3 of 3", `<div class="toast toast-bottom toast-end page-toasts">`,
	}},
	{name: "account with history", page: accountPage{
		viewer: viewer{Username: "mona"}, Tokens: tokenList{Base: "/account/tokens", Pager: pager{Table: "tokens", Page: 1, Last: 1}},
		History: accountHistorySample(), HistoryLatest: "5 min ago",
		HistoryPager: pager{Table: "history", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
	}, want: []string{
		`id="table-history"`, `aria-label="Your account history, newest first"`, "2</span> actions", "latest 5 min ago",
		"Not shown: how and from where", "&#34;&gt;&lt;script&gt;", "Showing 1–2 of 2", `hx-target="#table-history"`,
	}},
	{name: "account with no tokens", page: accountPage{viewer: viewer{Username: "clerk"}, Tokens: tokenList{Base: "/account/tokens", Pager: pager{Table: "tokens", Page: 1, Last: 1}}},
		want: []string{`id="table-tokens"`, "No API tokens yet."}},
	{name: "new token", page: tokenPage{viewer: viewer{Username: hostile}, Label: hostile, Scope: auth.ScopeReadWrite, Secret: "int_" + strings.Repeat("ef", 32)}, want: []string{
		`value="int_efef`, "readonly", "Your new API token", "It will not be shown again", "Scope: Read and write.",
		`<a href="/account" class="btn btn-primary btn-sm">Continue</a>`, `<button type="button" data-copy class="btn join-item">Copy</button>`, "Account · Invend",
	}},
	{name: "token gone", page: errorPage{viewer: viewer{Username: "clerk"}, Status: http.StatusGone, custom: &goneToken}, want: []string{
		"Token no longer available", "revoke it and make a new one", `class="problem-icon tone-warning`,
		`<a href="/account" class="btn btn-primary">Go to Account</a>`,
	}},
	{name: "user tokens", page: userTokensPage{
		viewer: viewer{Username: "root", IsRoot: true},
		User:   auth.User{ID: 2, Name: hostile},
		Tokens: tokenList{Base: "/users/2/tokens", Owner: hostile, Pager: pager{Table: "tokens", Page: 1, Last: 1, Total: 1, From: 1, To: 1}, Rows: []tokenRow{
			{ID: 9, Label: "sync", Scope: auth.ScopeRead, Created: signedIn, Status: auth.TokenLive},
		}},
	}, want: []string{
		`id="table-tokens"`, `action="/users/2/tokens/9/revoke"`, "API tokens of &#34;&gt;&lt;script&gt;", `href="/users"`, "menu-active",
	}},
	{name: "users", page: usersPage{
		viewer: viewer{Username: hostile, IsRoot: true}, AddName: hostile,
		Toasts: []toast{{Text: hostile, IsError: true}, {Text: "Second message.", IsError: true}},
		Users: []auth.User{
			{ID: 1, Name: "admin", IsRoot: true, CreatedAt: signedIn, KeyIssuedAt: signedIn},
			{ID: 2, Name: hostile, CreatedAt: signedIn, KeyIssuedAt: signedIn},
			{ID: 3, Name: "gone", CreatedAt: signedIn, KeyIssuedAt: signedIn, DeactivatedAt: signedIn},
		},
		Pager: pager{Table: "users", Page: 1, Last: 1, Total: 3, From: 1, To: 3},
	}, want: []string{
		`href="/users"`, `id="table-users"`, `action="/users"`, `action="/users/2/rename"`, `action="/users/2/key"`,
		`action="/users/2/deactivate"`, `action="/users/3/reactivate"`, ">Root<",
		`<td><span class="tooltip"><span tabindex="0" class="badge badge-soft badge-neutral">Deactivated</span>` +
			`<span class="tooltip-content">Since <time datetime="2026-03-01T09:30:00Z">1 Mar 2026, 09:30 UTC</time></span></span></td>`, "Showing 1–3 of 3", "Add User",
		`<div class="toast toast-bottom toast-end page-toasts">`, "Second message.",
	}},
	{name: "users with a new key", page: usersPage{
		viewer: viewer{Username: "root", IsRoot: true},
		NewKey: &newKey{Owner: hostile, Key: "inu_" + strings.Repeat("ab", 32)},
		Users:  []auth.User{{ID: 1, Name: "admin", IsRoot: true, CreatedAt: signedIn, KeyIssuedAt: signedIn}},
		Pager:  pager{Table: "users", Page: 1, Last: 1, Total: 1, From: 1, To: 1},
	}, want: []string{
		`value="inu_abab`, "readonly", "It will not be shown again", `<svg xmlns="http://www.w3.org/2000/svg"`, `role="img"`,
		"Access key for &#34;&gt;&lt;script&gt;", "Give it to &#34;&gt;&lt;script&gt;",
		`<button type="button" data-copy class="btn join-item">Copy</button>`, `id="table-users"`, "Users · Invend",
	}},
	{name: "currency", page: currencyPage{
		viewer:  viewer{Username: hostile, IsRoot: true},
		Setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "LBP"}, Symbol: hostile, Version: 3, InUse: true},
		Code:    "LBP",
		Symbol:  hostile,
		Toasts:  []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"Currency · Invend", "<bdi>&#34;&gt;&lt;script&gt;", `value="3"`,
		`<option value="LBP" selected>LBP</option>`, "The code is locked", `action="/currency/symbol"`, toastStack,
	}},
	{name: "currency not set", page: currencyPage{viewer: viewer{Username: "root", IsRoot: true}}, want: []string{
		`action="/currency/code"`, `value="0"`, "No price can be entered until the currency is set.", "Set currency",
	}},
	{name: "items", page: itemsPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: hostile}},
		Items: []catalog.Item{
			{ID: 4, SKU: hostile, Name: hostile, Category: hostile, SellingPrice: new(int64(123456789)), HasImage: true, Tags: []string{}},
			{ID: 5, SKU: "OLD-1", Name: "Old lamp", Tags: []string{}, ArchivedAt: signedIn},
		},
		Pager:      pager{Table: "items", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
		Filter:     catalog.Filter{Q: hostile, Category: "Lamps", IncludeArchived: true},
		Categories: []string{"Bulbs", "Lamps"},
		Toasts:     []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		`href="/items"`, "menu-active", "Items · Invend", `id="table-items"`, `href="/items/new"`, `name="q"`, `maxlength="200"`,
		`<option value="Lamps" selected>Lamps</option>`, `<option value="Bulbs">Bulbs</option>`, `name="archived" value="include" checked`,
		`<img src="/items/4/image" alt=""`, `href="/items/4"`, "<bdi>&#34;&gt;&lt;script&gt;", "&nbsp;1,234,567.89",
		`<td class="max-w-xs truncate text-base-content/70" title="Old lamp">Old lamp</td>`, `data-tip="Archived"`, "Selling price (USD)", `<td class="hidden sm:table-cell max-w-40 truncate text-base-content/70">—</td>`,
		`<noscript><button type="submit" class="btn btn-sm max-md:btn-md">Search</button></noscript>`, `hx-get="/items"`, `hx-target="#table-items"`, `hx-push-url="true"`,
		`<div id="items-toasts">`, toastStack, "Showing 1–2 of 2",
		`hx-trigger="input changed delay:300ms from:#items-q, change from:#items-category, change from:#items-archived, change from:#items-low-stock"`,
		`<div class="w-full sm:w-52" data-picker="filter">`, `<select id="items-category" name="category" aria-label="Category"`,
		`data-combobox hidden`, `aria-controls="items-category-options"`, `placeholder="All categories" class="w-full min-w-0 cursor-pointer outline-none placeholder:text-base-content`,
	}},
	{name: "items, none yet, no currency", page: itemsPage{
		viewer: viewer{Username: "root", IsRoot: true}, NeedsCurrency: true, Pager: pager{Table: "items", Page: 1, Last: 1},
	}, want: []string{"No items yet.", `href="/items/new" class="btn btn-sm max-md:btn-md">New item</a>`, `href="/currency"`, "No currency is set"}},
	{name: "purchases", page: purchasesPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: hostile}},
		Rows: []ledger.PurchaseRow{
			{ID: 7, Supplier: hostile, Reference: hostile, Lines: 3, Total: 123456789, MadeByID: 2, MadeByName: hostile, CreatedAt: signedIn},
			{ID: 6, Lines: 1, Total: 500, CreatedAt: signedIn, VoidedAt: signedIn},
		},
		Pager:  pager{Table: "purchases", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
		Filter: purchaseFilter{Q: hostile, Item: hostile, From: "2026-03-01", MadeBy: 2, IncludeVoided: true},
		Users:  []choice{{Value: "", Label: "Anyone"}, {Value: "2", Label: hostile}},
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		`href="/purchases"`, "menu-active", "Purchases · Invend", `id="table-purchases"`, `href="/purchases/new"`, `name="q"`, `name="item"`,
		`name="from" value="2026-03-01"`, `name="to"`, `<option value="2" selected>`, `name="voided" value="include" checked`,
		`href="/purchases/7"`, ">Purchase&nbsp;#0007</a>", "<bdi>&#34;&gt;&lt;script&gt;", "&nbsp;1,234,567.89", `datetime="2026-03-01T09:30:00Z"`,
		`line-through`, `>Voided</span>`, "Total (USD)", "days in UTC", `hx-get="/purchases"`, `hx-target="#table-purchases"`, `hx-push-url="true"`,
		`<div id="purchases-toasts">`, toastStack, "Showing 1–2 of 2",
		`<noscript><button type="submit" class="btn btn-sm">Search</button></noscript>`,
	}},
	{name: "purchases, none yet", page: purchasesPage{
		viewer: viewer{Username: "root", IsRoot: true}, Pager: pager{Table: "purchases", Page: 1, Last: 1},
	}, want: []string{"No purchases yet."}},
	{name: "purchase", page: purchasePage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Purchase: ledger.Purchase{
			ID: 7, Supplier: hostile, Reference: hostile, Note: hostile, MadeByID: 2, MadeByName: hostile, CreatedAt: signedIn, Total: 3000,
			Lines: []ledger.Line{
				{LineNo: 1, ItemID: 4, ItemSKU: hostile, ItemName: hostile, Quantity: 3, UnitCost: 1000},
				{LineNo: 2, ItemID: 5, ItemSKU: "GONE", ItemName: "Removed line", Quantity: 1, UnitCost: 100, RemovedAt: signedIn},
			},
		},
	}, want: []string{
		`href="/purchases"`, "menu-active", "Purchase #0007 · Invend", `<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
		`<span class="sr-only print:not-sr-only">Purchase </span>#0007</p>`, `aria-label="Purchase #0007"`, "<li>Purchase #0007</li>", "<bdi dir=\"auto\">&#34;&gt;&lt;script&gt;",
		"<bdi>$</bdi>&nbsp;10.00", "<bdi>$</bdi>&nbsp;30.00", `datetime="2026-03-01T09:30:00Z"`, `id="receipt-print" hidden class="btn btn-primary btn-sm gap-1.5"><span class="block size-4 shrink-0"><svg `,
		`<link rel="stylesheet" media="print" href="/static/receipt-print.`,
	}},
	{name: "purchase voided", page: purchasePage{
		viewer: viewer{Username: "root"}, Is58: true,
		Purchase: ledger.Purchase{ID: 8, CreatedAt: signedIn, VoidedAt: signedIn},
	}, want: []string{"Voided", `href="/static/receipt-print-58.`}},
	{name: "purchase with a refusal", page: purchasePage{
		viewer:   viewer{Username: "root"},
		Purchase: ledger.Purchase{ID: 9, CreatedAt: signedIn},
		Toasts:   []toast{{Text: hostile, IsError: true}},
	}, want: []string{toastStack, `href="/purchases/9/edit"`, `action="/purchases/9/void"`}},
	{name: "purchase void to confirm", page: purchaseConfirmPage{
		viewer:     viewer{Username: "root"},
		PurchaseID: 7, IsVoid: true, Action: "/purchases/7/void",
		Sent:     []sentField{{Name: "version", Value: "3"}},
		Sales:    []ledger.PreviewSale{{SaleID: 3, At: signedIn, Old: 2114, New: 2000}},
		AllSales: 1, Page: 1, Pages: 1,
	}, want: []string{
		"Void purchase #0007 · Invend", `action="/purchases/7/void"`, "<li>Void</li>", " re-costs 1 later sale.",
		`href="/purchases/7" class="btn btn-sm">Cancel</a>`, `name="confirm" value="1" class="btn btn-sm btn-error">Confirm`,
	}},
	{name: "sales", page: salesPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: hostile}},
		Rows: []ledger.SaleRow{
			{ID: 7, Client: hostile, Reference: hostile, Lines: 3, Total: 123456789, MadeByID: 2, MadeByName: hostile, CreatedAt: signedIn},
			{ID: 6, Lines: 1, Total: 500, CreatedAt: signedIn, VoidedAt: signedIn},
		},
		Pager:  pager{Table: "sales", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
		Filter: purchaseFilter{Q: hostile, Item: hostile, From: "2026-03-01", MadeBy: 2, IncludeVoided: true},
		Users:  []choice{{Value: "", Label: "Anyone"}, {Value: "2", Label: hostile}},
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		`href="/sales"`, "menu-active", "Sales · Invend", `id="table-sales"`, `name="q"`, `name="item"`,
		`name="from" value="2026-03-01"`, `name="to"`, `<option value="2" selected>`, `name="voided" value="include" checked`,
		`href="/sales/7"`, ">Sale&nbsp;#0007</a>", "<bdi dir=\"auto\">&#34;&gt;&lt;script&gt;", "&nbsp;1,234,567.89", `datetime="2026-03-01T09:30:00Z"`,
		`line-through`, `>Voided</span>`, "Total (USD)", `<th scope="col">Client</th>`, `hx-get="/sales"`, `hx-target="#table-sales"`, `hx-push-url="true"`,
		`<div id="sales-toasts">`, toastStack, "Showing 1–2 of 2",
	}},
	{name: "sales, none yet", page: salesPage{
		viewer: viewer{Username: "root", IsRoot: true}, Pager: pager{Table: "sales", Page: 1, Last: 1},
	}, want: []string{"No sales yet."}},
	{name: "waste", page: wastesPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: hostile}},
		Rows: []ledger.WasteRow{
			{ID: 7, Note: hostile + "\nsecond", Lines: 3, TotalCost: 123456789, MadeByID: 2, MadeByName: hostile, CreatedAt: signedIn},
			{ID: 6, Note: "Gone", Lines: 1, TotalCost: 500, CreatedAt: signedIn, VoidedAt: signedIn},
		},
		Pager:  pager{Table: "waste", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
		Filter: purchaseFilter{Q: hostile, Item: hostile, From: "2026-03-01", MadeBy: 2, IncludeVoided: true},
		Users:  []choice{{Value: "", Label: "Anyone"}, {Value: "2", Label: hostile}},
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		`href="/waste"`, "menu-active", "Waste · Invend", `id="table-waste"`, `name="q"`, `href="/waste/7"`, ">#0007</a>",
		"<bdi dir=\"auto\">&#34;&gt;&lt;script&gt;", "&nbsp;1,234,567.89", `line-through`, `>Voided</span>`, "Cost (USD)",
		`hx-get="/waste"`, `<div id="waste-toasts">`, toastStack, "Showing 1–2 of 2",
	}},
	{name: "waste, none yet", page: wastesPage{
		viewer: viewer{Username: "root", IsRoot: true}, Pager: pager{Table: "waste", Page: 1, Last: 1},
	}, want: []string{"No waste yet.", `href="/waste/new"`}},
	{name: "new waste", page: wasteFormPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Note:   hostile,
		Lines: []cartLine{
			{ItemText: "4", Quantity: "3", SKU: hostile, Name: hostile, Unit: hostile, OnHand: 2, IsKnown: true, Reason: []messagePart{{Text: hostile}}},
			{ItemText: hostile, Quantity: "1"},
		},
		Reasons: map[string]string{"note": hostile, "lines": hostile},
		Key:     hostile,
		Toasts:  []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"New waste · Invend", `href="/waste"`, "menu-active", `action="/waste/new"`, `data-waste-form`, `data-lookup-url="/waste/new/lookup"`,
		`aria-describedby="note-error"`, `id="cart-error"`, `name="line_item[]" value="4"`, `data-stock-quantity="2"`, `data-line-stock`,
		`data-line-reason`, `Unknown item <bdi dir="auto">&#34;&gt;&lt;script&gt;`, `<template id="cart-line-template">`, toastStack,
	}},
	{name: "stocktakes", page: stocktakesPage{
		viewer: viewer{Username: hostile},
		Rows: []ledger.StocktakeRow{
			{ID: 7, Note: hostile + "\nsecond", Lines: 3, MadeByID: 2, MadeByName: hostile, CreatedAt: signedIn},
			{ID: 6, Note: "Gone", Lines: 1, CreatedAt: signedIn, VoidedAt: signedIn},
		},
		Pager:  pager{Table: "stocktakes", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
		Filter: purchaseFilter{Q: hostile, Item: hostile, From: "2026-03-01", MadeBy: 2, IncludeVoided: true},
		Users:  []choice{{Value: "", Label: "Anyone"}, {Value: "2", Label: hostile}},
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		`href="/stocktakes"`, "menu-active", "Stocktakes · Invend", `id="table-stocktakes"`, `name="q"`, `href="/stocktakes/7"`, ">#0007</a>",
		"<bdi dir=\"auto\">&#34;&gt;&lt;script&gt;", `line-through`, `>Voided</span>`,
		`hx-get="/stocktakes"`, `<div id="stocktake-toasts">`, toastStack, "Showing 1–2 of 2",
	}},
	{name: "stocktakes, none yet", page: stocktakesPage{
		viewer: viewer{Username: "root", IsRoot: true}, Pager: pager{Table: "stocktakes", Page: 1, Last: 1},
	}, want: []string{"No stocktakes yet.", `href="/stocktakes/new"`}},
	{name: "new stocktake", page: stocktakeFormPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Note:   hostile,
		Lines: []stocktakeLine{
			{
				cartLine: cartLine{
					ItemText: "4", SKU: hostile, Name: hostile, Unit: hostile, IsKnown: true, Cost: "1.50",
					Reason: []messagePart{{Text: hostile}},
				},
				Expected: "2", Counted: "5",
			},
			{cartLine: cartLine{ItemText: hostile}, Expected: hostile, Counted: hostile},
		},
		Reasons: map[string]string{"note": hostile, "lines": hostile},
		Key:     hostile,
		Toasts:  []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"New stocktake · Invend", `href="/stocktakes"`, "menu-active", `action="/stocktakes/new"`, `data-stocktake-form`,
		`data-lookup-url="/stocktakes/new/lookup"`, `aria-describedby="note-error"`, `id="cart-error"`, `name="line_item[]" value="4"`,
		`name="line_expected[]" value="2"`, `name="line_counted[]" value="5"`, `name="line_cost[]" value="1.50"`, `data-line-change`,
		`data-cost-box`, `data-line-reason`, `Unknown item <bdi dir="auto">&#34;&gt;&lt;script&gt;`,
		`<template id="cart-line-template">`, toastStack,
	}},
	{name: "sale", page: salePage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Sale: ledger.Sale{
			ID: 7, Client: hostile, Reference: hostile, Note: hostile, MadeByID: 2, MadeByName: hostile, CreatedAt: signedIn, Total: 3000,
			Lines: []ledger.SaleLine{
				{LineNo: 1, ItemID: 4, ItemSKU: hostile, ItemName: hostile, Quantity: 3, UnitPrice: 1000},
				{LineNo: 2, ItemID: 5, ItemSKU: "GONE", ItemName: "Removed line", Quantity: 1, UnitPrice: 100, RemovedAt: signedIn},
			},
		},
	}, want: []string{
		`href="/sales"`, "menu-active", "Sale #0007 · Invend", `<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
		`<span class="sr-only print:not-sr-only">Sale </span>#0007</p>`, `aria-label="Sale #0007"`, "<li>Sale #0007</li>", "<bdi dir=\"auto\">&#34;&gt;&lt;script&gt;",
		"<bdi>$</bdi>&nbsp;10.00", "<bdi>$</bdi>&nbsp;30.00", `datetime="2026-03-01T09:30:00Z"`, `id="receipt-print" hidden class="btn btn-primary btn-sm gap-1.5"><span class="block size-4 shrink-0"><svg `,
		`<link rel="stylesheet" media="print" href="/static/receipt-print.`,
	}},
	{name: "waste page", page: wastePage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Waste: ledger.Waste{
			ID: 7, Note: hostile, MadeByID: 2, MadeByName: hostile, CreatedAt: signedIn, TotalCost: 3000,
			Lines: []ledger.WasteLine{
				{LineNo: 1, ItemID: 4, ItemSKU: hostile, ItemName: hostile, ItemUnit: hostile, Quantity: 3, LineCost: 3000},
				{LineNo: 2, ItemID: 5, ItemSKU: "GONE", ItemName: "Removed line", Quantity: 1, LineCost: 100, RemovedAt: signedIn},
			},
		},
	}, want: []string{
		`href="/waste"`, "menu-active", "Waste #0007 · Invend", `<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
		`<span class="sr-only print:not-sr-only">Waste </span>#0007</p>`, `aria-label="Waste #0007"`, "<li>Waste #0007</li>",
		"<bdi dir=\"auto\">&#34;&gt;&lt;script&gt;", "<bdi>$</bdi>&nbsp;30.00", "Total cost (USD)", `href="/waste/7/history"`,
		`datetime="2026-03-01T09:30:00Z"`, `id="receipt-print" hidden`, `<link rel="stylesheet" media="print" href="/static/receipt-print.`,
	}},
	{name: "waste page voided", page: wastePage{
		viewer: viewer{Username: "root"}, Is58: true,
		Waste: ledger.Waste{ID: 8, CreatedAt: signedIn, VoidedAt: signedIn, VoidedByName: "Sam"},
	}, want: []string{"Voided", "This waste is voided.", " by Sam.", `href="/static/receipt-print-58.`}},
	{name: "waste page with a refusal", page: wastePage{
		viewer: viewer{Username: "root"},
		Waste:  ledger.Waste{ID: 7, Version: 3, CreatedAt: signedIn},
		Toasts: []toast{{Text: wasteNotVoided, Parts: []messagePart{{Text: " " + hostile + ": stock would fall to −2 pcs on "}, {At: signedIn}, {Text: "."}}, IsError: true}},
	}, want: []string{
		`<a href="/waste/7/edit" class="btn btn-sm">Edit</a>`, `command="show-modal" commandfor="confirm-void"`, `action="/waste/7/void"`,
		`<input type="hidden" name="version" value="3">`, "<title>Waste #0007", "Void waste #0007", "&#34;&gt;&lt;script&gt;", toastStack,
	}},
	{name: "waste page voided with restore", page: wastePage{
		viewer: viewer{Username: "root"},
		Waste:  ledger.Waste{ID: 8, Version: 4, CreatedAt: signedIn, VoidedAt: signedIn},
	}, want: []string{
		`command="show-modal" commandfor="confirm-restore"`, `action="/waste/8/restore"`, "Restore waste #0008", `href="/waste/8/history"`,
	}},
	{name: "edit waste", page: wasteEditPage{
		wasteFormPage: wasteFormPage{
			viewer: viewer{Username: hostile},
			prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
			Note:   hostile,
			Lines: []cartLine{
				{ItemText: "4", Quantity: "3", SKU: hostile, Name: hostile, Unit: hostile, OnHand: 7, IsKnown: true, IsUpTo: true, Reason: []messagePart{{Text: hostile}}},
			},
			Toasts: []toast{{Text: hostile, IsError: true}},
		},
		WasteID: 7, Version: 3,
	}, want: []string{
		"Edit waste #0007 · Invend", `action="/waste/7/edit"`, `data-waste-form`, `name="version" value="3"`, `href="/waste/7">Waste #0007</a>`,
		`data-submit>Save changes`, `href="/waste/7" class="btn btn-ghost w-full">Cancel`, `data-up-to`, `data-lookup-url="/waste/7/edit/lookup"`,
		`Most you can waste: 7&nbsp;`, "&gt;&lt;script&gt;", toastStack,
	}},
	{name: "waste edit to confirm", page: purchaseConfirmPage{
		viewer:  viewer{Username: hostile},
		prices:  prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		WasteID: 7, Action: "/waste/7/edit",
		Sent:       []sentField{{Name: "note", Value: hostile}, {Name: "version", Value: "3"}},
		Sales:      []ledger.PreviewSale{{SaleID: 3, At: signedIn, Old: 2114, New: 2229}},
		Wastes:     []ledger.PreviewWaste{{WasteID: 9, At: signedIn, Old: 1000, New: 1150}},
		Stocktakes: []ledger.PreviewStocktake{{StocktakeID: 5, At: signedIn}},
		Items: []ledger.PreviewItem{
			{ItemID: 4, SKU: hostile, Name: hostile, Now: costing.Stock{Quantity: 2, Value: 2229}, After: costing.Stock{}},
		},
		AllSales: 1, Page: 1, Pages: 1,
	}, want: []string{
		"Edit waste #0007 · Invend", `action="/waste/7/edit"`, `<input type="hidden" name="note" value="&#34;&gt;&lt;script&gt;`,
		`<li><a href="/waste">Waste</a></li>`, `<li><a href="/waste/7">Waste #0007</a></li>`, "<li>Edit</li>",
		" re-costs 1 later sale, 1 later waste and 1 later stocktake.",
		`href="/waste/9" class="link">Waste&nbsp;#0009</a>`, "&nbsp;10.00</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;11.50</span>",
		"Stocktake&nbsp;#0005", `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	}},
	{name: "waste version", page: documentVersionPage{
		viewer: viewer{Username: hostile},
		Doc:    document{documentKind: wasteDocs, ID: 7},
		Number: 2, Latest: 3,
		Row: documentRow{
			feedRow: feedRow{
				Key: "v2", At: signedIn, Kind: feedKindVersion, ChangesFrom: 1,
				Verb: []sentencePart{{Text: "Re-cost by the edit of "}, {Text: "Purchase #0002", Href: "/purchases/2/history/2"}},
			},
			Lines: []lineChangeRow{{
				Title: "Changed", SKU: "LMP", Name: hostile, CostChanged: true,
				Fields: []fieldChange{{Label: "Cost", Kind: changeInline, Old: "$10.00", New: "$12.00"}},
			}},
		},
		PrevHref: "/waste/7/history/1", NextHref: "/waste/7/history/3", HistoryHref: "/waste/7/history#v2",
		Waste: &wasteReceipt{
			prices:  prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
			Waste:   ledger.Waste{ID: 7, Note: hostile, CreatedAt: signedIn, TotalCost: 1200},
			Version: 2,
			lines:   []ledger.WasteLine{{LineNo: 1, ItemSKU: "LMP", ItemName: hostile, Quantity: 2, LineCost: 1200}},
		},
	}, want: []string{
		"v2 of waste #0007 · Invend", `href="/waste"`, "menu-active", `<a href="/waste/7/history">History</a>`, "version 2 of 3",
		`<p class="text-sm">Version 2</p>`, "Cost re-calculated", "$12.00", `rel="prev"`, `rel="next"`, "<bdi>$</bdi>&nbsp;12.00",
	}},
	{name: "stocktake page", page: stocktakePage{
		viewer: viewer{Username: hostile},
		Stocktake: ledger.Stocktake{
			ID: 7, Note: hostile, MadeByID: 2, MadeByName: hostile, CreatedAt: signedIn,
			Lines: []ledger.StocktakeLine{
				{LineNo: 1, ItemID: 4, SKU: hostile, Name: hostile, Unit: hostile, Expected: 5, Counted: 8, Change: 3},
				{LineNo: 2, ItemID: 5, SKU: "GONE", Name: "Removed line", Expected: 1, Counted: 1, RemovedAt: signedIn},
			},
		},
	}, want: []string{
		`href="/stocktakes"`, "menu-active", "Stocktake #0007 · Invend",
		`<h2 class="receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`,
		`<span class="sr-only print:not-sr-only">Stocktake </span>#0007</p>`, `aria-label="Stocktake #0007"`,
		"<li>Stocktake #0007</li>", "<bdi dir=\"auto\">&#34;&gt;&lt;script&gt;", ">Expected</th>", ">Counted</th>", ">Change</th>", "&#43;3",
		`href="/stocktakes/7/history"`, `datetime="2026-03-01T09:30:00Z"`, `id="receipt-print" hidden`,
		`<link rel="stylesheet" media="print" href="/static/receipt-print.`,
	}},
	{name: "stocktake page voided", page: stocktakePage{
		viewer: viewer{Username: "root"}, Is58: true,
		Stocktake: ledger.Stocktake{ID: 8, CreatedAt: signedIn, VoidedAt: signedIn, VoidedByName: "Sam"},
	}, want: []string{"Voided", "This stocktake is voided.", " by Sam.", `href="/static/receipt-print-58.`}},
	{name: "stocktake page with a refusal", page: stocktakePage{
		viewer:    viewer{Username: "root"},
		Stocktake: ledger.Stocktake{ID: 7, Version: 3, CreatedAt: signedIn},
		Toasts: []toast{{
			Text:    stocktakeNotVoided,
			Parts:   []messagePart{{Text: " " + hostile + ": stock would fall to −2 pcs on "}, {At: signedIn}, {Text: "."}},
			IsError: true,
		}},
	}, want: []string{
		`<a href="/stocktakes/7/edit" class="btn btn-sm">Edit</a>`, `command="show-modal" commandfor="confirm-void"`,
		`action="/stocktakes/7/void"`, `<input type="hidden" name="version" value="3">`, "Void stocktake #0007",
		"Its change in stock is taken back", "&#34;&gt;&lt;script&gt;", toastStack,
	}},
	{name: "stocktake page voided with restore", page: stocktakePage{
		viewer:    viewer{Username: "root"},
		Stocktake: ledger.Stocktake{ID: 8, Version: 4, CreatedAt: signedIn, VoidedAt: signedIn},
	}, want: []string{
		`command="show-modal" commandfor="confirm-restore"`, `action="/stocktakes/8/restore"`, "Restore stocktake #0008",
		"Its change in stock is applied again", `href="/stocktakes/8/history"`,
	}},
	{name: "edit stocktake", page: stocktakeEditPage{
		stocktakeFormPage: stocktakeFormPage{
			viewer: viewer{Username: hostile},
			prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
			Note:   hostile,
			Lines: []stocktakeLine{{
				cartLine: cartLine{ItemText: "4", SKU: hostile, Name: hostile, Unit: hostile, IsKnown: true, Cost: "1.50"},
				Expected: "2", Counted: "5",
			}},
			Toasts: []toast{{Text: hostile, IsError: true}},
		},
		StocktakeID: 7, Version: 3,
	}, want: []string{
		"Edit stocktake #0007 · Invend", `action="/stocktakes/7/edit"`, `data-stocktake-form`, `name="version" value="3"`,
		`href="/stocktakes/7">Stocktake #0007</a>`, `data-submit>Save changes`, `href="/stocktakes/7" class="btn btn-ghost w-full">Cancel`,
		`data-lookup-url="/stocktakes/7/edit/lookup"`, `name="line_cost[]" value="1.50"`, "&gt;&lt;script&gt;", toastStack,
	}},
	{name: "stocktake edit to confirm", page: purchaseConfirmPage{
		viewer:      viewer{Username: hostile},
		prices:      prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		StocktakeID: 7, Action: "/stocktakes/7/edit",
		Sent:       []sentField{{Name: "note", Value: hostile}, {Name: "version", Value: "3"}},
		Sales:      []ledger.PreviewSale{{SaleID: 3, At: signedIn, Old: 2114, New: 2229}},
		Wastes:     []ledger.PreviewWaste{{WasteID: 9, At: signedIn, Old: 1000, New: 1150}},
		Stocktakes: []ledger.PreviewStocktake{{StocktakeID: 5, At: signedIn}},
		AllSales:   1, Page: 1, Pages: 1,
	}, want: []string{
		"Edit stocktake #0007 · Invend", `action="/stocktakes/7/edit"`, `<input type="hidden" name="note" value="&#34;&gt;&lt;script&gt;`,
		`<li><a href="/stocktakes">Stocktakes</a></li>`, `<li><a href="/stocktakes/7">Stocktake #0007</a></li>`, "<li>Edit</li>",
		`href="/stocktakes/5" class="link">Stocktake&nbsp;#0005</a>`,
	}},
	{name: "stocktake version", page: documentVersionPage{
		viewer: viewer{Username: hostile},
		Doc:    document{documentKind: stocktakeDocs, ID: 7},
		Number: 2, Latest: 3,
		Row: documentRow{
			feedRow: feedRow{
				Key: "v2", At: signedIn, Kind: feedKindVersion, ChangesFrom: 1,
				Verb: []sentencePart{{Text: "Re-cost by the edit of "}, {Text: "Purchase #0002", Href: "/purchases/2/history/2"}},
			},
			CostRecalculated: true,
			Lines: []lineChangeRow{{
				Title: "Changed", SKU: "LMP", Name: hostile, Context: "Expected 5", UnitCostChanged: true,
				Fields: []fieldChange{{Label: "Counted", Kind: changeInline, Old: "6", New: "8"}},
			}},
		},
		PrevHref: "/stocktakes/7/history/1", NextHref: "/stocktakes/7/history/3", HistoryHref: "/stocktakes/7/history#v2",
		Stocktake: &stocktakeReceipt{
			Stocktake: ledger.Stocktake{ID: 7, Note: hostile, CreatedAt: signedIn},
			Version:   2,
			lines:     []ledger.StocktakeLine{{LineNo: 1, SKU: "LMP", Name: hostile, Expected: 5, Counted: 8, Change: 3}},
		},
	}, want: []string{
		"v2 of stocktake #0007 · Invend", `href="/stocktakes"`, "menu-active", `<a href="/stocktakes/7/history">History</a>`,
		"version 2 of 3", `<p class="text-sm">Version 2</p>`, "Cost re-calculated", "Unit cost changed", "Expected 5", `rel="prev"`,
		`rel="next"`,
	}},
	{name: "sale voided", page: salePage{
		viewer: viewer{Username: "root"}, Is58: true,
		Sale: ledger.Sale{ID: 8, CreatedAt: signedIn, VoidedAt: signedIn},
	}, want: []string{"Voided", `href="/static/receipt-print-58.`}},
	{name: "sale with a refusal", page: salePage{
		viewer: viewer{Username: "root"},
		Sale:   ledger.Sale{ID: 9, CreatedAt: signedIn},
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{toastStack, `href="/sales/9/edit"`, `action="/sales/9/void"`}},
	{name: "sale void to confirm", page: purchaseConfirmPage{
		viewer: viewer{Username: "root"},
		SaleID: 7, IsVoid: true, Action: "/sales/7/void",
		Sent:     []sentField{{Name: "version", Value: "3"}},
		Sales:    []ledger.PreviewSale{{SaleID: 3, At: signedIn, Old: 2114, New: 2000}},
		AllSales: 1, Page: 1, Pages: 1,
	}, want: []string{
		"Void sale #0007 · Invend", `action="/sales/7/void"`, "<li>Void</li>", " re-costs 1 later sale.",
		`href="/sales/7" class="btn btn-sm">Cancel</a>`, `<li><a href="/sales">Sales</a></li>`,
	}},
	{name: "sale void of refunds to confirm", page: purchaseConfirmPage{
		viewer: viewer{Username: "root"},
		SaleID: 7, IsVoid: true, Action: "/sales/7/void",
		Sent:    []sentField{{Name: "version", Value: "3"}},
		Refunds: []int64{3, 4}, Page: 1, Pages: 1,
		Header:      docHeader{Kind: "Sale", Number: "#0007", At: signedIn},
		RelatedRows: []docRelatedRow{{Number: "#0003", Href: "/sales/7/refunds/3", At: signedIn}, {Number: "#0004", Href: "/sales/7/refunds/4", At: signedIn}},
	}, want: []string{
		"Void sale #0007 · Invend", "re-costs no sale.", "Confirm voids",
		`href="/sales/7/refunds/3" class="link">Refund&nbsp;#0003</a>`, `href="/sales/7/refunds/4" class="link">Refund&nbsp;#0004</a>`,
	}},
	{name: "refund void to confirm", page: purchaseConfirmPage{
		viewer: viewer{Username: "root"},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		SaleID: 7, RefundID: 3, IsVoid: true, Action: "/sales/7/refunds/3/void",
		Sent:     []sentField{{Name: "version", Value: "2"}},
		Sales:    []ledger.PreviewSale{{SaleID: 8, At: signedIn, Old: 2114, New: 2115}},
		AllSales: 1, Page: 1, Pages: 1,
	}, want: []string{
		"Void refund #0003 · Invend", `action="/sales/7/refunds/3/void"`, `<li><a href="/sales/7">Sale #0007</a></li>`,
		"<li><a href=\"/sales/7/refunds/3\">Refund #0003</a></li>", " re-costs 1 later sale.",
	}},
	{name: "edit refund", page: refundFormPage{
		viewer: viewer{Username: hostile}, SaleID: 7, RefundID: 3, Version: 2, Note: hostile,
		Lines:   []refundFormLine{{LineNo: 1, SKU: hostile, Name: hostile, Unit: "pcs", Left: 3, Quantity: "2"}, {LineNo: 2, SKU: "OLD", Name: "Old lamp", Unit: "pcs", Left: 2, IsArchived: true, Quantity: "1", isHeld: true}},
		Reasons: map[string]string{},
	}, want: []string{
		"Edit refund #0003 · Invend", `action="/sales/7/refunds/3/edit"`, `name="version" value="2"`, `name="quantity_2" value="1"`, ` readonly`,
		`<li><a href="/sales/7/refunds/3">Refund #0003</a></li>`, "<li>Edit</li>", "Save changes",
	}},
	{name: "sale with refunds", page: salePage{
		viewer: viewer{Username: "root"},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Sale: ledger.Sale{
			ID: 7, CreatedAt: signedIn, Total: 3000,
			Lines: []ledger.SaleLine{{LineNo: 1, ItemID: 4, ItemSKU: "LMP", ItemName: hostile, ItemUnit: "pcs", Quantity: 3, Refunded: 1, UnitPrice: 1000}},
		},
		Refunds: []ledger.RefundRow{
			{ID: 3, SaleID: 7, Units: 1, CreatedAt: signedIn},
			{ID: 4, SaleID: 7, Units: 2, CreatedAt: signedIn, VoidedAt: signedIn},
		},
	}, want: []string{
		`href="/sales/7/refunds/new" class="btn btn-sm btn-soft btn-primary">Refund</a>`, `refunded, net 2`, "Refunded (USD)", "<bdi>$</bdi>&nbsp;10.00", "<bdi>$</bdi>&nbsp;20.00",
		`href="/sales/7/refunds/3" class="link">Refund&nbsp;#0003</a>`, `href="/sales/7/refunds/4" class="link">Refund&nbsp;#0004</a>`,
		`<section aria-labelledby="receipt-related-title">`, `<span>Refund&nbsp;#0004</span>`, `<span>Voided</span>`,
	}},
	{name: "refund", page: refundPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Refund: ledger.Refund{ID: 3, SaleID: 7, Note: hostile, MadeByName: hostile, CreatedAt: signedIn, VoidedAt: signedIn},
		Lines:  []refundLine{{SKU: hostile, Name: hostile, Unit: "pcs", Quantity: 2, UnitPrice: 1000, Amount: 2000}},
		Total:  2000,
	}, want: []string{
		"Refund #0003 · Invend", `href="/sales"`, "menu-active", `<li><a href="/sales/7">Sale #0007</a></li>`, "<li>Refund #0003</li>",
		`aria-label="Refund #0003"`, `receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`, `id="receipt-print"`, "Voided", `<bdi dir="auto">&#34;&gt;&lt;script&gt;`, "<bdi>$</bdi>&nbsp;10.00", "<bdi>$</bdi>&nbsp;20.00",
		`datetime="2026-03-01T09:30:00Z"`,
	}},
	{name: "new refund", page: refundFormPage{
		viewer: viewer{Username: hostile}, SaleID: 7, Key: "0123456789abcdef0123456789abcdef", Note: hostile,
		Lines: []refundFormLine{
			{
				LineNo: 1, SKU: hostile, Name: hostile, Unit: "pcs", Left: 3, Quantity: "9",
				Reason: []messagePart{{Text: "Stock would go over its limit on "}, {At: signedIn}, {Text: "."}},
			},
			{LineNo: 2, SKU: "OLD", Name: "Old lamp", Unit: "pcs", Left: 2, IsArchived: true, Quantity: "0"},
		},
		Reasons: map[string]string{"note": "Too long.", "lines": "Too many."},
		Toasts:  []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"New refund · Invend", `action="/sales/7/refunds/new"`, `value="0123456789abcdef0123456789abcdef"`, `name="quantity_1" value="9" min="0" max="3"`,
		`data-line-reason>Stock would go over its limit on <time datetime="2026-03-01T09:30:00Z">`, "This item is archived.", ` disabled`,
		`id="note-error"`, `<li><a href="/sales/7">Sale #0007</a></li>`, "<li>New refund</li>", toastStack,
	}},
	{name: "new refund to confirm", page: purchaseConfirmPage{
		viewer: viewer{Username: "root"},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		SaleID: 7, IsRefund: true, Action: "/sales/7/refunds/new",
		Sent:     []sentField{{Name: "quantity_1", Value: "2"}},
		Sales:    []ledger.PreviewSale{{SaleID: 3, At: signedIn, Old: 2114, New: 2115}},
		AllSales: 1, Page: 1, Pages: 1,
	}, want: []string{
		"Refund sale #0007 · Invend", `action="/sales/7/refunds/new"`, `<input type="hidden" name="quantity_1" value="2">`, "<li>Refund</li>",
		" re-costs 1 later sale.", "&nbsp;21.14</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;21.15</span>", `name="cancel" value="1"`,
	}},
	{name: "purchase with returns", page: purchasePage{
		viewer: viewer{Username: "root"},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Purchase: ledger.Purchase{
			ID: 7, CreatedAt: signedIn,
			Lines: []ledger.Line{{LineNo: 1, ItemID: 4, ItemSKU: "LMP", ItemName: hostile, ItemUnit: "pcs", Quantity: 3, Returned: 1, UnitCost: 1000}},
		},
		Returns: []ledger.PurchaseReturnRow{
			{ID: 3, PurchaseID: 7, Units: 1, Total: 1000, CreatedAt: signedIn},
			{ID: 4, PurchaseID: 7, Units: 2, Total: 2000, CreatedAt: signedIn, VoidedAt: signedIn},
		},
		ReturnLines: map[int64][]purchaseReturnLine{
			3: {{SKU: "LMP", Name: "Desk lamp", Unit: "pcs", Quantity: 1}},
			4: {{SKU: "LMP", Name: "Desk lamp", Unit: "pcs", Quantity: 2}},
		},
	}, want: []string{
		`href="/purchases/7/returns/new" class="btn btn-sm btn-soft btn-primary">Return</a>`, `returned, net 2`, "Returned (USD)", "<bdi>$</bdi>&nbsp;10.00", "<bdi>$</bdi>&nbsp;20.00",
		`href="/purchases/7/returns/3" class="link">Return&nbsp;#0003</a>`, `<tr class="opacity-60"><td><a href="/purchases/7/returns/4" class="link">Return&nbsp;#0004</a>`,
		`<bdi dir="auto">Desk lamp</bdi> <span class="whitespace-nowrap tabular-nums [&_span]:whitespace-nowrap [&_span]:wrap-normal">1&nbsp;<span`, `<bdi dir="auto">Desk lamp</bdi> <span class="whitespace-nowrap tabular-nums [&_span]:whitespace-nowrap [&_span]:wrap-normal">2&nbsp;<span`,
	}},
	{name: "purchase return", page: purchaseReturnPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Return: ledger.PurchaseReturn{ID: 3, PurchaseID: 7, Note: hostile, MadeByName: hostile, CreatedAt: signedIn, VoidedAt: signedIn},
		Lines:  []purchaseReturnLine{{SKU: hostile, Name: hostile, Unit: "pcs", Quantity: 2, UnitCost: 1000, Amount: 2000}},
		Total:  2000,
	}, want: []string{
		"Return #0003 · Invend", `href="/purchases"`, "menu-active", `<li><a href="/purchases/7">Purchase #0007</a></li>`, "<li>Return #0003</li>",
		`aria-label="Return #0003"`, `receipt-brand hidden print:block text-2xl font-bold">Invend</h2>`, `id="receipt-print"`, "Voided", `<bdi dir="auto">&#34;&gt;&lt;script&gt;`, "<bdi>$</bdi>&nbsp;10.00", "<bdi>$</bdi>&nbsp;20.00",
		`datetime="2026-03-01T09:30:00Z"`,
	}},
	{name: "purchase return to change", page: purchaseReturnPage{
		viewer: viewer{Username: "root"},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Return: ledger.PurchaseReturn{ID: 3, PurchaseID: 7, Version: 2, CreatedAt: signedIn},
	}, want: []string{
		`<a href="/purchases/7/returns/3/edit" class="btn btn-sm">Edit</a>`, `command="show-modal" commandfor="confirm-void"`,
		`action="/purchases/7/returns/3/void"`, `<input type="hidden" name="version" value="2">`, "Void return #0003",
	}},
	{name: "purchase return voided with its purchase", page: purchaseReturnPage{
		viewer: viewer{Username: "root"},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Return: ledger.PurchaseReturn{ID: 3, PurchaseID: 7, CreatedAt: signedIn, VoidedAt: signedIn}, PurchaseVoidedAt: signedIn, VoidedWithPurchase: true,
	}, want: []string{"Voided with its purchase", `href="/purchases/7" class="link">Purchase #0007</a>`}},
	{name: "purchase void of returns to confirm", page: purchaseConfirmPage{
		viewer:     viewer{Username: "root"},
		PurchaseID: 7, IsVoid: true, Action: "/purchases/7/void",
		Sent:    []sentField{{Name: "version", Value: "3"}},
		Returns: []int64{3, 4}, Page: 1, Pages: 1,
		Header:      docHeader{Kind: "Purchase", Number: "#0007", At: signedIn},
		RelatedRows: []docRelatedRow{{Number: "#0003", Href: "/purchases/7/returns/3", At: signedIn}, {Number: "#0004", Href: "/purchases/7/returns/4", At: signedIn}},
	}, want: []string{
		"Void purchase #0007 · Invend", "re-costs no sale.", "Confirm voids",
		`href="/purchases/7/returns/3" class="link">Return&nbsp;#0003</a>`, `href="/purchases/7/returns/4" class="link">Return&nbsp;#0004</a>`,
	}},
	{name: "return void to confirm", page: purchaseConfirmPage{
		viewer:     viewer{Username: "root"},
		prices:     prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		PurchaseID: 7, ReturnID: 3, IsVoid: true, Action: "/purchases/7/returns/3/void",
		Sent:     []sentField{{Name: "version", Value: "2"}},
		Sales:    []ledger.PreviewSale{{SaleID: 8, At: signedIn, Old: 2114, New: 2115}},
		AllSales: 1, Page: 1, Pages: 1,
	}, want: []string{
		"Void return #0003 · Invend", `action="/purchases/7/returns/3/void"`, `<li><a href="/purchases/7">Purchase #0007</a></li>`,
		"<li><a href=\"/purchases/7/returns/3\">Return #0003</a></li>", " re-costs 1 later sale.",
	}},
	{name: "edit return", page: purchaseReturnFormPage{
		viewer: viewer{Username: hostile}, PurchaseID: 7, ReturnID: 3, Version: 2, Note: hostile,
		Lines:   []purchaseReturnFormLine{{LineNo: 1, SKU: hostile, Name: hostile, Unit: "pcs", Left: 3, Quantity: "2"}, {LineNo: 2, SKU: "OLD", Name: "Old lamp", Unit: "pcs", Left: 2, IsArchived: true, Quantity: "1", isHeld: true}},
		Reasons: map[string]string{},
	}, want: []string{
		"Edit return #0003 · Invend", `action="/purchases/7/returns/3/edit"`, `name="version" value="2"`, `name="quantity_2" value="1"`, ` readonly`,
		`<li><a href="/purchases/7/returns/3">Return #0003</a></li>`, "<li>Edit</li>", "Save changes",
	}},
	{name: "new return", page: purchaseReturnFormPage{
		viewer: viewer{Username: hostile}, PurchaseID: 7, Key: "0123456789abcdef0123456789abcdef", Note: hostile,
		Lines: []purchaseReturnFormLine{
			{
				LineNo: 1, SKU: hostile, Name: hostile, Unit: "pcs", Left: 3, Quantity: "9",
				Reason: []messagePart{{Text: "Stock would fall to −2 pcs on "}, {At: signedIn}, {Text: "."}},
			},
			{LineNo: 2, SKU: "OLD", Name: "Old lamp", Unit: "pcs", Left: 2, IsArchived: true, Quantity: "0"},
		},
		Reasons: map[string]string{"note": "Too long.", "lines": "Too many."},
		Toasts:  []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"New return · Invend", `action="/purchases/7/returns/new"`, `value="0123456789abcdef0123456789abcdef"`, `name="quantity_1" value="9" min="0" max="3"`,
		`data-line-reason>Stock would fall to −2 pcs on <time datetime="2026-03-01T09:30:00Z">`, "This item is archived.", ` disabled`,
		`id="note-error"`, `<li><a href="/purchases/7">Purchase #0007</a></li>`, "<li>New return</li>", toastStack,
	}},
	{name: "new return to confirm", page: purchaseConfirmPage{
		viewer:     viewer{Username: "root"},
		prices:     prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		PurchaseID: 7, IsReturn: true, Action: "/purchases/7/returns/new",
		Sent:     []sentField{{Name: "quantity_1", Value: "2"}},
		Sales:    []ledger.PreviewSale{{SaleID: 3, At: signedIn, Old: 2114, New: 2115}},
		AllSales: 1, Page: 1, Pages: 1,
	}, want: []string{
		"Return to supplier from purchase #0007 · Invend", `action="/purchases/7/returns/new"`, `<input type="hidden" name="quantity_1" value="2">`,
		"<li>Return</li>", " re-costs 1 later sale.", "&nbsp;21.14</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;21.15</span>", `name="cancel" value="1"`,
	}},
	{name: "purchase history", page: documentHistoryPage{
		viewer: viewer{Username: hostile},
		Doc:    document{documentKind: purchaseDocs, ID: 7},
		Latest: 2,
		Rows: []documentRow{{
			feedRow: feedRow{
				Key: "v2", At: signedIn, Kind: feedKindVersion, ViewHref: "/purchases/7/history/2",
				VersionTile: &versionTile{Version: 2, Anchor: "v2", Href: "/purchases/7/history/2", Tone: toneEdit},
				Verb:        []sentencePart{{Text: "Edited by "}, {Text: hostile, Truncate: true}}, Via: "Session", ShowVia: true,
				Changes: []fieldChange{{Label: "Supplier", Kind: changeInline, Old: hostile, New: "Acme"}}, ChangesFrom: 1,
			},
			VoidedAt: signedIn,
			Lines: []lineChangeRow{{
				Title: "Changed", SKU: hostile, Name: hostile, Unit: "pcs",
				Fields: []fieldChange{{Label: "Quantity", Kind: changeInline, Old: "3 pcs", New: "4 pcs"}},
			}},
		}},
		Pager: pager{Table: "history", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
	}, want: []string{
		"History of purchase #0007 · Invend", `href="/purchases"`, "menu-active", `<li><a href="/purchases/7">Purchase #0007</a></li>`, "<li>History</li>",
		`id="table-history"`, `<li id="v2"`, `<span class="font-semibold">Edited</span> by `, `<bdi dir="auto">&#34;&gt;&lt;script&gt;`, ">Session</span>",
		`<span class="font-medium">Voided</span> <time datetime="2026-03-01T09:30:00Z"`, "Changes from v1",
		`href="/purchases/7/history/2" class="link link-hover shrink-0 whitespace-nowrap text-sm">View version`,
	}},
	{name: "waste history", page: documentHistoryPage{
		viewer: viewer{Username: "root", IsRoot: true},
		Doc:    document{documentKind: wasteDocs, ID: 7},
		Latest: 2,
		Rows: []documentRow{{
			feedRow: feedRow{
				Key: "v2", At: signedIn, Kind: feedKindVersion, ViewHref: "/waste/7/history/2",
				VersionTile: &versionTile{Version: 2, Anchor: "v2", Href: "/waste/7/history/2", Tone: toneEdit},
				Verb:        []sentencePart{{Text: "Edited by "}, {Text: "root"}}, Via: "Session", ShowVia: true,
			},
			VoidedAt: signedIn,
		}},
		Pager: pager{Table: "history", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
	}, want: []string{
		"History of waste #0007 · Invend", `href="/waste"`, `<li><a href="/waste/7">Waste #0007</a></li>`, "<li>History</li>",
		`<li id="v2"`, `<span class="font-medium">Voided</span> <time datetime="2026-03-01T09:30:00Z"`, `data-time="clock"`,
	}},
	{name: "stocktake history", page: documentHistoryPage{
		viewer: viewer{Username: "root", IsRoot: true},
		Doc:    document{documentKind: stocktakeDocs, ID: 7},
		Latest: 2,
		Rows: []documentRow{{
			feedRow: feedRow{
				Key: "v2", At: signedIn, Kind: feedKindVersion, ViewHref: "/stocktakes/7/history/2",
				VersionTile: &versionTile{Version: 2, Anchor: "v2", Href: "/stocktakes/7/history/2", Tone: toneEdit},
				Verb:        []sentencePart{{Text: "Edited by "}, {Text: "root"}}, Via: "Session", ShowVia: true,
			},
			VoidedAt: signedIn,
		}},
		Pager: pager{Table: "history", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
	}, want: []string{
		"History of stocktake #0007 · Invend", `href="/stocktakes"`, "<li>History</li>",
		`<li id="v2"`, `<span class="font-medium">Voided</span> <time datetime="2026-03-01T09:30:00Z"`, `data-time="clock"`,
	}},
	{name: "sale version", page: documentVersionPage{
		viewer: viewer{Username: hostile},
		Doc:    document{documentKind: saleDocs, ID: 7},
		Number: 2, Latest: 3,
		Row: documentRow{
			feedRow: feedRow{
				Key: "v2", At: signedIn, Kind: feedKindVersion, ChangesFrom: 1,
				Verb: []sentencePart{{Text: "Re-cost by the edit of "}, {Text: "Purchase #0002", Href: "/purchases/2/history/2"}},
			},
			Lines: []lineChangeRow{{Title: "Changed", SKU: "LMP", Name: hostile, Fields: []fieldChange{}, CostChanged: true}},
		},
		PrevHref: "/sales/7/history/1", NextHref: "/sales/7/history/3", HistoryHref: "/sales/7/history#v2",
		Sale: &saleReceipt{
			prices:  prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
			Sale:    ledger.Sale{ID: 7, Client: hostile, CreatedAt: signedIn, Total: 3000, Lines: []ledger.SaleLine{{LineNo: 1, ItemSKU: "LMP", ItemName: hostile, Quantity: 2, UnitPrice: 1500}}},
			Version: 2,
		},
		Is58: true,
	}, want: []string{
		"v2 of sale #0007 · Invend", `href="/sales"`, "menu-active", `<a href="/sales/7/history">History</a>`, "version 2 of 3",
		`<p class="text-sm">Version 2</p>`, `<a href="/purchases/2/history/2" class="link link-hover font-medium">Purchase #0002</a>`,
		"Cost re-calculated", `rel="prev"`, `rel="next"`, `href="/sales/7/history#v2"`, `href="/static/receipt-print-58.`,
	}},
	{name: "purchase version, the first", page: documentVersionPage{
		viewer: viewer{Username: "root"},
		Doc:    document{documentKind: purchaseDocs, ID: 8},
		Number: 1, Latest: 1,
		Row:      documentRow{feedRow: feedRow{Key: "v1", At: signedIn, Kind: feedKindVersion, Created: true}},
		Purchase: &purchaseReceipt{Purchase: ledger.Purchase{ID: 8, CreatedAt: signedIn, VoidedAt: signedIn}, Version: 1},
	}, want: []string{"This is the current version", "First version", "Voided", "Nothing was changed.", "Previous</button>"}},
	{name: "new purchase", page: purchaseFormPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Fields: purchaseFields{Supplier: hostile, Reference: hostile, Note: hostile},
		Lines: []cartLine{
			{ItemText: "4", Quantity: "3", Cost: hostile, SKU: hostile, Name: hostile, Unit: hostile, OnHand: 2, Value: 300, IsKnown: true, IsArchived: true, Reason: []messagePart{{Text: hostile}}},
			{ItemText: hostile, Quantity: "1", Cost: "1.00"},
		},
		Reasons:   map[string]string{"supplier": hostile, "reference": hostile, "note": hostile, "lines": hostile},
		Suppliers: []string{hostile}, Key: hostile,
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"New purchase · Invend", `href="/purchases"`, "menu-active", `action="/purchases/new"`, `data-purchase-form`, `data-lookup-url="/purchases/new/lookup"`,
		`data-currency-code="USD"`, `data-currency-symbol="$"`, `data-currency-exponent="2"`, `data-picker="text"`, `<datalist id="supplier-suggestions">`,
		`aria-describedby="supplier-error"`, `aria-describedby="reference-error"`, `aria-describedby="note-error"`, `id="cart-error"`,
		`name="line_item[]" value="4"`, `name="line_quantity[]" value="3"`, `data-stock-quantity="2"`, `data-stock-value="300"`, `data-archived`, `data-line-reason`,
		`Unknown item <bdi dir="auto">&#34;&gt;&lt;script&gt;`, `<template id="cart-line-template">`, `<dialog id="scan-dialog"`, `data-zxing-src="/static/zxing.min.`, `command="close" commandfor="scan-dialog"`,
		"<bdi dir=\"auto\">&#34;&gt;&lt;script&gt;", toastStack,
	}},
	{name: "edit purchase", page: purchaseFormPage{
		viewer:     viewer{Username: hostile},
		prices:     prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		PurchaseID: 7, Version: 3,
		Fields: purchaseFields{Supplier: hostile, Reference: hostile, Note: hostile},
		Lines: []cartLine{
			{ItemText: "4", Quantity: "3", Cost: "10.00", SKU: hostile, Name: hostile, Unit: hostile, OnHand: 7, Value: 7400, IsKnown: true, Average: "10.57", Reason: []messagePart{{Text: hostile}}},
		},
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"Edit purchase #0007 · Invend", `action="/purchases/7/edit"`, `data-average-now`, `name="version" value="3"`, `href="/purchases/7">Purchase #0007</a>`,
		`before:content-[attr(data-label)]">10.57</p>`, `data-submit>Save changes`, `href="/purchases/7" class="btn btn-ghost w-full">Cancel`, toastStack,
	}},
	{name: "edit purchase short of stock", page: purchaseFormPage{
		viewer:     viewer{Username: "root"},
		prices:     prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		PurchaseID: 7, Version: 3,
		Lines: []cartLine{
			{ItemText: "4", Quantity: "3", Cost: "10.00", SKU: "LMP", Name: "Desk lamp", IsKnown: true, Reason: []messagePart{{Text: "Stock would fall to −1 pcs on "}, {At: signedIn}, {Text: "."}}},
		},
		Toasts: []toast{{Text: purchaseNotSaved, Parts: []messagePart{{Text: " " + hostile + ": stock would fall to −2 pcs on "}, {At: signedIn}, {Text: "."}}, IsError: true}},
	}, want: []string{
		`data-line-reason>Stock would fall to −1 pcs on <time datetime="2026-03-01T09:30:00Z">1 Mar 2026, 09:30 UTC</time>.</p>`,
		`: stock would fall to −2 pcs on <time datetime="2026-03-01T09:30:00Z">1 Mar 2026, 09:30 UTC</time>.</span>`, toastStack,
	}},
	{name: "purchase edit to confirm", page: purchaseConfirmPage{
		viewer:     viewer{Username: hostile},
		prices:     prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		PurchaseID: 7, Action: "/purchases/7/edit",
		Sent:  []sentField{{Name: "supplier", Value: hostile}, {Name: "version", Value: "3"}},
		Sales: []ledger.PreviewSale{{SaleID: 3, At: signedIn, Old: 2114, New: 2229}},
		Items: []ledger.PreviewItem{
			{ItemID: 4, SKU: hostile, Name: hostile, Now: costing.Stock{Quantity: 2, Value: 2229}, After: costing.Stock{}},
		},
		AllSales: 41, Page: 2, Pages: 3,
	}, want: []string{
		"Edit purchase #0007 · Invend", `action="/purchases/7/edit"`, `<input type="hidden" name="supplier" value="&#34;&gt;&lt;script&gt;`,
		`<input type="hidden" name="version" value="3">`, `href="/sales/3" class="link">Sale&nbsp;#0003</a>`, `datetime="2026-03-01T09:30:00Z"`,
		"&nbsp;21.14</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;22.29</span>", `<span class="whitespace-nowrap"><bdi>$</bdi>&nbsp;11.15</span> &rarr; none`, "Showing 21–21 of 41",
		`name="page" value="1"`, `name="page" value="3"`, `name="cancel" value="1"`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	}},
	{name: "new purchase, no currency", page: purchaseFormPage{
		viewer: viewer{Username: "root", IsRoot: true}, NeedsCurrency: true, Key: "0123456789abcdef0123456789abcdef",
	}, want: []string{"No currency is set", `href="/currency"`, `data-submit disabled`, `value="0123456789abcdef0123456789abcdef"`, "This page needs script"}},
	{name: "new sale", page: saleFormPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Fields: saleFields{Client: hostile, Reference: hostile, Note: hostile},
		Lines: []cartLine{
			{ItemText: "4", Quantity: "3", Cost: hostile, SKU: hostile, Name: hostile, Unit: hostile, OnHand: 2, IsKnown: true, IsArchived: true, Reason: []messagePart{{Text: hostile}}},
			{ItemText: hostile, Quantity: "1", Cost: "1.00"},
		},
		Reasons: map[string]string{"client": hostile, "reference": hostile, "note": hostile, "lines": hostile},
		Clients: []string{hostile}, Key: hostile,
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"New sale · Invend", `href="/sales"`, "menu-active", `action="/sales/new"`, `data-sale-form`, `data-lookup-url="/sales/new/lookup"`,
		`data-currency-code="USD"`, `data-currency-symbol="$"`, `data-currency-exponent="2"`, `data-picker="text"`, `<datalist id="client-suggestions">`,
		`aria-describedby="client-error"`, `aria-describedby="reference-error"`, `aria-describedby="note-error"`, `id="cart-error"`,
		`name="line_item[]" value="4"`, `name="line_quantity[]" value="3"`, `data-stock-quantity="2"`, `data-line-stock`, `data-line-reason`,
		`Unknown item <bdi dir="auto">&#34;&gt;&lt;script&gt;`, `<template id="cart-line-template">`, `<dialog id="scan-dialog"`, `data-zxing-src="/static/zxing.min.`, `command="close" commandfor="scan-dialog"`,
		"<bdi dir=\"auto\">&#34;&gt;&lt;script&gt;", toastStack,
	}},
	{name: "edit sale", page: saleFormPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		SaleID: 7, Version: 3,
		Fields: saleFields{Client: hostile, Reference: hostile, Note: hostile},
		Lines: []cartLine{
			{ItemText: "4", Quantity: "3", Cost: "10.00", SKU: hostile, Name: hostile, Unit: hostile, OnHand: 7, IsKnown: true, IsUpTo: true, Reason: []messagePart{{Text: hostile}}},
		},
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"Edit sale #0007 · Invend", `action="/sales/7/edit"`, `data-sale-form`, `name="version" value="3"`, `href="/sales/7">Sale #0007</a>`,
		`data-submit>Save changes`, `href="/sales/7" class="btn btn-ghost w-full">Cancel`, `data-up-to`, `data-lookup-url="/sales/7/edit/lookup"`, `Most you can sell: 7&nbsp;`, toastStack,
	}},
	{name: "edit sale short of stock", page: saleFormPage{
		viewer: viewer{Username: "root"},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		SaleID: 7, Version: 3,
		Lines: []cartLine{
			{ItemText: "4", Quantity: "3", Cost: "10.00", SKU: "LMP", Name: "Desk lamp", IsKnown: true, Reason: []messagePart{{Text: "Stock would fall to −1 pcs on "}, {At: signedIn}, {Text: "."}}},
		},
		Toasts: []toast{{Text: saleNotSaved, Parts: []messagePart{{Text: " " + hostile + ": stock would fall to −2 pcs on "}, {At: signedIn}, {Text: "."}}, IsError: true}},
	}, want: []string{
		`data-line-reason>Stock would fall to −1 pcs on <time datetime="2026-03-01T09:30:00Z">1 Mar 2026, 09:30 UTC</time>.</p>`,
		`: stock would fall to −2 pcs on <time datetime="2026-03-01T09:30:00Z">1 Mar 2026, 09:30 UTC</time>.</span>`, toastStack,
	}},
	{name: "sale edit to confirm", page: purchaseConfirmPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		SaleID: 7, Action: "/sales/7/edit",
		Sent:  []sentField{{Name: "client", Value: hostile}, {Name: "version", Value: "3"}},
		Sales: []ledger.PreviewSale{{SaleID: 3, At: signedIn, Old: 2114, New: 2229}},
		Items: []ledger.PreviewItem{
			{ItemID: 4, SKU: hostile, Name: hostile, Now: costing.Stock{Quantity: 2, Value: 2229}, After: costing.Stock{}},
		},
		AllSales: 1, Page: 1, Pages: 1,
	}, want: []string{
		"Edit sale #0007 · Invend", `action="/sales/7/edit"`, `<input type="hidden" name="client" value="&#34;&gt;&lt;script&gt;`,
		`<li><a href="/sales/7">Sale #0007</a></li>`, "<li>Edit</li>", `href="/sales/3" class="link">Sale&nbsp;#0003</a>`,
		"&nbsp;21.14</span> &rarr; <span class=\"whitespace-nowrap font-semibold\"><bdi>$</bdi>&nbsp;22.29</span>", `name="cancel" value="1"`, `name="confirm" value="1" class="btn btn-sm btn-primary">Confirm`,
	}},
	{name: "new sale, no currency", page: saleFormPage{
		viewer: viewer{Username: "root", IsRoot: true}, NeedsCurrency: true, Key: "0123456789abcdef0123456789abcdef",
	}, want: []string{"No currency is set", `href="/currency"`, `data-submit disabled`, `value="0123456789abcdef0123456789abcdef"`, "This page needs script"}},
	{name: "item", page: itemPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Item: catalog.Item{
			ID: 4, SKU: hostile, Name: hostile, Description: "First line\nSecond line", Unit: "box", Category: "Lamps",
			Tags: []string{hostile, "warm"}, SellingPrice: new(int64(1250)), HasImage: true, Version: 3, CreatedAt: signedIn, UpdatedAt: signedIn,
		},
		Toasts: []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		`href="/items"`, "menu-active", `href="/items/4/edit"`, `action="/items/4/archive"`, `<img src="/items/4/image"`,
		`action="/items/4/image"`, `enctype="multipart/form-data"`, `accept="image/png,image/jpeg,image/webp"`, `name="version" value="3"`,
		`action="/items/4/image/remove"`, "<bdi>$</bdi>&nbsp;12.50", `whitespace-pre-line`, "First line\nSecond line", ">warm</span>", "box", "Lamps", toastStack,
	}},
	{name: "item archived", page: itemPage{
		viewer: viewer{Username: "clerk"},
		Item:   catalog.Item{ID: 6, SKU: "OLD-1", Name: "Old lamp", Tags: []string{}, Version: 2, ArchivedAt: signedIn, CreatedAt: signedIn, UpdatedAt: signedIn},
	}, want: []string{`action="/items/6/unarchive"`, `<span class="badge badge-neutral badge-soft align-middle ml-1">archived</span>`, "No image yet", `<h1 class="text-xl font-bold truncate">Items</h1>`}},
	{name: "item with no image", page: itemPage{
		viewer: viewer{Username: "clerk"},
		Item:   catalog.Item{ID: 8, SKU: "BLB", Name: "Bulb", Tags: []string{}, Version: 1, CreatedAt: signedIn, UpdatedAt: signedIn},
	}, want: []string{`action="/items/8/image"`, ">Upload image<", "No image yet"}},
	{name: "item history", page: itemHistoryPage{
		viewer: viewer{Username: hostile}, ItemID: feedItem, Name: hostile, SKU: hostile, Latest: 3, LastChanged: "3 min ago",
		Feed:  feedList{Label: "Versions, newest first", Rows: historySampleRows()},
		Pager: pager{Table: "history", Page: 1, Last: 1, Total: 3, From: 1, To: 3},
	}, want: []string{
		"History of &#34;&gt;&lt;script&gt;", `href="/items"`, "menu-active", `href="/items/42"`, `<li>History</li>`, `id="table-history"`,
		`aria-label="Versions, newest first"`, `<li id="v3"`, `<li id="v1"`, "Changes from v2", "Who and how weren't recorded",
		"Created with", `href="/items/42/history/3"`, "View version", "Showing 1–3 of 3", "3</span> versions", "last changed 3 min ago",
	}},
	{name: "item history, never changed", page: itemHistoryPage{
		viewer: viewer{Username: "clerk"}, ItemID: feedItem, Name: "Mug", SKU: "NEW-1", Latest: 1, LastChanged: "2 min ago",
		Feed:  feedList{Label: "Versions, newest first", Rows: historySampleRows()[2:]},
		Pager: pager{Table: "history", Page: 1, Last: 1, Total: 1, From: 1, To: 1},
	}, want: []string{"This item has never been changed", "created 2 min ago", "Created with"}},
	{name: "item version", page: versionSample(2, 3), want: []string{
		"v2 of &#34;&gt;&lt;script&gt;", "You are viewing", "version 2 of 3", "Go to the current version", `rel="prev"`, `rel="next"`,
		`href="/items/42/history#v2"`, `<a href="/images/22" target="_blank" rel="noopener"`, "Changes from <span class=\"font-mono\">v1</span>",
		"<bdi>$</bdi>&nbsp;12.50", "Tags (2)", `<bdi dir="auto">steel</bdi>`, "<template data-feed-more-template>",
	}},
	{name: "item version, the first and current", page: versionSample(1, 1), want: []string{
		"This is the current version", "Open the item", "First version", "This is version 1", "Previous</button>",
	}},
	{name: "new item", page: itemFormPage{
		viewer: viewer{Username: hostile},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: hostile}},
		Fields: itemFields{SKU: hostile, Name: hostile, Description: hostile, Unit: hostile, Category: "Lamps", Tags: hostile, Price: hostile},
		Reasons: map[string]string{
			catalog.FieldSKU: hostile, catalog.FieldName: "a name is required", catalog.FieldDescription: "too long",
			catalog.FieldUnit: "bad unit", catalog.FieldCategory: "bad category", catalog.FieldTags: "bad tag", catalog.FieldSellingPrice: "bad price",
		},
		Categories:     []string{"Bulbs", "Lamps"},
		Units:          []string{"box"},
		TagSuggestions: []string{hostile, "warm"},
		Toasts:         []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"New item · Invend", `href="/items"`, "menu-active", `action="/items/new"`, `enctype="multipart/form-data"`,
		`name="image" accept="image/png,image/jpeg,image/webp" data-max-bytes="512000"`, `name="sku"`, `name="name"`,
		`name="description"`, `name="tags"`, `name="new_category"`, `name="new_unit"`, `<option value="Lamps" selected>Lamps</option>`,
		`<option value="Bulbs">Bulbs</option>`, `<option value="box">box</option>`, `<span class="label font-mono">USD</span>`, "In USD, e.g. 12.50.",
		`name="selling_price" value="&#34;&gt;&lt;script&gt;`, `inputmode="decimal"`, `placeholder="12.50"`,
		`aria-describedby="sku-error"`, `<p id="sku-error" class="text-xs text-error">&#34;&gt;&lt;script&gt;`,
		`<p id="price-error" class="text-xs text-error">bad price</p>`, `<p id="tags-error" class="text-xs text-error">bad tag</p>`, toastStack,
		`data-combobox hidden`, `aria-controls="category-options"`, `aria-controls="unit-options"`, `data-tags-box hidden`,
		`placeholder="No category" class="input w-full pr-9 cursor-pointer placeholder:text-base-content`, `<div class="breadcrumbs text-sm mb-5">`,
		`list="tag-suggestions"`, `<datalist id="tag-suggestions"><option value="&#34;&gt;&lt;script&gt;`, `<option value="warm"></option></datalist>`,
		`<label for="image" data-image-drop`, `data-image-preview`, `required autofocus`, `<span data-submit-busy hidden`, `<span data-submit-keys hidden`,
	}},
	{name: "edit item", page: itemFormPage{
		viewer:   viewer{Username: "clerk"},
		prices:   prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		ItemID:   4,
		ItemName: hostile,
		ItemSKU:  "LMP-1",
		Version:  3,
		Fields:   itemFields{SKU: "LMP-1", Name: "Desk lamp", Unit: "box", Category: "Gone", Tags: "office, warm", Price: "12.50"},
		Units:    []string{"box"},
	}, want: []string{
		"Edit item · Invend", `action="/items/4/edit"`, `name="version" value="3"`, `href="/items/4"`, `value="12.50"`, `value="office, warm"`,
		`<option value="Gone" selected>Gone</option>`, `<option value="box" selected>box</option>`, "Save changes",
		`<p class="text-xl font-bold break-words">&#34;&gt;&lt;script&gt;`, `break-all">LMP-1</p>`,
	}},
	{name: "new item, no currency", page: itemFormPage{viewer: viewer{Username: "root", IsRoot: true}, NeedsCurrency: true}, want: []string{
		`name="selling_price" inputmode="decimal" disabled`, "Root hasn't set the currency yet", `<a href="/currency" class="link">Set the currency</a>`,
	}},
	{name: "audit", page: auditPage{
		viewer:    viewer{Username: hostile, IsRoot: true},
		Feed:      feedList{Label: "Actions, newest first", Rows: markedFeed(func(string) string { return hostile })},
		Pager:     pager{Table: "audit", Page: 1, Last: 1, Total: 3, From: 1, To: 3},
		Latest:    "3 min ago",
		Users:     userChoices([]auth.User{{ID: 1, Name: "root"}, {ID: 2, Name: hostile}}, 0),
		Resources: resourceChoices(),
		Badges:    []filterBadge{},
	}, want: []string{
		"Audit · Invend", `href="/audit"`, "menu-active", `id="table-audit"`, `<ul class="list" aria-label="Actions, newest first" data-feed-list>`,
		`<option value="items">Items</option>`, `<option value="2">&#34;&gt;&lt;script&gt;`, "3</span> actions", "latest 3 min ago",
		`action="/audit"`, `name="resource_id"`, "Showing 1–3 of 3", `data-time="clock"`, "<template data-feed-day-template>",
	}},
	{name: "audit filtered to nothing", page: auditPage{
		viewer:    viewer{Username: "root", IsRoot: true},
		Filter:    auditFilter{UserID: 2, Resource: "items", ResourceID: 9999},
		Feed:      feedList{Label: "Actions, newest first", Rows: []feedRow{}},
		Pager:     pager{Table: "audit", Page: 1, Last: 1},
		Users:     userChoices([]auth.User{{ID: 1, Name: "root"}, {ID: 2, Name: hostile}}, 2),
		Resources: resourceChoices(),
		Badges:    auditBadges(auditFilter{UserID: 2, Resource: "items", ResourceID: 9999}, []auth.User{{ID: 2, Name: hostile}}),
		Toasts:    []toast{{Text: hostile, IsError: true}},
	}, want: []string{
		"No actions match these filters", `<a href="/audit" class="btn btn-sm">Clear all filters</a>`, `<option value="2" selected>`,
		`<option value="items" selected>Items</option>`, `value="9999"`, "Showing:", `href="/audit?resource=items&amp;resource_id=9999" data-filter-control="audit-user"`,
		`href="/audit?user=2" data-filter-control="audit-resource"`, "0</span> actions", toastStack,
	}},
	{name: "audit effects", page: auditEffectsPage{
		viewer: viewer{Username: "root", IsRoot: true}, ActionID: 7,
		Action: feedList{Label: "The action", Rows: markedFeed(func(string) string { return hostile })},
		Rows: []effectLine{
			{Label: "Sessions ended", Resource: "sessions", ID: 120},
			{Label: hostile, Other: true, Resource: "sales", ID: 3, Href: "/sales/3", Version: 2},
		},
		Pager:     pager{Table: "effects", Page: 1, Last: 1, Total: 2, From: 1, To: 2},
		Resources: resourceChoices(), Badges: []filterBadge{},
	}, want: []string{"Effects of action", `action="/audit/7/effects"`, `id="table-effects"`, "Sessions ended", "v2", `href="/sales/3"`}},
	{name: "error, signed in", page: errorPage{viewer: viewer{Username: "root"}, Status: http.StatusNotFound, Message: hostile}, want: []string{
		"Page not found", `action="/sign-out"`, "&lt;script&gt;", "Page not found · Invend",
	}},
	{name: "error, signed out", page: errorPage{Status: http.StatusForbidden, Message: "Forbidden"}, want: []string{
		"Not allowed", "<title>Not allowed · Invend</title>", `<a href="/sign-in" class="btn btn-primary">Sign in</a>`,
	}},
}

func renderPage(t *testing.T, p page) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := sitePages.render(rec, http.StatusOK, p); err != nil {
		t.Fatalf("render: %v", err)
	}
	return rec
}

// sampleReport is a report page with one row, or with errors in place of its
// table.
func sampleReport(errs []report.FieldError) reportPage {
	def, _ := report.Lookup("profit")
	p := reportPage{
		viewer: viewer{Username: "clerk"}, Def: def, From: hostile, To: "2026-03-01", Errors: errs,
		CSVHref: "/reports/profit.csv", XLSXHref: "/reports/profit.xlsx", PrintHref: "/reports/profit/print", BackHref: "/reports/profit",
		Groups: []groupChoice{{Value: "day", Label: "Day", IsSelected: true}},
	}
	if errs == nil {
		p.Settings = [][2]string{{"Report", "Profit"}}
		p.Columns = []reportColumn{{Label: "Item"}, {Label: "Sales", IsRight: true}}
		p.Rows = []reportRow{{Cells: []reportCell{{Text: hostile}, {Text: "1", IsRight: true}}, Href: "/items/3"}}
		p.Totals = []reportCell{{Text: "–"}, {Text: "1", IsRight: true}}
		p.Pager = pager{Table: "report", Page: 1, Last: 1, Total: 1, From: 1, To: 1}
	}
	return p
}

func TestEveryTemplateHasASample(t *testing.T) {
	t.Parallel()
	sampled := map[string]bool{}
	for _, s := range samplePages {
		sampled[s.page.templateName()] = true
	}
	for name := range sitePages.pages {
		if !sampled[name] {
			t.Errorf("template %q has no sample page", name)
		}
	}
}

// scriptTag is the only form of script tag a page may have: a file from its
// hashed static URL, deferred, with nothing inline. The group is the file's
// name without its hash.
var scriptTag = regexp.MustCompile(`<script src="/static/([a-z.-]+)\.[0-9a-f]{12}\.js" defer></script>`)

// pageScripts lists the scripts each page loads, in order. Every page in the
// layout loads htmx; a page loads a script of its own only if it uses it.
// sampleScripts overrides it for a sample that uses more than its page's usual.
var pageScripts = map[string][]string{
	"home":                 {"htmx.min.js", "local-time.js", "time-zone.js", "chart.umd.min.js", "charts.js"},
	"error":                {"htmx.min.js"},
	"key":                  {"htmx.min.js", "copy-key.js"},
	"account":              {"htmx.min.js", "local-time.js", "feed.js", "dialog-commands.js"},
	"users":                {"htmx.min.js", "local-time.js", "dialog-commands.js"},
	"token":                {"htmx.min.js", "copy-key.js"},
	"user-tokens":          {"htmx.min.js", "local-time.js", "dialog-commands.js"},
	"currency":             {"htmx.min.js"},
	"items":                {"htmx.min.js", "combobox.js", "filter-focus.js"},
	"item":                 {"htmx.min.js", "local-time.js", "time-zone.js", "charts.js", "dialog-commands.js", "file-limit.js"},
	"item-form":            {"htmx.min.js", "file-limit.js", "combobox.js", "tags-input.js", "dialog-commands.js", "sku-tools.js", "item-form.js"},
	"audit":                {"htmx.min.js", "local-time.js", "feed.js", "filter-focus.js"},
	"audit-effects":        {"htmx.min.js", "local-time.js", "feed.js", "filter-focus.js"},
	"purchases":            {"htmx.min.js", "local-time.js", "filter-focus.js"},
	"purchase":             {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js"},
	"sales":                {"htmx.min.js", "local-time.js", "filter-focus.js"},
	"sale":                 {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js"},
	"purchase-form":        {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js"},
	"purchase-confirm":     {"htmx.min.js", "local-time.js"},
	"sale-form":            {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js"},
	"waste-list":           {"htmx.min.js", "local-time.js", "filter-focus.js"},
	"waste-form":           {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js"},
	"stocktake":            {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js"},
	"stocktake-list":       {"htmx.min.js", "local-time.js", "filter-focus.js"},
	"stocktake-form":       {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js"},
	"waste":                {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js"},
	"refund":               {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js"},
	"refund-form":          {"htmx.min.js"},
	"purchase-return":      {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js"},
	"purchase-return-form": {"htmx.min.js"},
	"reports":              {"htmx.min.js", "time-zone.js"},
	"report":               {"htmx.min.js", "time-zone.js"},
	"report-print":         {"report-print.js"},
	"item-history":         {"htmx.min.js", "local-time.js", "feed.js"},
	"item-version":         {"htmx.min.js", "local-time.js", "feed.js"},
	"document-history":     {"htmx.min.js", "local-time.js", "feed.js"},
	"document-version":     {"htmx.min.js", "local-time.js", "feed.js", "receipt-print.js"},
}

var sampleScripts = map[string][]string{
	"account with tokens":  {"htmx.min.js", "local-time.js", "feed.js", "dialog-commands.js", "toast-close.js"},
	"users":                {"htmx.min.js", "local-time.js", "dialog-commands.js", "toast-close.js"},
	"error, signed out":    {},
	"new refund":           {"htmx.min.js", "local-time.js", "toast-close.js"},
	"new return":           {"htmx.min.js", "local-time.js", "toast-close.js"},
	"users with a new key": {"htmx.min.js", "local-time.js", "dialog-commands.js", "copy-key.js"},
	"currency":             {"htmx.min.js", "toast-close.js"},
	"items":                {"htmx.min.js", "combobox.js", "filter-focus.js", "toast-close.js"},
	"item":                 {"htmx.min.js", "local-time.js", "time-zone.js", "charts.js", "dialog-commands.js", "file-limit.js", "toast-close.js"},
	"item archived":        {"htmx.min.js", "local-time.js", "time-zone.js", "charts.js", "dialog-commands.js"},
	// No currency, so no chart to draw.
	"home":                          {"htmx.min.js", "local-time.js", "time-zone.js"},
	"new item":                      {"htmx.min.js", "file-limit.js", "combobox.js", "tags-input.js", "dialog-commands.js", "sku-tools.js", "item-form.js", "toast-close.js"},
	"edit item":                     {"htmx.min.js", "combobox.js", "tags-input.js", "dialog-commands.js", "sku-tools.js", "item-form.js"},
	"audit filtered to nothing":     {"htmx.min.js", "local-time.js", "feed.js", "filter-focus.js", "toast-close.js"},
	"purchases":                     {"htmx.min.js", "local-time.js", "filter-focus.js", "toast-close.js"},
	"sales":                         {"htmx.min.js", "local-time.js", "filter-focus.js", "toast-close.js"},
	"new purchase":                  {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
	"edit purchase":                 {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
	"edit purchase short of stock":  {"htmx.min.js", "local-time.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
	"purchase with a refusal":       {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js", "toast-close.js"},
	"purchase voided":               {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js"},
	"sale voided":                   {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js"},
	"sale with a refusal":           {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js", "toast-close.js"},
	"new sale":                      {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
	"waste":                         {"htmx.min.js", "local-time.js", "filter-focus.js", "toast-close.js"},
	"new waste":                     {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
	"stocktakes":                    {"htmx.min.js", "local-time.js", "filter-focus.js", "toast-close.js"},
	"new stocktake":                 {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
	"waste page with a refusal":     {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js", "toast-close.js"},
	"stocktake page with a refusal": {"htmx.min.js", "local-time.js", "receipt-print.js", "dialog-commands.js", "toast-close.js"},
	"edit stocktake":                {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
	"edit waste":                    {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
	"edit sale":                     {"htmx.min.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
	"edit sale short of stock":      {"htmx.min.js", "local-time.js", "dialog-commands.js", "combobox.js", "cart.js", "toast-close.js"},
}

// eventHandler finds an on*= attribute, such as onclick, inside a tag.
var eventHandler = regexp.MustCompile(`(?i)<[^>]*\son[a-z]+\s*=`)

// confirmDialog is a change asked for by a button that opens a modal dialog,
// where Cancel closes it and only Confirm posts.
type confirmDialog struct {
	id      string // the dialog's id, unique on the page
	trigger string // the label of the button that opens it: its text, or the aria-label of an icon button
	title   string
	says    string // text the dialog's sentence must hold, such as the user's name
	action  string // the route Confirm posts to
	confirm string // Confirm's colour class
}

// wantConfirmDialog checks body has d's trigger and d's dialog, each once.
func wantConfirmDialog(t *testing.T, body string, d confirmDialog) {
	t.Helper()
	id := regexp.QuoteMeta(d.id)
	label := regexp.QuoteMeta(d.trigger)
	trigger := regexp.MustCompile(`<button type="button" command="show-modal" commandfor="` + id + `" class="btn [^"]*"` +
		`(?:>` + label + `| data-tip="[^"]*" aria-label="` + label + `"><svg [^>]*>.*?</svg>)</button>`)
	if n := len(trigger.FindAllString(body, -1)); n != 1 {
		t.Errorf("%d buttons %q open #%s, want 1", n, d.trigger, d.id)
	}
	dialog := regexp.MustCompile(`<dialog id="` + id + `" class="modal" aria-labelledby="` + id + `-title">\s*` +
		`<div class="modal-box[^"]*">\s*` +
		`<h3 id="` + id + `-title" class="[^"]*">` + regexp.QuoteMeta(d.title) + `</h3>\s*` +
		`<p class="[^"]*">((?:[^<]|<time datetime="[^"]+">[^<]*</time>)+)</p>\s*` +
		`<div class="modal-action">\s*` +
		`<button type="button" command="close" commandfor="` + id + `" class="btn[^"]*">Cancel</button>\s*` +
		`<form method="post" action="` + regexp.QuoteMeta(d.action) + `">` +
		`(?:<input type="hidden" name="[a-z.]+" value="\d+">)*` +
		`<button type="submit" class="btn ` + regexp.QuoteMeta(d.confirm) + ` btn-sm">Confirm</button></form>\s*` +
		`</div>\s*</div>\s*` +
		`<form method="dialog" class="modal-backdrop"><button>Close</button></form>\s*</dialog>`)
	m := dialog.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no dialog #%s titled %q whose Confirm (%s) posts to %s", d.id, d.title, d.confirm, d.action)
	}
	if !strings.Contains(m[1], d.says) {
		t.Errorf("dialog #%s says %q, want it to mention %q", d.id, m[1], d.says)
	}
	if n := strings.Count(body, `id="`+d.id+`"`); n != 1 {
		t.Errorf("id %q appears %d times, want 1", d.id, n)
	}
}

func TestPagesRender(t *testing.T) {
	t.Parallel()
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			rec := renderPage(t, tt.page)
			body := rec.Body.String()

			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
			// The pages must work under a CSP that allows no inline script or
			// style. Scripts load from files only, and only on the pages that
			// use them; the card pages, where keys are typed, run none.
			got := []string{}
			for _, m := range scriptTag.FindAllStringSubmatch(body, -1) {
				got = append(got, m[1]+".js")
			}
			want, ok := sampleScripts[tt.name]
			if !ok {
				want = pageScripts[tt.page.templateName()]
			}
			if !slices.Equal(got, want) {
				t.Errorf("page loads scripts %v, want %v", got, want)
			}
			rest := strings.ToLower(scriptTag.ReplaceAllString(body, ""))
			for _, banned := range []string{"<script", "style=", "<style", "javascript:"} {
				if strings.Contains(rest, banned) {
					t.Errorf("page contains %q", banned)
				}
			}
			if m := eventHandler.FindString(body); m != "" {
				t.Errorf("page has an event handler attribute: %q", m)
			}
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
		})
	}
}

// Times are written in UTC whatever zone they come in, both in the datetime
// attribute local-time.js reads and in the text shown without script.
func TestTimesRenderInUTC(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 3, 1, 11, 30, 0, 0, time.FixedZone("UTC+2", 2*60*60))
	const want = `<time datetime="2026-03-01T09:30:00Z">1 Mar 2026, 09:30 UTC</time>`
	pages := []page{
		accountPage{viewer: viewer{Username: rootName}, Sessions: []sessionRow{{ID: 1, Device: "Firefox", Started: at, LastUsed: at}}},
		usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Users: []auth.User{{ID: 2, Name: "ann", CreatedAt: at, KeyIssuedAt: at, DeactivatedAt: at}}},
	}
	for _, p := range pages {
		if body := renderPage(t, p).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s page has no %s", p.templateName(), want)
		}
	}
}

func TestSignedOutErrorHasNoNavigation(t *testing.T) {
	t.Parallel()
	body := renderPage(t, errorPage{Status: 404, Message: "Not found"}).Body.String()
	for _, absent := range []string{"drawer", "/sign-out", "/account"} {
		if strings.Contains(body, absent) {
			t.Errorf("signed-out page contains %q", absent)
		}
	}
}

// iconPaths holds the start of each error icon's path, which tells the icons
// apart in a rendered page.
var iconPaths = map[string]string{
	"search":  `<path d="m21 21-5.197-5.197`,
	"key":     `<path d="M15.75 5.25a3 3 0 0 1 3 3`,
	"clock":   `<path d="M12 6v6h4.5`,
	"warning": `<path d="M12 9v3.75m-9.303`,
	"alert":   `<path d="M12 9v3.75m9-.75`,
	"blocked": `<path d="M18.364 18.364`,
	"lock":    `<path d="M16.5 10.5V6.75`,
}

// errorAction finds the buttons of the error page.
var errorAction = regexp.MustCompile(`<a href="([^"]+)" class="btn( btn-primary)?">([^<]+)</a>`)

// Every status the error page shows gets its own heading, icon and tint, and
// the buttons that lead on from it: home when signed in, the account page
// (and the users page for root) for a gone key, and only signing in when
// signed out, inside the standalone card with no navigation.
func TestErrorPageForEachStatus(t *testing.T) {
	t.Parallel()
	home := action{Label: "Back to home", Href: "/", IsPrimary: true}
	signIn := []action{{Label: "Sign in", Href: "/sign-in", IsPrimary: true}}
	tests := []struct {
		name        string
		page        errorPage
		wantTitle   string
		wantIcon    string
		wantTone    string
		wantActions []action
	}{
		{name: "400 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 400}, wantTitle: "Request not understood", wantIcon: "alert", wantTone: "warning", wantActions: []action{home}},
		{name: "401 signed out", page: errorPage{Status: 401}, wantTitle: "Sign in needed", wantIcon: "lock", wantTone: "primary", wantActions: signIn},
		{name: "403 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 403}, wantTitle: "Not allowed", wantIcon: "blocked", wantTone: "error", wantActions: []action{home}},
		{name: "403 signed out", page: errorPage{Status: 403}, wantTitle: "Not allowed", wantIcon: "blocked", wantTone: "error", wantActions: signIn},
		{name: "404 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 404}, wantTitle: "Page not found", wantIcon: "search", wantTone: "primary", wantActions: []action{home}},
		{name: "404 signed out", page: errorPage{Status: 404}, wantTitle: "Page not found", wantIcon: "search", wantTone: "primary", wantActions: signIn},
		{name: "405 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 405}, wantTitle: "Not available this way", wantIcon: "alert", wantTone: "warning", wantActions: []action{home}},
		{name: "410 for a user", page: errorPage{viewer: viewer{Username: "ann"}, Status: 410}, wantTitle: "Key no longer available", wantIcon: "key", wantTone: "warning", wantActions: []action{
			{Label: "Go to Account", Href: "/account", IsPrimary: true}, {Label: "Back to home", Href: "/"},
		}},
		{name: "410 for root", page: errorPage{viewer: viewer{Username: "root", IsRoot: true}, Status: 410}, wantTitle: "Key no longer available", wantIcon: "key", wantTone: "warning", wantActions: []action{
			{Label: "Go to Account", Href: "/account", IsPrimary: true}, {Label: "Go to Users", Href: "/users"}, {Label: "Back to home", Href: "/"},
		}},
		{name: "413 signed out", page: errorPage{Status: 413}, wantTitle: "Request too large", wantIcon: "alert", wantTone: "warning", wantActions: signIn},
		{name: "429 signed out", page: errorPage{Status: 429}, wantTitle: "Too many attempts", wantIcon: "clock", wantTone: "warning", wantActions: signIn},
		{name: "500 signed in", page: errorPage{viewer: viewer{Username: "ann"}, Status: 500}, wantTitle: "Something went wrong", wantIcon: "warning", wantTone: "error", wantActions: []action{home}},
		{name: "500 signed out", page: errorPage{Status: 500}, wantTitle: "Something went wrong", wantIcon: "warning", wantTone: "error", wantActions: signIn},
		{name: "another server error", page: errorPage{Status: 503}, wantTitle: "Something went wrong", wantIcon: "warning", wantTone: "error", wantActions: signIn},
		{name: "another refusal", page: errorPage{viewer: viewer{Username: "ann"}, Status: 418}, wantTitle: "Request not completed", wantIcon: "alert", wantTone: "warning", wantActions: []action{home}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			body := renderPage(t, tt.page).Body.String()

			for _, want := range []string{
				`<h2 class="card-title">` + tt.wantTitle + `</h2>`,
				`class="problem-icon tone-` + tt.wantTone + ` `,
				iconPaths[tt.wantIcon],
				`tabular-nums text-base-content/30">` + strconv.Itoa(tt.page.Status) + `</p>`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			for name, path := range iconPaths {
				if name != tt.wantIcon && strings.Contains(body, path) {
					t.Errorf("page also shows the %q icon", name)
				}
			}

			got := []action{}
			for _, m := range errorAction.FindAllStringSubmatch(body, -1) {
				got = append(got, action{Label: m[3], Href: m[1], IsPrimary: m[2] != ""})
			}
			if !slices.Equal(got, tt.wantActions) {
				t.Errorf("actions = %v, want %v", got, tt.wantActions)
			}

			isSignedIn := tt.page.Username != ""
			inLayout := strings.Contains(body, tt.wantTitle+" · Invend</title>") && strings.Contains(body, `action="/sign-out"`)
			inCard := strings.Contains(body, "<title>"+tt.wantTitle+" · Invend</title>") && !strings.Contains(body, "drawer")
			if isSignedIn && !inLayout {
				t.Error("signed in, the page is not inside the app layout")
			}
			if !isSignedIn && !inCard {
				t.Error("signed out, the page is not on the standalone card")
			}
		})
	}
}

// A server error never shows what went wrong, whatever message it was given.
func TestServerErrorPageHidesTheCause(t *testing.T) {
	t.Parallel()
	const cause = "pq: relation users does not exist at /srv/invend/db.go:42"
	for _, p := range []errorPage{
		{Status: http.StatusInternalServerError, Message: cause},
		{viewer: viewer{Username: "ann"}, Status: http.StatusServiceUnavailable, Message: cause},
	} {
		body := renderPage(t, p).Body.String()
		if strings.Contains(body, "pq:") || strings.Contains(body, "db.go") {
			t.Errorf("%d page shows the cause", p.Status)
		}
		if !strings.Contains(body, serverFault) {
			t.Errorf("%d page does not say the server could not finish", p.Status)
		}
	}
}

// A refusal shows the handler's own sentence in place of the status's.
func TestErrorPageShowsTheHandlersMessage(t *testing.T) {
	t.Parallel()
	body := renderPage(t, errorPage{Status: http.StatusMethodNotAllowed, Message: "Open this page in a browser."}).Body.String()
	if !strings.Contains(body, "Open this page in a browser.") || strings.Contains(body, "cannot be opened this way") {
		t.Error("the page does not show the handler's message in place of its own")
	}
}

// Signed in, the top bar shows a short form of the error's heading, so it
// fits beside the menu button and the viewer's name on a phone; the card and
// the tab keep the full heading.
func TestErrorPageTopBarShowsTheShortTitle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		status    int
		wantTitle string
		wantBar   string
	}{
		{name: "400", status: http.StatusBadRequest, wantTitle: "Request not understood", wantBar: "Bad request"},
		{name: "403", status: http.StatusForbidden, wantTitle: "Not allowed", wantBar: "Not allowed"},
		{name: "404", status: http.StatusNotFound, wantTitle: "Page not found", wantBar: "Not found"},
		{name: "405", status: http.StatusMethodNotAllowed, wantTitle: "Not available this way", wantBar: "Not available"},
		{name: "410", status: http.StatusGone, wantTitle: "Key no longer available", wantBar: "Key gone"},
		{name: "413", status: http.StatusRequestEntityTooLarge, wantTitle: "Request too large", wantBar: "Too large"},
		{name: "429", status: http.StatusTooManyRequests, wantTitle: "Too many attempts", wantBar: "Too many tries"},
		{name: "500", status: http.StatusInternalServerError, wantTitle: "Something went wrong", wantBar: "Server error"},
		{name: "another refusal", status: http.StatusTeapot, wantTitle: "Request not completed", wantBar: "Not completed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			body := renderPage(t, errorPage{viewer: viewer{Username: "ann"}, Status: tt.status}).Body.String()
			// The bar shows the status's icon before its title, as other
			// pages show their section's.
			_, bar, _ := strings.Cut(body, `<div class="flex items-center gap-2 min-w-0">`)
			bar, _, _ = strings.Cut(bar, "<h1")
			if !strings.Contains(bar, `<span class="size-7 shrink-0"><svg`) {
				t.Errorf("the top bar shows no icon: %q", bar)
			}
			for _, want := range []string{
				`<h1 class="text-xl font-bold truncate">` + tt.wantBar + `</h1>`,
				`<h2 class="card-title">` + tt.wantTitle + `</h2>`,
				"<title>" + tt.wantTitle + " · Invend</title>",
			} {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
		})
	}
	// Other pages keep their one title in the bar.
	if body := renderPage(t, homePage{viewer: viewer{Username: "ann"}}).Body.String(); !strings.Contains(body, `<h1 class="text-xl font-bold truncate">Home</h1>`) {
		t.Error("the home page's top bar does not show its title")
	}
}

// pageTitle is the one format every page's title takes, inside the app and
// on the standalone card alike.
var pageTitle = regexp.MustCompile(`<title>[^<·—]+ · Invend</title>`)

func TestEveryPageTitleEndsWithInvend(t *testing.T) {
	t.Parallel()
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			body := renderPage(t, tt.page).Body.String()
			if n := len(pageTitle.FindAllString(body, -1)); n != 1 || strings.Count(body, "<title>") != 1 {
				t.Errorf("page has %d titles in the form \"<Title> · Invend\", want its only one", n)
			}
		})
	}
}

// dotGridSamples are the sample pages that show the animated dot grid in
// place of the floating blobs: the users page, with or without a new key,
// root's page of a user's tokens, the currency page, and the items list. An
// item's own page and its forms keep the blobs, as the original did.
var dotGridSamples = map[string]bool{
	"users": true, "users with a new key": true, "user tokens": true, "currency": true, "currency not set": true,
	"items": true, "items, none yet, no currency": true, "audit": true, "audit filtered to nothing": true,
	"purchases": true, "purchases, none yet": true, "sales": true, "sales, none yet": true, "waste": true, "waste, none yet": true,
	"stocktakes": true, "stocktakes, none yet": true,
	"reports": true, "report": true, "report with a bad date": true,
}

// A page opts into the dot grid by holding it, and the stylesheet then hides
// the blobs, which only the layout draws.
func TestDotGridReplacesTheBlobs(t *testing.T) {
	t.Parallel()
	const grid = `<div class="dot-grid" aria-hidden="true"><span></span></div>`
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			body := renderPage(t, tt.page).Body.String()
			want := 0
			if dotGridSamples[tt.name] {
				want = 1
			}
			if got := strings.Count(body, grid); got != want {
				t.Errorf("page holds the dot grid %d times, want %d", got, want)
			}
		})
	}
	if css := string(embeddedFile(t, "app.css")); !strings.Contains(css, "body:has(.dot-grid) .bg-blobs{display:none}") {
		t.Error("the stylesheet does not hide the blobs on a page with the dot grid")
	}
}

// On the item form, anything scrolled into view clears the sticky Save bar.
func TestTheItemFormScrollsClearOfTheSaveBar(t *testing.T) {
	t.Parallel()
	if css := string(embeddedFile(t, "app.css")); !strings.Contains(css, "html:has([data-item-form]){scroll-padding-bottom:5.0625rem}") {
		t.Error("app.css does not pad the item form's scrolling for the Save bar")
	}
	for _, name := range []string{"new item", "edit item"} {
		if body := sampleBody(t, name); !strings.Contains(body, "data-item-form") || !strings.Contains(body, `class="sticky bottom-0`) {
			t.Errorf("%s: no item form with a sticky bar", name)
		}
	}
}

// Page messages show as toasts: one fixed stack holding each message with a
// close button that works without script. A page with no message renders no
// stack at all, so its layout is as it was.
func TestPageMessagesShowAsToasts(t *testing.T) {
	t.Parallel()
	const stack = `<div class="toast toast-bottom toast-end page-toasts">`
	t.Run("several messages stack", func(t *testing.T) {
		p := usersPage{viewer: viewer{Username: rootName, IsRoot: true}, Toasts: []toast{
			{Text: "First.", IsError: true}, {Text: "Second."},
		}}
		body := renderPage(t, p).Body.String()
		if n := strings.Count(body, stack); n != 1 {
			t.Fatalf("%d toast stacks, want 1", n)
		}
		toasts := body[strings.Index(body, stack):]
		for _, want := range []string{
			`<div role="alert" class="alert alert-error max-w-sm shadow-lg">`, "<span>First.</span>",
			`<div role="status" class="alert alert-success max-w-sm shadow-lg">`, "<span>Second.</span>",
		} {
			if !strings.Contains(toasts, want) {
				t.Errorf("toast stack is missing %q", want)
			}
		}
		closer := `<label class="toast-close btn btn-ghost btn-xs btn-square">
      <input type="checkbox" class="sr-only" aria-label="Close message">`
		if n := strings.Count(toasts, closer); n != 2 {
			t.Errorf("%d close buttons, want one per toast", n)
		}
		// The script that closes them after a while loads with them.
		if !strings.Contains(body, `<script src="/static/toast-close.`) {
			t.Error("a page with toasts does not load toast-close.js")
		}
	})
	t.Run("no message, no stack", func(t *testing.T) {
		for _, p := range []page{
			homePage{viewer: viewer{Username: rootName}},
			accountPage{viewer: viewer{Username: rootName}},
			usersPage{viewer: viewer{Username: rootName, IsRoot: true}},
		} {
			if body := renderPage(t, p).Body.String(); strings.Contains(body, "toast") || strings.Contains(body, `role="alert"`) {
				t.Errorf("%s page without a message shows a toast", p.templateName())
			}
		}
	})
	t.Run("the stylesheet places and closes them", func(t *testing.T) {
		css := string(embeddedFile(t, "app.css"))
		for _, want := range []string{".toast{", ".toast-bottom{", ".toast-end{", ".page-toasts>:has(>.toast-close :checked){display:none}"} {
			if !strings.Contains(css, want) {
				t.Errorf("app.css is missing %q", want)
			}
		}
		// The stack sits above the bottom safe area, with a 1rem gutter at
		// either side measured from the viewport without its scrollbar.
		rule := regexp.MustCompile(`\.toast\.page-toasts\{([^}]*)\}`).FindStringSubmatch(css)
		if rule == nil {
			t.Fatal("app.css does not place the page's toast stack")
		}
		for _, want := range []string{
			"bottom:calc(1rem + env(safe-area-inset-bottom,0px))",
			"inset-inline-end:calc(1rem + env(safe-area-inset-right,0px))",
			"max-width:calc(100% - 2rem - env(safe-area-inset-left,0px) - env(safe-area-inset-right,0px))",
		} {
			if !strings.Contains(rule[1], want) {
				t.Errorf("the toast stack's rule %q is missing %q", rule[1], want)
			}
		}
		if strings.Contains(rule[1], "top:") {
			t.Errorf("the toast stack's rule %q still sets a top", rule[1])
		}
	})
}

var staticRef = regexp.MustCompile(`(?:href|src)="(/static/[^"]+)"`)

func TestPageAssetsResolve(t *testing.T) {
	t.Parallel()
	routes := newRoutes(t, nil, healthy, discard)
	for _, tt := range samplePages {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			refs := staticRef.FindAllStringSubmatch(renderPage(t, tt.page).Body.String(), -1)
			if len(refs) == 0 {
				t.Fatal("page links no static files")
			}
			for _, ref := range refs {
				rec := httptest.NewRecorder()
				routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, ref[1], nil))
				if rec.Code != http.StatusOK {
					t.Errorf("GET %s = %d, want 200", ref[1], rec.Code)
				}
			}
		})
	}
}

// wrongData pairs a template with data it cannot render.
type wrongData struct{}

func (wrongData) templateName() string { return "account" }

type unknownPage struct{}

func (unknownPage) templateName() string { return "nothing" }

func TestRenderFailureSendsNoPartialPage(t *testing.T) {
	t.Parallel()
	for _, p := range []page{wrongData{}, unknownPage{}} {
		rec := httptest.NewRecorder()
		if err := sitePages.render(rec, http.StatusOK, p); err == nil {
			t.Errorf("render(%T) succeeded, want an error", p)
		}
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("render(%T) status = %d, want 500", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "<") {
			t.Errorf("render(%T) sent markup: %q", p, rec.Body.String())
		}
	}
}

func TestRenderSendsTheStatus(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	if err := sitePages.render(rec, http.StatusUnauthorized, signInPage{Error: "Wrong username or key."}); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

var htmxConfigMeta = regexp.MustCompile(`<meta name="htmx-config" content='([^']*)'>`)

// htmx reads its settings from a meta tag. They keep it inside the CSP (no
// injected <style>, no eval, no <script> run from a swap) and keep pages out
// of the browser's storage. A misspelt key would be silently ignored, so each
// must also be one htmx itself defines.
func TestLayoutConfiguresHTMX(t *testing.T) {
	t.Parallel()
	m := htmxConfigMeta.FindStringSubmatch(renderPage(t, homePage{viewer: viewer{Username: "root"}}).Body.String())
	if m == nil {
		t.Fatal("no htmx-config meta tag")
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(m[1]), &got); err != nil {
		t.Fatalf("htmx-config is not JSON: %v", err)
	}
	want := map[string]any{
		"includeIndicatorStyles": false,
		"allowEval":              false,
		"allowScriptTags":        false,
		"historyCacheSize":       float64(0),
		"refreshOnHistoryMiss":   true,
	}
	if !maps.Equal(got, want) {
		t.Errorf("htmx-config = %v, want %v", got, want)
	}
	htmx := string(embeddedFile(t, "htmx.min.js"))
	for key := range want {
		if !strings.Contains(htmx, key+":") {
			t.Errorf("htmx defines no setting %q", key)
		}
	}
}
