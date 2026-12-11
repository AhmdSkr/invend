package web

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
)

// keptItem is one version of an item as a test stores it straight in the
// database. by is the user whose action made it, 0 when none was recorded.
// tags are sorted as the item stores them. A version that names no unit
// counts in pieces, as every item has a unit.
type keptItem struct {
	version     int64
	name        string
	description string
	unit        string
	category    string
	price       *int64
	image       *int64
	archived    bool
	tags        []string
	by          int64
}

// storeVersions stores an item whose current version is the first given
// and whose kept ones are the rest, each with the action that made it when
// it has a maker, and returns the item's ID. Every action is taken through
// token 31 from an address, which no history page may show.
func (s *testSite) storeVersions(t *testing.T, sku string, versions ...keptItem) int64 {
	t.Helper()
	ctx := t.Context()
	base := time.Now().Add(-48 * time.Hour).UnixMilli()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	values := func(v keptItem) []any {
		var archived any
		if v.archived {
			archived = base
		}
		return []any{sku, v.name, sqlText(v.description), cmp.Or(v.unit, "pcs"), sqlText(v.category), v.price, v.image,
			v.version, archived, base, base + v.version*60_000}
	}
	for _, v := range versions {
		if v.image != nil {
			exec(`INSERT OR IGNORE INTO images (id, sha256, type, bytes, created_at) VALUES (?, x'', 'image/png', x'89', 0)`, *v.image)
		}
	}
	cur := versions[0]
	res, err := s.db.ExecContext(ctx, `INSERT INTO items (sku, name, description, unit, category, selling_price, image_id,
		version, archived_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, values(cur)...)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range cur.tags {
		exec(`INSERT INTO item_tags (item_id, tag) VALUES (?, ?)`, id, tag)
	}
	for _, v := range versions[1:] {
		exec(`INSERT INTO items_history (id, sku, name, description, unit, category, selling_price, image_id,
			version, archived_at, created_at, updated_at, tags) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			append(append([]any{id}, values(v)...), strings.Join(v.tags, ","))...)
	}
	for _, v := range versions {
		if v.by == 0 {
			continue
		}
		action := "item.edit"
		if v.version == 1 {
			action = "item.create"
		}
		exec(`INSERT INTO action_audit (at, user_id, via, token_id, token_label, address, action, resource, resource_id, version)
			VALUES (?, ?, 'token', 31, 'Scanner-31', '198.51.100.77', ?, 'items', ?, ?)`,
			base+v.version*60_000, v.by, action, id, v.version)
	}
	return id
}

// sqlText stores empty optional text as NULL, as the catalog does.
func sqlText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// signInWithoutHistory adds a user and a session for them straight in the
// database, so no action names them, and returns the session's token.
func (s *testSite) signInWithoutHistory(t *testing.T, name string) string {
	t.Helper()
	ctx := t.Context()
	res, err := s.db.ExecContext(ctx, `INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at)
		VALUES (?, randomblob(32), 0, 0, 0)`, name)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 32)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	hash := sha256.Sum256([]byte(token))
	now := time.Now().UnixMilli()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO sessions (token_hash, user_id, device, created_at, last_used_at, expires_at)
		VALUES (?, ?, 'Test browser', ?, ?, ?)`, hash[:], id, now, now, now+time.Hour.Milliseconds()); err != nil {
		t.Fatal(err)
	}
	return token
}

var versionAnchor = regexp.MustCompile(`<li id="v(\d+)" class="[^"]*scroll-mt-20[^"]*target:bg-primary/5[^"]*"`)

