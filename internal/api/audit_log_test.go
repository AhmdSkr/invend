package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

// auditPage is a page of GET /api/v1/audit, each item kept as a map so a
// field's absence and its null can be told apart.
type auditPage struct {
	Items []map[string]any `json:"items"`
	Next  string           `json:"next"`
}

func readAuditPage(t *testing.T, f *fixture, target, secret string) auditPage {
	t.Helper()
	rec := f.get(target, secret)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: status = %d, want 200 (body %q)", target, rec.Code, rec.Body)
	}
	var p auditPage
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("body %q: %v", rec.Body, err)
	}
	return p
}

// actionIDs lists the recorded actions' IDs, newest first, straight from
// the table.
func (f *fixture) actionIDs() []int64 {
	f.t.Helper()
	rows, err := f.db.QueryContext(f.t.Context(), "SELECT id FROM action_audit ORDER BY id DESC")
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			f.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return ids
}

// recordAction writes one action with its effects and subjects, as a store
// would, and returns its ID.
func (f *fixture) recordAction(who audit.Actor, a audit.Action, effects []audit.Effect, subjects []audit.Subject) int64 {
	f.t.Helper()
	tx, err := f.db.BeginTx(f.t.Context(), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	defer tx.Rollback()
	rec, err := audit.Record(f.t.Context(), tx, who, a)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, e := range effects {
		if err := rec.Effect(f.t.Context(), tx, e.Name, e.Resource, e.ResourceID); err != nil {
			f.t.Fatal(err)
		}
	}
	for _, s := range subjects {
		if err := rec.Subject(f.t.Context(), tx, s.UserID, s.Note); err != nil {
			f.t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		f.t.Fatal(err)
	}
	return rec.ID()
}

func pageIDs(items []map[string]any) []int64 {
	ids := []int64{}
	for _, it := range items {
		ids = append(ids, int64(it["id"].(float64)))
	}
	return ids
}

func TestAuditListsActionsNewestFirstForRoot(t *testing.T) {
	f := newFixture(t)
	secret, tok := f.token(f.root(), auth.ScopeRead)
	lamp := f.item(catalog.NewItem{SKU: "A", Name: "Lamp"})
	f.item(catalog.NewItem{SKU: "B", Name: "Desk"})

	p := readAuditPage(t, f, "/api/v1/audit", secret)
	if got, want := pageIDs(p.Items), f.actionIDs(); !slices.Equal(got, want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	if p.Next != "" {
		t.Errorf("next = %q on the only page", p.Next)
	}

	created := map[string]any{}
	for _, it := range p.Items {
		if it["action"] == "item.create" && it["resource_id"] == float64(lamp.ID) {
			created = it
		}
	}
	want := map[string]any{
		"id":          created["id"],
		"at":          created["at"],
		"user_id":     float64(f.root().ID),
		"via":         "session",
		"session_id":  float64(1),
		"token_id":    nil,
		"token_label": nil,
		"address":     nil,
		"action":      "item.create",
		"resource":    "items",
		"resource_id": float64(lamp.ID),
		"version":     float64(1),
		"effects":     []any{},
		"subjects":    []any{},
	}
	if !reflect.DeepEqual(created, want) {
		t.Errorf("item.create = %v, want %v", created, want)
	}

	p = readAuditPage(t, f, "/api/v1/audit?resource=tokens&resource_id="+itoa(tok.ID), secret)
	if len(p.Items) != 1 || p.Items[0]["action"] != "token.create" {
		t.Errorf("filtered to the token = %v, want its token.create alone", p.Items)
	}
	p = readAuditPage(t, f, "/api/v1/audit?resource=items", secret)
	if len(p.Items) != 2 {
		t.Errorf("filtered to items = %d actions, want 2", len(p.Items))
	}
}

func TestAuditIsAnUnknownPathForOtherTokens(t *testing.T) {
	f := newFixture(t)
	f.root()
	secret, _ := f.token(f.user("ann"), auth.ScopeReadWrite)
	unknown := f.get("/api/v1/nope", secret)
	readProblem(t, unknown, http.StatusNotFound)

	for _, tt := range []struct{ method, target string }{
		{http.MethodGet, "/api/v1/audit"},
		{http.MethodGet, "/api/v1/audit?resource=widgets"},
		{http.MethodGet, "/api/v1/audit?limit=bad"},
		{http.MethodPost, "/api/v1/audit"},
		{http.MethodDelete, "/api/v1/audit"},
	} {
		t.Run(tt.method+" "+tt.target, func(t *testing.T) {
			rec := f.send(tt.method, tt.target, secret, nil)
			if rec.Code != unknown.Code || rec.Body.String() != unknown.Body.String() {
				t.Errorf("answer = %d %q, want %d %q", rec.Code, rec.Body, unknown.Code, unknown.Body)
			}
			if !headersEqual(rec.Header(), unknown.Header()) {
				t.Errorf("headers = %v, want %v", rec.Header(), unknown.Header())
			}
		})
	}
}

func TestAuditRefusesAnUnreadableFilter(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)

	tests := []struct {
		name  string
		query string
	}{
		{"a user that is not a number", "user=ann"},
		{"user zero", "user=0"},
		{"a negative user", "user=-1"},
		{"a user with a leading zero", "user=01"},
		{"a user with a sign", "user=%2B1"},
		{"an empty user", "user="},
		{"user twice", "user=1&user=1"},
		{"a resource not recorded", "resource=widgets"},
		{"a resource in the wrong case", "resource=Items"},
		{"resource twice", "resource=items&resource=items"},
		{"a resource ID without a resource", "resource_id=1"},
		{"a resource ID that is not a number", "resource=items&resource_id=x"},
		{"resource ID zero", "resource=items&resource_id=0"},
		{"resource ID twice", "resource=items&resource_id=1&resource_id=1"},
		{"a bad cursor", "cursor=nope"},
		{"a bad limit", "limit=0"},
		{"an unreadable query", "user=%zz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			readProblem(t, f.get("/api/v1/audit?"+tt.query, secret), http.StatusBadRequest)
		})
	}
}

func TestAuditPagesByCursor(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)
	for _, sku := range []string{"A", "B", "C", "D"} {
		f.item(catalog.NewItem{SKU: sku, Name: "Item " + sku})
	}
	want := f.actionIDs()

	var got []int64
	target := "/api/v1/audit?limit=2"
	for pages := 0; target != ""; pages++ {
		if pages > len(want) {
			t.Fatal("the pages never end")
		}
		p := readAuditPage(t, f, target, secret)
		if len(p.Items) > 2 {
			t.Fatalf("page of %d, want at most 2", len(p.Items))
		}
		got = append(got, pageIDs(p.Items)...)
		target = p.Next
		if pages == 0 {
			// An action recorded between pages is newer than the cursor,
			// so it shifts nothing.
			f.item(catalog.NewItem{SKU: "E", Name: "Late"})
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("ids over every page = %v, want %v", got, want)
	}
}

func TestAuditCarriesEffectsAndSubjectsAsArrays(t *testing.T) {
	f := newFixture(t)
	root := f.root()
	ann := f.user("ann")
	secret, _ := f.token(root, auth.ScopeRead)
	f.item(catalog.NewItem{SKU: "A", Name: "Lamp"})
	version := int64(2)
	id := f.recordAction(f.actor(),
		audit.Action{Name: "user.deactivate", Resource: "users", ResourceID: ann.ID, Version: &version},
		[]audit.Effect{
			{Name: "session.ended", Resource: "sessions", ResourceID: 4},
			{Name: "token.revoked", Resource: "tokens", ResourceID: 8},
		},
		[]audit.Subject{{UserID: ann.ID, Note: `Deactivated "for now" <b>`}},
	)

	p := readAuditPage(t, f, "/api/v1/audit", secret)
	var deactivated map[string]any
	for _, it := range p.Items {
		if it["id"] == float64(id) {
			deactivated = it
			continue
		}
		_, isEffects := it["effects"].([]any)
		_, isSubjects := it["subjects"].([]any)
		if !isEffects || !isSubjects {
			t.Errorf("action %v: effects %v and subjects %v, want arrays", it["id"], it["effects"], it["subjects"])
		}
		isPlain := it["action"] == "item.create"
		if isPlain && (!reflect.DeepEqual(it["effects"], []any{}) || !reflect.DeepEqual(it["subjects"], []any{})) {
			t.Errorf("item.create: effects %v and subjects %v, want empty arrays", it["effects"], it["subjects"])
		}
	}
	wantEffects := []any{
		map[string]any{"effect": "session.ended", "resource": "sessions", "resource_id": float64(4)},
		map[string]any{"effect": "token.revoked", "resource": "tokens", "resource_id": float64(8)},
	}
	if !reflect.DeepEqual(deactivated["effects"], wantEffects) {
		t.Errorf("effects = %v, want %v", deactivated["effects"], wantEffects)
	}
	wantSubjects := []any{map[string]any{"user_id": float64(ann.ID), "note": `Deactivated "for now" <b>`}}
	if !reflect.DeepEqual(deactivated["subjects"], wantSubjects) {
		t.Errorf("subjects = %v, want %v", deactivated["subjects"], wantSubjects)
	}
}

func TestNoAPIRouteWritesTheAuditOrHistory(t *testing.T) {
	for pattern := range newAPI(Options{}).routes {
		method, path, _ := strings.Cut(pattern, " ")
		isAuditOrHistory := strings.HasPrefix(path, "/api/v1/audit") || strings.Contains(path, "/versions")
		if isAuditOrHistory && method != http.MethodGet {
			t.Errorf("route %q writes the audit or history", pattern)
		}
	}

	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeReadWrite)
	item := f.item(catalog.NewItem{SKU: "A", Name: "Lamp"})
	tables := []string{"action_audit", "system_audit", "action_audit_subjects",
		"items_history", "users_history", "currency_history"}
	counts := func() map[string]int {
		got := map[string]int{}
		for _, table := range tables {
			var n int
			if err := f.db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
				t.Fatal(err)
			}
			got[table] = n
		}
		return got
	}
	before := counts()
	for _, target := range []string{
		"/api/v1/audit",
		itemPath(item.ID) + "/versions",
		itemPath(item.ID) + "/versions/1",
	} {
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
			t.Run(method+" "+target, func(t *testing.T) {
				rec := f.send(method, target, secret, strings.NewReader(`{}`))
				readProblem(t, rec, http.StatusMethodNotAllowed)
			})
		}
	}
	if after := counts(); !reflect.DeepEqual(after, before) {
		t.Errorf("row counts = %v, want %v", after, before)
	}
}
