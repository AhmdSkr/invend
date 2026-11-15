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

// A deactivated user's or dead token's row is toned down only in its data
// cells, in a tone that still reads clearly; nothing fades the whole row, so
// its buttons keep their full colour.
func TestInactiveRowsFadeOnlyTheirData(t *testing.T) {
	const faded = "text-base-content/70"
	for _, tt := range []struct {
		sample   string
		inactive []string // text only an inactive row holds
	}{
		{"users", []string{">Deactivated<"}},
		{"account with tokens", []string{">Expired<", ">Revoked<"}},
	} {
		for _, m := range bodyRows.FindAllStringSubmatch(sampleBody(t, tt.sample), -1) {
			row := m[0]
			if strings.Contains(row, "opacity-") {
				t.Errorf("%s: a row fades with opacity: %.120s", tt.sample, row)
			}
			inactive := false
			for _, s := range tt.inactive {
				inactive = inactive || strings.Contains(row, s)
			}
			// The first cell of a users row is the ID, of a tokens row the label.
			first := regexp.MustCompile(`<td[^>]*>`).FindString(m[2])
			if got := strings.Contains(first, faded); got != inactive {
				t.Errorf("%s: first cell %s toned down = %v, want %v", tt.sample, first, got, inactive)
			}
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