// versionAnchors are the versions a history page lists, in order, by the
// anchor each row holds.
func versionAnchors(body string) []string {
	out := []string{}
	for _, m := range versionAnchor.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

// versionPanel is the details panel of version n's row.
func versionPanel(t *testing.T, body string, n int64) string {
	t.Helper()
	_, after, ok := strings.Cut(body, `<div id="feed-v`+strconv.FormatInt(n, 10)+`"`)
	if !ok {
		t.Fatalf("no panel for v%d", n)
	}
	panel, _, _ := strings.Cut(after, "</li>")
	return panel
}

// hammerVersions are versions newest..1 of an item, each named for its
// number and made by user.
func hammerVersions(newest, user int64) []keptItem {
	out := []keptItem{}
	for v := newest; v >= 1; v-- {
		out = append(out, keptItem{version: v, name: "Hammer " + strconv.FormatInt(v, 10), by: user})
	}
	return out
}

func TestAccountHistoryAndTokensTurnTheirOwnPages(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addSignIns(t, 25)
	s.makeTokens(t, s.userOf(t, root), 25)
	rootID := s.rootID(t)
	total := s.queryCount(t, `SELECT count(*) FROM action_audit
		WHERE user_id = ?1 OR id IN (SELECT action_id FROM action_audit_subjects WHERE user_id = ?1)`, rootID)
	if total <= 40 {
		t.Fatalf("root has %d actions, want more than two pages", total)
	}

	first := rowIDs(t, s.do(t, http.MethodGet, "/account", nil, root).Body.String())
	body := s.do(t, http.MethodGet, "/account?history.page=2", nil, root).Body.String()
	second := rowIDs(t, body)
	if len(first) != 20 || len(second) != 20 || second[0] >= first[19] {
		t.Fatalf("pages list %v then %v, want 20 each, the second older", first, second)
	}
	for _, want := range []string{
		fmt.Sprintf("Showing 21–40 of %d", total), fmt.Sprintf("%d</span> actions", total), "Showing 1–20 of 25",
		`href="/account?history.page=3"`, `href="/account?history.page=2&amp;tokens.page=2"`,
		`id="table-history"`, `hx-target="#table-history"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page 2 of the history is missing %q", want)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/account?history.page=2&tokens.page=2", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-history")
	req.AddCookie(session(root))
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	fragment := rec.Body.String()
	if got := rowIDs(t, fragment); len(got) != 20 || got[0] != second[0] {
		t.Errorf("htmx answer lists %v, want page 2's rows", got)
	}
	for _, absent := range []string{"<html", "API tokens", `id="table-tokens"`, "Sessions"} {
		if strings.Contains(fragment, absent) {
			t.Errorf("htmx answer holds %q", absent)
		}
	}
}

func TestAccountHistoryShowsNothingOfOtherUsers(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	s.addSignIns(t, 3)
	s.addItem(t, catalog.NewItem{SKU: "SECRET-1", Name: "Secret lamp"})
	clerk := s.signInClerk(t)
	clerkID := s.userByName(t, "clerk")
	rootID := strconv.FormatInt(s.rootID(t), 10)
	if body := s.do(t, http.MethodGet, "/account", nil, root).Body.String(); !strings.Contains(body, "Secret lamp") {
		t.Fatal("root's own history does not show the item root made")
	}
	// The history is the session's user's whatever the address asks for.
	for _, path := range []string{"/account", "/account?user=" + rootID, "/account?user_id=" + rootID + "&history.page=2"} {
		t.Run(path, func(t *testing.T) {
			body := s.do(t, http.MethodGet, path, nil, clerk).Body.String()
			ids := rowIDs(t, body)
			if len(ids) == 0 {
				t.Fatal("clerk's history is empty, want their own actions")
			}
			for _, id := range ids {
				if n := s.queryCount(t, `SELECT count(*) FROM action_audit WHERE id = ?1
					AND (user_id = ?2 OR id IN (SELECT action_id FROM action_audit_subjects WHERE user_id = ?2))`, id, clerkID); n != 1 {
					t.Errorf("clerk's history lists action %d, which is neither theirs nor about them", id)
				}
			}
			for _, absent := range []string{"Secret lamp", "192.0.2.9", "set up Invend"} {
				if strings.Contains(body, absent) {
					t.Errorf("clerk's history shows %q", absent)
				}
			}
		})
	}
}

func TestAccountHistoryShowsAnEmptyStateForANewAccount(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	newcomer := s.signInWithoutHistory(t, "newcomer")
	rec := s.do(t, http.MethodGet, "/account", nil, newcomer)
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`id="table-history"`, "No history yet", "What you do, and what others do to your account", "0</span> actions"} {
		if !strings.Contains(body, want) {
			t.Errorf("a new account's page is missing %q", want)
		}
	}
	for _, absent := range []string{"data-feed-list", `id="table-history-prev"`, "latest"} {
		if strings.Contains(body, absent) {
			t.Errorf("a new account's page shows %q", absent)
		}
	}
}

func TestItemHistoryDiffsTheLastRowAgainstTheNextPage(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.storeVersions(t, "PAGE-1", hammerVersions(25, s.rootID(t))...)
	path := fmt.Sprintf("/items/%d/history", id)

	first := s.do(t, http.MethodGet, path, nil, root).Body.String()
	anchors := versionAnchors(first)
	if len(anchors) != 20 || anchors[0] != "25" || anchors[19] != "6" {
		t.Fatalf("page 1 lists versions %v, want 25 down to 6", anchors)
	}
	last := versionPanel(t, first, 6)
	for _, want := range []string{"Changes from v5", "Hammer 5", "Hammer 6"} {
		if !strings.Contains(last, want) {
			t.Errorf("v6, the page's last row, is missing %q", want)
		}
	}
	for _, want := range []string{"Showing 1–20 of 25", "25</span> versions", `href="` + path + `?history.page=2"`} {
		if !strings.Contains(first, want) {
			t.Errorf("page 1 is missing %q", want)
		}
	}
	second := s.do(t, http.MethodGet, path+"?history.page=2", nil, root).Body.String()
	if got := versionAnchors(second); strings.Join(got, ",") != "5,4,3,2,1" {
		t.Errorf("page 2 lists versions %v, want 5 down to 1", got)
	}
	if panel := versionPanel(t, second, 1); !strings.Contains(panel, "Created with") {
		t.Error("v1 does not show the item it was created as")
	}
}

func TestItemHistoryShowsNoAddressSessionOrToken(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	clerk := s.signInClerk(t)
	id := s.storeVersions(t, "PRIV-1", hammerVersions(3, s.rootID(t))...)
	for name, token := range map[string]string{"root": root, "clerk": clerk} {
		t.Run(name, func(t *testing.T) {
			for _, path := range []string{fmt.Sprintf("/items/%d/history", id), fmt.Sprintf("/items/%d/history/2", id)} {
				body := s.do(t, http.MethodGet, path, nil, token).Body.String()
				for _, absent := range []string{"198.51.100.77", "Scanner-31", "#31", "How and where", "/account#table-tokens"} {
					if strings.Contains(body, absent) {
						t.Errorf("%s shows %q", path, absent)
					}
				}
				if !strings.Contains(body, ">Token</span>") {
					t.Errorf("%s does not say the version was made through a token", path)
				}
			}
		})
	}
}

func TestItemHistoryOfAnUnknownItemIsNotFound(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.storeVersions(t, "KNOWN-1", hammerVersions(2, 0)...)
	for _, path := range []string{
		"/items/999999/history", fmt.Sprintf("/items/0%d/history", id), "/items/abc/history", "/items/0/history", "/items/-1/history",
	} {
		t.Run(path, func(t *testing.T) {
			s.wantUnknownPage(t, s.do(t, http.MethodGet, path, nil, root), root)
		})
	}
}

func TestItemHistoryOfAnItemNeverChangedSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	item := s.addItem(t, catalog.NewItem{SKU: "NEW-1", Name: "Mug"})
	body := s.do(t, http.MethodGet, fmt.Sprintf("/items/%d/history", item.ID), nil, root).Body.String()
	for _, want := range []string{
		"This item has never been changed", `<span class="font-mono">v2</span>`, "1</span> version <span", "created 0 min ago",
		"created this item", "Created with",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("history is missing %q", want)
		}
	}
	if strings.Contains(body, `aria-label="Pagination"`) {
		t.Error("an item never changed has a pager")
	}
}

func TestItemHistoryRowsAnchorEachVersion(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.storeVersions(t, "ANCHOR-1", hammerVersions(3, s.rootID(t))...)
	body := s.do(t, http.MethodGet, fmt.Sprintf("/items/%d/history", id), nil, root).Body.String()
	if got := strings.Join(versionAnchors(body), ","); got != "3,2,1" {
		t.Errorf("rows anchor versions %s, want 3,2,1", got)
	}
	for _, n := range []int{3, 2, 1} {
		tile := fmt.Sprintf(`<a href="/items/%d/history/%d" class="grid place-items-center h-10 w-16`, id, n)
		view := fmt.Sprintf(`<a href="/items/%d/history/%d" class="btn btn-sm gap-1">View version <span class="font-mono">v%d</span>`, id, n, n)
		if !strings.Contains(body, tile) || !strings.Contains(body, view) {
			t.Errorf("v%d has no tile and View link to its page", n)
		}
	}
}

// pastVersions is an item at v5 whose oldest kept version is v3.
func (s *testSite) pastVersions(t *testing.T) int64 {
	t.Helper()
	return s.storeVersions(t, "PAST-1", hammerVersions(5, s.rootID(t))[:3]...)
}

func TestItemVersionOutsideTheRecordedRangeIsNotFound(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.pastVersions(t)
	if rec := s.do(t, http.MethodGet, fmt.Sprintf("/items/%d/history/3", id), nil, root); rec.Code != http.StatusOK {
		t.Fatalf("the oldest kept version got %d, want 200", rec.Code)
	}
	for _, n := range []string{"2", "1", "6", "0", "03", "-1", "abc", "99999999999999999999"} {
		path := fmt.Sprintf("/items/%d/history/%s", id, n)
		t.Run(path, func(t *testing.T) {
			s.wantUnknownPage(t, s.do(t, http.MethodGet, path, nil, root), root)
		})
	}
	t.Run("an unknown item", func(t *testing.T) {
		s.wantUnknownPage(t, s.do(t, http.MethodGet, "/items/999999/history/1", nil, root), root)
	})
}

func TestItemVersionLinksItsNeighbours(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.pastVersions(t)
	link := func(n int, rel, words string) string {
		return fmt.Sprintf(`<a href="/items/%d/history/%d" class="btn btn-sm join-item gap-1" rel="%s">`, id, n, rel) + words
	}
	tests := []struct {
		n      int
		want   []string
		absent []string
	}{
		{n: 4, want: []string{
			link(3, "prev", "<svg"), "Previous <span class=\"font-mono\">v3</span>",
			link(5, "next", "Next <span class=\"font-mono\">v5</span>"), fmt.Sprintf(`href="/items/%d/history#v4"`, id),
			"Back to history",
		}},
		{n: 3, want: []string{"disabled>", "Previous</button>", "First version", "is the oldest kept"}, absent: []string{`rel="prev"`}},
		{n: 5, want: []string{"Next<svg", `rel="prev"`}, absent: []string{`rel="next"`}},
	}
	for _, tt := range tests {
		t.Run("v"+strconv.Itoa(tt.n), func(t *testing.T) {
			body := s.do(t, http.MethodGet, fmt.Sprintf("/items/%d/history/%d", id, tt.n), nil, root).Body.String()
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(body, absent) {
					t.Errorf("page shows %q", absent)
				}
			}
		})
	}
}

