package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"testing"

	"github.com/AhmdSkr/invend/internal/auth"
)

// utcSecond is how every time is written.
var utcSecond = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$`)

// readJSON checks rec is a 200 JSON answer and decodes it into a map, so a
// field's absence and its null can be told apart.
func readJSON(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not JSON: %v", rec.Body, err)
	}
	return body
}

func TestMeDescribesTheCallerAndItsToken(t *testing.T) {
	f := newFixture(t)
	f.root()
	ann := f.user("ann")
	never, neverTok := f.token(ann, auth.ScopeRead)
	expiringTok, expiring, err := f.tokens.Create(
		t.Context(),
		f.actor(),
		ann,
		"short",
		auth.ScopeReadWrite,
		auth.Expiry30Days,
	)
	if err != nil {
		t.Fatal(err)
	}

	body := readJSON(t, f.get("/api/v1/me", never))
	keys := []string{}
	for k := range body {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if want := []string{"created_at", "id", "is_root", "name", "token"}; !slices.Equal(keys, want) {
		t.Errorf("fields = %v, want %v", keys, want)
	}
	if body["id"] != float64(ann.ID) || body["name"] != "ann" || body["is_root"] != false {
		t.Errorf("me = %v, want ann, not root", body)
	}
	if s, _ := body["created_at"].(string); !utcSecond.MatchString(s) {
		t.Errorf("created_at = %v, want RFC 3339 in UTC", body["created_at"])
	}
	tok, _ := body["token"].(map[string]any)
	expires, present := tok["expires_at"]
	if tok["id"] != float64(neverTok.ID) || tok["scope"] != "read" || !present || expires != nil {
		t.Errorf("token = %v, want id %d, scope read and expires_at null", tok, neverTok.ID)
	}

	tok, _ = readJSON(t, f.get("/api/v1/me", expiring))["token"].(map[string]any)
	want := expiringTok.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z")
	if tok["scope"] != "read-write" || tok["expires_at"] != want {
		t.Errorf("token = %v, want scope read-write and expires_at %s", tok, want)
	}
}

func TestListUsersPagesThroughEveryUser(t *testing.T) {
	f := newFixture(t)
	root := f.root()
	secret, _ := f.token(root, auth.ScopeRead)
	for _, name := range []string{"carol", "bob", "alice", "dave"} {
		f.user(name)
	}
	everyone, err := f.users.ListAfter(t.Context(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.users.Deactivate(t.Context(), f.actor(), everyone[2].ID, versionOf(t, f.users, everyone[2].ID)); err != nil { // bob
		t.Fatal(err)
	}

	var names []string
	var deactivated []string
	versions := map[string]float64{}
	pages := 0
	for target := "/api/v1/users?limit=2"; target != ""; pages++ {
		if pages > 5 {
			t.Fatal("the pages never end")
		}
		body := readJSON(t, f.get(target, secret))
		items, _ := body["items"].([]any)
		for _, item := range items {
			u := item.(map[string]any)
			names = append(names, u["name"].(string))
			versions[u["name"].(string)], _ = u["version"].(float64)
			at, present := u["deactivated_at"]
			if !present {
				t.Errorf("%v has no deactivated_at", u)
			}
			if at != nil {
				deactivated = append(deactivated, u["name"].(string))
			}
		}
		next, present := body["next"]
		if present && next == "" {
			t.Errorf("next is present but empty")
		}
		target, _ = next.(string)
	}

	if want := []string{"root", "carol", "bob", "alice", "dave"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	if !slices.Equal(deactivated, []string{"bob"}) {
		t.Errorf("deactivated = %v, want [bob]", deactivated)
	}
	if want := map[string]float64{"root": 1, "carol": 1, "bob": 2, "alice": 1, "dave": 1}; !maps.Equal(versions, want) {
		t.Errorf("versions = %v, want %v", versions, want)
	}
	if pages != 3 {
		t.Errorf("pages = %d, want 3", pages)
	}

	body := readJSON(t, f.get("/api/v1/users?limit=5", secret))
	if _, present := body["next"]; present {
		t.Errorf("a page holding the last user has next: %v", body)
	}
	body = readJSON(t, f.get("/api/v1/users", secret))
	if items, _ := body["items"].([]any); len(items) != 5 {
		t.Errorf("the default page holds %d users, want 5", len(items))
	}
	body = readJSON(t, f.get("/api/v1/users?cursor="+encodeCursor(999), secret))
	if items, ok := body["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("past the end: items = %v, want []", body["items"])
	}
}

func TestListUsersRefusesABadLimitOrCursor(t *testing.T) {
	f := newFixture(t)
	secret, _ := f.token(f.root(), auth.ScopeRead)

	for _, query := range []string{"limit=0", "limit=101", "limit=x", "limit=1&limit=2", "cursor=", "cursor=zz!", "cursor=MA"} {
		t.Run(query, func(t *testing.T) {
			readProblem(t, f.get("/api/v1/users?"+query, secret), http.StatusBadRequest)
		})
	}
}

func TestGetUserReturnsOneUser(t *testing.T) {
	f := newFixture(t)
	root := f.root()
	ann := f.user("ann")
	secret, _ := f.token(root, auth.ScopeRead)
	if err := f.users.Deactivate(t.Context(), f.actor(), ann.ID, versionOf(t, f.users, ann.ID)); err != nil {
		t.Fatal(err)
	}

	rec := f.get("/api/v1/users/"+itoa(root.ID), secret)
	if got := rec.Header().Get("ETag"); got != `"1"` {
		t.Errorf("root's ETag = %q, want its version 1, quoted", got)
	}
	body := readJSON(t, rec)
	if body["version"] != float64(1) {
		t.Errorf("root's version = %v, want 1", body["version"])
	}
	if body["id"] != float64(root.ID) || body["name"] != "root" || body["is_root"] != true {
		t.Errorf("root = %v", body)
	}
	if at, present := body["deactivated_at"]; !present || at != nil {
		t.Errorf("root's deactivated_at = %v (present %v), want null", at, present)
	}

	rec = f.get("/api/v1/users/"+itoa(ann.ID), secret)
	// Deactivating was the one change since ann was made.
	if got := rec.Header().Get("ETag"); got != `"2"` {
		t.Errorf("ann's ETag = %q, want its version 2, quoted", got)
	}
	body = readJSON(t, rec)
	if body["name"] != "ann" || body["is_root"] != false || body["version"] != float64(2) {
		t.Errorf("ann = %v, want version 2", body)
	}
	for _, field := range []string{"created_at", "deactivated_at"} {
		if s, _ := body[field].(string); !utcSecond.MatchString(s) {
			t.Errorf("%s = %v, want RFC 3339 in UTC", field, body[field])
		}
	}
}

// versionOf is the version users holds id at now.
func versionOf(t *testing.T, users *auth.Users, id int64) int64 {
	t.Helper()
	user, err := users.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return user.Version
}
