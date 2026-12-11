package web

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
)

type auditRow struct {
	UserID     int64
	Via        string
	SessionID  sql.NullInt64
	TokenID    sql.NullInt64
	Address    sql.NullString
	Action     string
	Resource   string
	ResourceID int64
	Version    sql.NullInt64
}

func (s *testSite) auditRows(t *testing.T) []auditRow {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT user_id, via, session_id, token_id, address,
		action, resource, resource_id, version FROM action_audit ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []auditRow
	for rows.Next() {
		var r auditRow
		err := rows.Scan(&r.UserID, &r.Via, &r.SessionID, &r.TokenID, &r.Address,
			&r.Action, &r.Resource, &r.ResourceID, &r.Version)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return got
}

// forwardedFor makes every request the site gets carry the X-Forwarded-For
// header, as a proxy in front of it would add.
func (s *testSite) forwardedFor(header string) {
	inner := s.h
	s.h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("X-Forwarded-For", header)
		inner.ServeHTTP(w, r)
	})
}

func TestItemFormsRecordWhoActed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		isTrusted bool
		header    string
		// expected is the address the throttle counts the request against.
		expected string
	}{
		{"a client behind a trusted proxy", true, "198.51.100.9", "198.51.100.9"},
		{"an IPv6 client behind a trusted proxy", true, "2001:db8:1:2:3:4:5:6", "2001:db8:1:2::/64"},
		{"a header from a peer that is not trusted", false, "198.51.100.9", "192.0.2.1"},
		{"an unreadable header from a trusted proxy", true, "not-an-address", "192.0.2.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSite(t)
			if tt.isTrusted {
				// httptest requests come from 192.0.2.1.
				s.site.trusted = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
			}
			s.forwardedFor(tt.header)
			_, root := s.setUp(t)
			user, sess, err := s.sessions.Lookup(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			before := len(s.auditRows(t))

			idOf := func(sku string) int64 {
				var id int64
				if err := s.db.QueryRowContext(t.Context(), "SELECT id FROM items WHERE sku = ?", sku).Scan(&id); err != nil {
					t.Fatal(err)
				}
				return id
			}
			// check expects the forms sent since the last check to have
			// recorded action on item sku, or nothing when action is empty.
			check := func(t *testing.T, sku, action string) {
				t.Helper()
				rows := s.auditRows(t)
				if action == "" {
					if len(rows) != before {
						t.Fatalf("%d audit rows, want %d: %+v", len(rows), before, rows[before:])
					}
					return
				}
				if len(rows) != before+1 {
					t.Fatalf("%d audit rows, want %d", len(rows), before+1)
				}
				before++
				id := idOf(sku)
				expected := auditRow{
					UserID:     user.ID,
					Via:        audit.ViaSession,
					SessionID:  sql.NullInt64{Int64: sess.ID, Valid: true},
					Address:    sql.NullString{String: tt.expected, Valid: true},
					Action:     action,
					Resource:   "items",
					ResourceID: id,
					Version:    sql.NullInt64{Int64: s.storedItem(t, id).Version, Valid: true},
				}
				if got := rows[len(rows)-1]; !reflect.DeepEqual(got, expected) {
					t.Errorf("audit row %+v, want %+v", got, expected)
				}
			}

			wantRedirect(t, s.postNewItem(t, url.Values{"sku": {"A"}, "name": {"Lamp"}}, nil, root), "/items/1")
			check(t, "A", "item.create")
			created := s.storedItem(t, idOf("A"))
			if created.Version != 1 {
				t.Errorf("created at version %d, want 1", created.Version)
			}

			rec := s.postNewItem(t, url.Values{"sku": {"B"}, "name": {"Bulb"}}, pngImage, root)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("create with an image = %d: %s", rec.Code, rec.Body.String())
			}
			check(t, "B", "item.create")

			id := created.ID
			rec = s.editItem(t, id, 1, url.Values{"sku": {"A"}, "name": {"Lamp two"}}, root)
			wantRedirect(t, rec, itemPath(id))
			check(t, "A", "item.edit")

			// Nothing changes, so nothing is recorded.
			rec = s.editItem(t, id, 2, url.Values{"sku": {"A"}, "name": {"Lamp two"}}, root)
			wantRedirect(t, rec, itemPath(id))
			check(t, "A", "")

			// Stale, then invalid.
			s.editItem(t, id, 1, url.Values{"sku": {"A"}, "name": {"Stale"}}, root)
			check(t, "A", "")
			s.editItem(t, id, 2, url.Values{"sku": {"A"}, "name": {""}}, root)
			check(t, "A", "")

			wantRedirect(t, s.postImage(t, id, 2, pngImage, root), itemPath(id))
			check(t, "A", "item.set_image")
			wantRedirect(t, s.postImage(t, id, 3, pngImage, root), itemPath(id))
			check(t, "A", "")
			wantRedirect(t, s.removeImage(t, id, 3, root), itemPath(id))
			check(t, "A", "item.remove_image")

			wantRedirect(t, s.do(t, http.MethodPost, itemPath(id)+"/archive", nil, root), itemPath(id))
			check(t, "A", "item.archive")
			// An archived item takes no edit.
			s.editItem(t, id, 5, url.Values{"sku": {"A"}, "name": {"Again"}}, root)
			check(t, "A", "")
			wantRedirect(t, s.do(t, http.MethodPost, itemPath(id)+"/unarchive", nil, root), itemPath(id))
			check(t, "A", "item.unarchive")
		})
	}
}