func TestItemVersionOfTheCurrentVersionSaysSo(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.pastVersions(t)
	body := s.do(t, http.MethodGet, fmt.Sprintf("/items/%d/history/5", id), nil, root).Body.String()
	for _, want := range []string{
		"This is the current version", `(<span class="font-mono">v5</span> of 5)`,
		fmt.Sprintf(`<a href="/items/%d" class="btn btn-sm">Open the item</a>`, id), "Changes from <span class=\"font-mono\">v4</span>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("current version's page is missing %q", want)
		}
	}
	if strings.Contains(body, "a past version") {
		t.Error("the current version calls itself a past one")
	}
}

var formTag = regexp.MustCompile(`<form[^>]*>`)

func TestItemVersionOfAPastVersionIsReadOnly(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.storeVersions(t, "READ-1",
		keptItem{version: 2, name: "Desk lamp", price: new(int64(1250)), image: new(int64(22)), by: s.rootID(t)},
		keptItem{version: 1, name: "Lamp", price: new(int64(1000)), image: new(int64(22)), by: s.rootID(t)})
	body := s.do(t, http.MethodGet, fmt.Sprintf("/items/%d/history/1", id), nil, root).Body.String()
	for _, want := range []string{
		"You are viewing", "version 1 of 2", "(a past version, read-only)",
		fmt.Sprintf(`<a href="/items/%d" class="btn btn-sm">Go to the current version</a>`, id), "&nbsp;10.00",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("past version's page is missing %q", want)
		}
	}
	// The only form is the layout's sign-out.
	for _, form := range formTag.FindAllString(body, -1) {
		if !strings.Contains(form, `action="/sign-out"`) {
			t.Errorf("page has a form %s", form)
		}
	}
	for _, absent := range []string{
		"/edit", "/archive", "/unarchive", "/image/remove", `name="version"`, "selling_price", "<dialog", "Upload image",
	} {
		if strings.Contains(body, absent) {
			t.Errorf("a past version's page holds %q", absent)
		}
	}
}

