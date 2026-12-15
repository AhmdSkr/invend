package web

import (
	"regexp"
	"strings"
	"testing"
)

// sampleBody renders the sample page of that name.
func sampleBody(t *testing.T, name string) string {
	t.Helper()
	for _, s := range samplePages {
		if s.name == name {
			return renderPage(t, s.page).Body.String()
		}
	}
	t.Fatalf("no sample page %q", name)
	return ""
}

// bodyRows finds the rows of a table body, with their class and content.
var bodyRows = regexp.MustCompile(`(?s)<tr class="([^"]*)">(.*?)</tr>`)

// Every data row of the sessions, users and tokens tables highlights under
// the pointer, with the class the stylesheet styles.
func TestTableRowsHighlightOnHover(t *testing.T) {
	t.Parallel()
	css := string(embeddedFile(t, "app.css"))
	if !strings.Contains(css, "@media (hover:hover){:is(:is(.table tr.row-hover)") {
		t.Fatal("app.css has no row-hover rule")
	}
	for _, name := range []string{"account", "account with tokens", "users", "user tokens"} {
		body := sampleBody(t, name)
		rows := bodyRows.FindAllStringSubmatch(body, -1)
		if len(rows) == 0 {
			t.Errorf("%s: no classed rows", name)
		}
		for _, m := range rows {
			if !strings.Contains(" "+m[1]+" ", " row-hover ") {
				t.Errorf("%s: row class %q has no row-hover", name, m[1])
			}
		}
	}
}

// A deactivated user's, dead token's or archived item's row is toned down
// only in its data cells, in a tone that still reads clearly; nothing fades
// the whole row, so its links and buttons keep their full colour.
func TestInactiveRowsFadeOnlyTheirData(t *testing.T) {
	t.Parallel()
	const faded = "text-base-content/70"
	for _, tt := range []struct {
		sample   string
		inactive []string // text only an inactive row holds
		cell     int      // a data cell that is toned down: the ID, the label, the name
	}{
		{"users", []string{">Deactivated<"}, 0},
		{"account with tokens", []string{">Expired<", ">Revoked<"}, 0},
		{"items", []string{`data-tip="Archived"`}, 2},
	} {
		for _, m := range bodyRows.FindAllStringSubmatch(sampleBody(t, tt.sample), -1) {
			row := m[0]
			if strings.Contains(m[1], "opacity-") || regexp.MustCompile(`<td[^>]*opacity-`).MatchString(row) {
				t.Errorf("%s: a row fades with opacity: %.120s", tt.sample, row)
			}
			inactive := false
			for _, s := range tt.inactive {
				inactive = inactive || strings.Contains(row, s)
			}
			cells := regexp.MustCompile(`<td[^>]*>`).FindAllString(m[2], -1)
			if len(cells) <= tt.cell {
				t.Fatalf("%s: row has %d cells: %.120s", tt.sample, len(cells), row)
			}
			if got := strings.Contains(cells[tt.cell], faded); got != inactive {
				t.Errorf("%s: cell %s toned down = %v, want %v", tt.sample, cells[tt.cell], got, inactive)
			}
			if regexp.MustCompile(`<a [^>]*link-primary[^>]*text-base-content`).MatchString(row) {
				t.Errorf("%s: a link is toned down: %.120s", tt.sample, row)
			}
		}
	}
}

// An archived item's thumbnail fades with its data, and its ribbon is the
// faded grey; an active item's thumbnail keeps its full strength.
func TestArchivedItemThumbnailFades(t *testing.T) {
	t.Parallel()
	const thumb = `<div class="size-10 rounded bg-base-300 overflow-hidden`
	for _, m := range bodyRows.FindAllStringSubmatch(sampleBody(t, "items"), -1) {
		row := m[0]
		archived := strings.Contains(row, `data-tip="Archived"`)
		if got := strings.Contains(row, thumb+` opacity-60">`); got != archived {
			t.Errorf("thumbnail faded = %v, want %v: %.200s", got, archived, row)
		}
		if archived && !strings.Contains(row, `<span class="block opacity-60">`) {
			t.Errorf("archived ribbon is not faded: %.200s", row)
		}
	}
}

