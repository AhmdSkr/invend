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

// A page turn scrolls the table's container to the top of the window; its
// scroll margin stops there below the sticky top bar instead of under it.
func TestTablesScrollClearOfTheTopBar(t *testing.T) {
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