func TestItemVersionShowsTheFirstVersionWithoutChanges(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.storeVersions(t, "FIRST-1", hammerVersions(2, s.rootID(t))...)
	body := s.do(t, http.MethodGet, fmt.Sprintf("/items/%d/history/1", id), nil, root).Body.String()
	for _, want := range []string{"First version", "This is version 1: the item as it was created.", "created this item", "Previous</button>"} {
		if !strings.Contains(body, want) {
			t.Errorf("first version's page is missing %q", want)
		}
	}
	if strings.Contains(body, "Changes from") {
		t.Error("the first version shows changes")
	}
}

// The mockup's edge cases, each stored as the history tables would hold it
// and checked on the page that shows it.
func TestItemHistoryPagesShowEachMockupEdgeCase(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	s.setUp(t)
	clerk := s.signInClerk(t)
	by := s.rootID(t)
	name200 := strings.Repeat("Heavy duty forged claw hammer ", 7)[:200]
	tags20 := []string{}
	for i := range 19 {
		tags20 = append(tags20, fmt.Sprintf("tag-%02d", i+1))
	}
	tag50 := strings.Repeat("z", 50)
	tags20 = append(tags20, tag50)
	const arabic = "مطرقة حديد ثقيلة"
	const literal = `<script>alert(1)</script> & "q"`
	unbroken := strings.Repeat("ABCDEFGHIJ", 18)
	tests := []struct {
		name     string
		versions []keptItem
		path     string // after /items/{id}
		want     []string
		absent   []string
	}{
		{name: "a 200-character name", versions: []keptItem{{version: 1, name: name200, by: by}}, path: "/history",
			want: []string{`class="inline-block max-w-40 sm:max-w-md truncate" title="` + name200 + `"`, `title="` + name200 + `">` + name200 + `</h2>`}},
		{name: "20 tags, one of 50 characters", versions: []keptItem{{version: 1, name: "Tagged", tags: tags20, by: by}}, path: "/history/1",
			want: []string{"Tags (20)", `<bdi dir="auto">` + tag50 + `</bdi>`, `<bdi dir="auto">tag-01</bdi>`}},
		{name: "a price at the cap", versions: []keptItem{{version: 1, name: "Dear", price: new(int64(1_000_000_000_000_000)), by: by}}, path: "/history/1",
			want: []string{"&nbsp;10,000,000,000,000.00", "Listed price (USD)"}},
		{name: "a removed image", versions: []keptItem{
			{version: 3, name: "Lamp", by: by}, {version: 2, name: "Lamp", image: new(int64(22)), by: by},
		}, path: "/history", want: []string{"removed the image", `href="/images/22" target="_blank" rel="noopener"`, "<span>removed</span>"}},
		{name: "a version without its image", versions: []keptItem{
			{version: 3, name: "Lamp", by: by}, {version: 2, name: "Lamp", image: new(int64(22)), by: by},
		}, path: "/history/3", want: []string{"No image in this version"}, absent: []string{`alt="Lamp"`, ">Open image"}},
		{name: "a version with an image", versions: []keptItem{
			{version: 3, name: "Lamp", by: by}, {version: 2, name: "Lamp", image: new(int64(22)), by: by},
		}, path: "/history/2", want: []string{`<a href="/images/22" target="_blank" rel="noopener"`, `<img src="/images/22" alt="Lamp"`}},
		{name: "Arabic text", versions: []keptItem{
			{version: 2, name: arabic, description: "Steel " + arabic + " hammer", by: by}, {version: 1, name: "Hammer", by: by},
		}, path: "/history/2", want: []string{`<h2 dir="auto"`, `<bdi dir="auto">` + arabic + `</bdi>`, `<p dir="auto" class="opacity-80 wrap-anywhere whitespace-pre-line">Steel ` + arabic}},
		{name: "literal script text and a 180-character unbroken string", versions: []keptItem{
			{version: 2, name: literal, description: "Steel " + unbroken, by: by}, {version: 1, name: "Hammer", description: "Steel", by: by},
		}, path: "/history", want: []string{"&lt;script&gt;alert(1)&lt;/script&gt; &amp; &#34;q&#34;", unbroken, "wrap-anywhere"},
			absent: []string{"<script>alert(1)"}},
		{name: "version 23417", versions: []keptItem{
			{version: 23417, name: "Hammer B", by: by}, {version: 23416, name: "Hammer A", by: by},
		}, path: "/history", want: []string{`<li id="v23417"`, "Changes from v23416", ">v23417</a>", "2</span> versions"}},
		{name: "version 23417's own page", versions: []keptItem{
			{version: 23417, name: "Hammer B", archived: true, by: by}, {version: 23416, name: "Hammer A", by: by},
		}, path: "/history/23417", want: []string{
			"This is the current version", `(<span class="font-mono">v23417</span> of 23417)`, "/history/23416", "archived</span>",
		}},
		{name: "a version with no recorded action", versions: []keptItem{
			{version: 2, name: "Hammer B"}, {version: 1, name: "Hammer A", by: by},
		}, path: "/history", want: []string{"Who and how weren't recorded", "Name was changed"}},
		{name: "a version page with no recorded action", versions: []keptItem{
			{version: 2, name: "Hammer B"}, {version: 1, name: "Hammer A", by: by},
		}, path: "/history/2", want: []string{"Who made this version wasn't recorded", "Changes from <span class=\"font-mono\">v1</span>"}},
		{name: "the first version", versions: []keptItem{{version: 2, name: "Hammer B", by: by}, {version: 1, name: "Hammer A", by: by}},
			path: "/history", want: []string{"created this item", "Created with"}},
		{name: "the oldest kept version", versions: []keptItem{{version: 5, name: "Hammer B", by: by}, {version: 4, name: "Hammer A", by: by}},
			path: "/history", want: []string{"is the oldest version kept", "Values at this version"}},
		{name: "only v1", versions: []keptItem{{version: 1, name: "Mug", by: by}}, path: "/history",
			want: []string{"This item has never been changed"}, absent: []string{`aria-label="Pagination"`}},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := s.storeVersions(t, "EDGE-"+strconv.Itoa(i), tt.versions...)
			rec := s.do(t, http.MethodGet, fmt.Sprintf("/items/%d%s", id, tt.path), nil, clerk)
			if rec.Code != http.StatusOK {
				t.Fatalf("got %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("page is missing %q", want)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(body, absent) {
					t.Errorf("page shows %q", absent)
				}
			}
			wantNoInlineScriptOrStyle(t, body)
		})
	}
}