// The items filter's category control wears a "Category" chip like its other
// controls, on the plain select and on the combobox that replaces it, which
// is then a labelled select with the select's own arrow. The item form's
// comboboxes have no chip and keep the plain input with the drawn arrow.
func TestTheCategoryFilterHasAChipAndTheItemFormsPickersDoNot(t *testing.T) {
	t.Parallel()
	const chip = `<label class="select select-sm max-md:select-md max-md:min-h-10 w-full"><span class="label">Category</span>`
	const nl = "\n          " // the template's line break and indent
	items := sampleBody(t, "items")
	if got := strings.Count(items, chip); got != 2 {
		t.Errorf("the items bar has %d Category chips, want 2 (the select and the combobox)", got)
	}
	plain, box, _ := strings.Cut(items, "data-combobox hidden")
	if !strings.Contains(plain, chip+nl+`<select id="items-category"`) {
		t.Error("the plain category select is not inside the chip label")
	}
	if !strings.Contains(box, chip+nl+`<input type="text" role="combobox"`) || !strings.Contains(box, "</label>"+nl+`<ul id="items-category-options"`) {
		t.Error("the category combobox is not inside the chip label")
	}
	if strings.Contains(box, `class="size-4" aria-hidden="true"><path d="m19.5 8.25`) {
		t.Error("the chip combobox draws an arrow over the select's own")
	}
	for _, name := range []string{"new item", "edit item"} {
		form := sampleBody(t, name)
		if strings.Contains(form, `<span class="label">Category</span>`) || strings.Contains(form, `select-sm`) {
			t.Errorf("%s: a picker has a chip", name)
		}
		if !strings.Contains(form, `class="input w-full pr-9 cursor-pointer placeholder:text-base-content`) || !strings.Contains(form, `class="size-4" aria-hidden="true"><path d="m19.5 8.25`) {
			t.Errorf("%s: a picker lost its plain input or its drawn arrow", name)
		}
	}
}

// A page turn scrolls the table's container to the top of the window; its
// scroll margin stops there below the sticky top bar instead of under it.
func TestTablesScrollClearOfTheTopBar(t *testing.T) {
	t.Parallel()
	css := string(embeddedFile(t, "app.css"))
	if !strings.Contains(css, ".scroll-mt-20{scroll-margin-top:calc(var(--spacing) * 20)}") {
		t.Fatal("app.css has no scroll-mt-20 rule")
	}
	container := regexp.MustCompile(`<div id="table-[a-z]+"[^>]*>`)
	for _, name := range []string{"account", "users", "user tokens"} {
		found := container.FindAllString(sampleBody(t, name), -1)
		if len(found) == 0 {
			t.Errorf("%s: no table container", name)
		}
		for _, c := range found {
			if !strings.Contains(c, "scroll-mt-20") {
				t.Errorf("%s: %s has no scroll margin", name, c)
			}
		}
	}
}

// A text combobox is the field itself: one input that keeps its name, value
// and attributes, with the earlier values as datalist options for the
// script to draw as the app's list. It has no select, no new-value box and
// no create row, and without script the datalist is the plain input's
// suggestions.
func TestTheTextComboboxKeepsTheFieldAndItsSuggestions(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	err := sitePages.pages["items"].ExecuteTemplate(&b, "combobox-text", map[string]any{
		"ID": "supplier", "Name": "supplier", "Value": `Acme "Ltd"`, "Label": "Suppliers", "Placeholder": "Who it was bought from",
		"MaxLength": 200, "Choices": []string{"Acme Ltd", "Bolt & Co"}, "IsInvalid": true, "DescribedBy": "supplier-error",
		"IsRequired": true, "IsDisabled": false, "Autofocus": true,
	})
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	got := b.String()
	for _, want := range []string{
		`data-picker="text"`, `<input type="text" id="supplier" name="supplier" value="Acme &#34;Ltd&#34;" maxlength="200" list="supplier-suggestions"`,
		` autofocus required autocomplete="off"`, `placeholder="Who it was bought from"`, `class="input w-full pr-9 input-error" aria-invalid="true" aria-describedby="supplier-error"`,
		`<datalist id="supplier-suggestions"><option value="Acme Ltd"></option><option value="Bolt &amp; Co"></option></datalist>`,
		`<ul id="supplier-options" role="listbox" aria-label="Suppliers" hidden`, `data-combobox-arrow hidden`,
		`<template data-option>`, `<template data-no-match>`, "No matches",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the text combobox is missing %s", want)
		}
	}
	for _, banned := range []string{"<select", "new_supplier", "data-create", "data-picker-plain", "disabled"} {
		if strings.Contains(got, banned) {
			t.Errorf("the text combobox has %s", banned)
		}
	}
}