// lifecycle is the site and what its steps act on. Names carry over from
// step to step, so each step runs after the ones before it.
type lifecycle struct {
	s        *testSite
	root     string
	clerkID  int64
	clerkKey string
}

type lifecycleStep struct {
	name string
	do   func(t *testing.T, l *lifecycle)
}

func wantSeeOther(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("got %d, want 303: %s", rec.Code, rec.Body.String())
	}
}

// itemID is the ID of the item with sku.
func (s *testSite) itemID(t *testing.T, sku string) int64 {
	t.Helper()
	var id int64
	if err := s.db.QueryRowContext(t.Context(), "SELECT id FROM items WHERE sku = ?", sku).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (s *testSite) queryCount(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// versionedActions is how many actions name a version.
func (s *testSite) versionedActions(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, "SELECT count(*) FROM action_audit WHERE version IS NOT NULL")
}

// historyRows is how many old versions the three versioned tables keep.
func (s *testSite) historyRows(t *testing.T) int {
	t.Helper()
	return s.queryCount(t, `SELECT (SELECT count(*) FROM users_history) +
		(SELECT count(*) FROM items_history) + (SELECT count(*) FROM currency_history)`)
}

// wantEveryVersionHasItsAction checks that every version a user, item or the
// currency has had, the current one and each kept in history, has exactly one
// action with that resource, ID and version. The exception is the first
// version of the currency: setup makes it, and records it as the currency.set
// effect of the setup action, so no currency.update names it.
func (s *testSite) wantEveryVersionHasItsAction(t *testing.T) {
	t.Helper()
	for _, resource := range []string{"users", "items", "currency"} {
		rows, err := s.db.QueryContext(t.Context(), `SELECT v.id, v.version,
				(SELECT count(*) FROM action_audit a
					WHERE a.resource = ? AND a.resource_id = v.id AND a.version = v.version)
			FROM (SELECT id, version FROM `+resource+`
				UNION ALL SELECT id, version FROM `+resource+`_history) v`, resource)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id, version int64
			var actions int
			if err := rows.Scan(&id, &version, &actions); err != nil {
				t.Fatal(err)
			}
			expected := 1
			if resource == "currency" && version == 1 {
				expected = 0
			}
			if actions != expected {
				t.Errorf("%s %d version %d has %d actions, want %d", resource, id, version, actions, expected)
			}
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEveryVersionHasExactlyOneAction(t *testing.T) {
	t.Parallel()
	// The item the steps work on is A; B is created with an image.
	steps := []lifecycleStep{
		{"first-run setup", func(t *testing.T, l *lifecycle) {
			_, l.root = l.s.setUp(t)
			effects := l.s.queryCount(t, `SELECT count(*) FROM system_audit
				WHERE effect = 'currency.set' AND resource = 'currency' AND resource_id = 1`)
			if effects != 1 {
				t.Errorf("%d currency.set effects on the currency, want 1", effects)
			}
		}},
		{"add a user", func(t *testing.T, l *lifecycle) {
			l.clerkID, l.clerkKey = l.s.addUser(t, l.root, "clerk")
		}},
		{"rename", func(t *testing.T, l *lifecycle) {
			wantSeeOther(t, l.s.do(t, http.MethodPost, userPath(l.clerkID, "rename"),
				url.Values{"username": {"cashier"}}, l.root))
		}},
		{"deactivate", func(t *testing.T, l *lifecycle) {
			wantSeeOther(t, l.s.do(t, http.MethodPost, userPath(l.clerkID, "deactivate"), url.Values{}, l.root))
		}},
		{"reactivate", func(t *testing.T, l *lifecycle) {
			l.clerkKey = keyIn(t, l.s.postForUserKey(t, userPath(l.clerkID, "reactivate"), url.Values{}, l.root))
		}},
		{"new key", func(t *testing.T, l *lifecycle) {
			l.clerkKey = keyIn(t, l.s.postForUserKey(t, userPath(l.clerkID, "key"), url.Values{}, l.root))
		}},
		{"replace own key", func(t *testing.T, l *lifecycle) {
			clerk := l.s.signIn(t, "cashier", l.clerkKey)
			l.s.postForKey(t, "/account/key", url.Values{}, clerk)
		}},
		{"create an item without an image", func(t *testing.T, l *lifecycle) {
			wantSeeOther(t, l.s.postNewItem(t, url.Values{"sku": {"A"}, "name": {"Lamp"}}, nil, l.root))
		}},
		{"create an item with an image", func(t *testing.T, l *lifecycle) {
			wantSeeOther(t, l.s.postNewItem(t, url.Values{"sku": {"B"}, "name": {"Bulb"}}, pngImage, l.root))
		}},
		{"edit the fields", func(t *testing.T, l *lifecycle) {
			id := l.s.itemID(t, "A")
			rec := l.s.editItem(t, id, l.s.storedItem(t, id).Version,
				url.Values{"sku": {"A"}, "name": {"Lamp two"}}, l.root)
			wantRedirect(t, rec, itemPath(id))
		}},
		{"edit the tags only", func(t *testing.T, l *lifecycle) {
			id := l.s.itemID(t, "A")
			rec := l.s.editItem(t, id, l.s.storedItem(t, id).Version,
				url.Values{"sku": {"A"}, "name": {"Lamp two"}, "tags": {"warm, led"}}, l.root)
			wantRedirect(t, rec, itemPath(id))
		}},
		{"archive", func(t *testing.T, l *lifecycle) {
			id := l.s.itemID(t, "A")
			wantRedirect(t, l.s.do(t, http.MethodPost, itemPath(id)+"/archive", nil, l.root), itemPath(id))
		}},
		{"unarchive", func(t *testing.T, l *lifecycle) {
			id := l.s.itemID(t, "A")
			wantRedirect(t, l.s.do(t, http.MethodPost, itemPath(id)+"/unarchive", nil, l.root), itemPath(id))
		}},
		{"set an image", func(t *testing.T, l *lifecycle) {
			id := l.s.itemID(t, "A")
			wantRedirect(t, l.s.postImage(t, id, l.s.storedItem(t, id).Version, pngImage, l.root), itemPath(id))
		}},
		{"remove the image", func(t *testing.T, l *lifecycle) {
			id := l.s.itemID(t, "A")
			wantRedirect(t, l.s.removeImage(t, id, l.s.storedItem(t, id).Version, l.root), itemPath(id))
		}},
		{"change the currency code", func(t *testing.T, l *lifecycle) {
			wantRedirect(t, l.s.postCurrency(t, "code", "EUR", l.s.storedCurrency(t).Version, l.root), "/currency")
		}},
		{"change the currency symbol", func(t *testing.T, l *lifecycle) {
			wantRedirect(t, l.s.postCurrency(t, "symbol", "E", l.s.storedCurrency(t).Version, l.root), "/currency")
		}},
	}
	l := &lifecycle{s: newSite(t)}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			before := l.s.versionedActions(t)
			step.do(t, l)
			if got := l.s.versionedActions(t); got != before+1 {
				t.Fatalf("%d versioned actions, want %d", got, before+1)
			}
			l.s.wantEveryVersionHasItsAction(t)
		})
	}

	// A write that changes nothing makes no version and no action.
	noChanges := []lifecycleStep{
		{"rename to the same name", func(t *testing.T, l *lifecycle) {
			wantSeeOther(t, l.s.do(t, http.MethodPost, userPath(l.clerkID, "rename"),
				url.Values{"username": {"cashier"}}, l.root))
		}},
		{"the same currency symbol", func(t *testing.T, l *lifecycle) {
			setting := l.s.storedCurrency(t)
			wantRedirect(t, l.s.postCurrency(t, "symbol", setting.Symbol, setting.Version, l.root), "/currency")
		}},
		{"an empty item patch", func(t *testing.T, l *lifecycle) {
			id := l.s.itemID(t, "A")
			rec := l.s.editItem(t, id, l.s.storedItem(t, id).Version,
				url.Values{"sku": {"A"}, "name": {"Lamp two"}, "tags": {"led, warm"}}, l.root)
			wantRedirect(t, rec, itemPath(id))
		}},
	}
	for _, step := range noChanges {
		t.Run(step.name, func(t *testing.T) {
			audits, history := len(l.s.auditRows(t)), l.s.historyRows(t)
			version := l.s.storedItem(t, l.s.itemID(t, "A")).Version
			step.do(t, l)
			if got := len(l.s.auditRows(t)); got != audits {
				t.Errorf("%d audit rows, want %d", got, audits)
			}
			if got := l.s.historyRows(t); got != history {
				t.Errorf("%d history rows, want %d", got, history)
			}
			if got := l.s.storedItem(t, l.s.itemID(t, "A")).Version; got != version {
				t.Errorf("item A at version %d, want %d", got, version)
			}
		})
	}
}