// wantNoInlineScriptOrStyle checks body runs under a CSP that allows no
// inline script or style.
func wantNoInlineScriptOrStyle(t *testing.T, body string) {
	t.Helper()
	rest := strings.ToLower(scriptTag.ReplaceAllString(body, ""))
	for _, banned := range []string{"<script", "style=", "<style", "javascript:"} {
		if strings.Contains(rest, banned) {
			t.Errorf("page contains %q", banned)
		}
	}
	if m := eventHandler.FindString(body); m != "" {
		t.Errorf("page has an event handler attribute: %q", m)
	}
}

func TestHistoryPagesCarryNoInlineScriptOrStyle(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	_, root := s.setUp(t)
	id := s.storeVersions(t, "CSP-1",
		keptItem{version: 2, name: hostile, description: hostile, unit: hostile, category: hostile, tags: []string{hostile}, by: s.rootID(t)},
		keptItem{version: 1, name: "Lamp", by: s.rootID(t)})
	for _, path := range []string{"/account", fmt.Sprintf("/items/%d/history", id), fmt.Sprintf("/items/%d/history/2", id), fmt.Sprintf("/items/%d/history/1", id)} {
		t.Run(path, func(t *testing.T) {
			body := s.do(t, http.MethodGet, path, nil, root).Body.String()
			wantNoInlineScriptOrStyle(t, body)
			if strings.Contains(path, "/items/") && !strings.HasSuffix(path, "/1") && !strings.Contains(body, "&#34;&gt;&lt;script&gt;") {
				t.Error("the hostile name is not shown escaped")
			}
		})
	}
}

// historySampleRows are an item's versions as the history sample pages show
// them: one by mona, one with no action, and the first.
func historySampleRows() []feedRow {
	return itemHistoryRows([]catalog.ItemVersion{
		hammerVersion(3, hostile, monaEdit()), hammerVersion(2, "Claw hammer", nil), hammerVersion(1, "Hammer", monaEdit()),
	}, nil, feedItem, prices{}, feedLookups(false))
}

// versionSample is the page of version n of an item whose current version
// is latest, as the render samples show it.
func versionSample(n, latest int64) itemVersionPage {
	cur := hammerVersion(n, hostile, monaEdit())
	cur.Item.Description, cur.Item.Category, cur.Item.Tags = hostile, hostile, []string{hostile, "steel"}
	cur.Item.SellingPrice, cur.Item.ImageID = new(int64(1250)), new(int64(22))
	var prev *catalog.Item
	if n > 1 {
		p := hammerVersion(n-1, "Hammer", nil).Item
		prev = &p
	}
	money := prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}}
	p := itemVersionPage{
		viewer: viewer{Username: hostile}, prices: money, Item: cur.Item, Number: n, Latest: latest,
		Row:         versionRow(cur, prev, feedItem, money, feedLookups(false)),
		HistoryHref: versionInHistory(feedItem, n, latest),
	}
	if prev != nil {
		p.PrevHref = itemVersionHref(feedItem, n-1)
	}
	if n < latest {
		p.NextHref = itemVersionHref(feedItem, n+1)
	}
	return p
}

// accountHistorySample is an account's history as the render sample shows
// it: the viewer's own sign-in, and root deactivating them with a note.
func accountHistorySample() feedList {
	own := bySession(feedMona, "session.sign_in", "sessions", 78)
	own.ID = 2
	byRoot := about(bySession(feedRoot, "user.deactivate", "users", feedMona), feedMona, hostile)
	byRoot.ID = 1
	return feedList{Label: "Your account history, newest first", Rows: accountRows([]audit.Entry{own, byRoot}, feedMona, feedLookups(false))}
}

func TestVersionInHistoryFindsTheVersionsPage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		n, latest int64
		want      string
	}{
		{n: 5, latest: 5, want: "/items/42/history#v5"},
		{n: 1, latest: 20, want: "/items/42/history#v1"},
		{n: 1, latest: 21, want: "/items/42/history?history.page=2#v1"},
		{n: 23376, latest: 23417, want: "/items/42/history?history.page=3#v23376"},
	}
	for _, tt := range tests {
		if got := versionInHistory(42, tt.n, tt.latest); got != tt.want {
			t.Errorf("versionInHistory(42, %d, %d) = %q, want %q", tt.n, tt.latest, got, tt.want)
		}
	}
}
