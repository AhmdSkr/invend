package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/auth"
)

type auditRow struct {
	UserID     int64
	Via        string
	SessionID  sql.NullInt64
	TokenID    sql.NullInt64
	TokenLabel sql.NullString
	Address    sql.NullString
	Action     string
	Resource   string
	ResourceID int64
	Version    sql.NullInt64
}

func (f *fixture) auditRows() []auditRow {
	f.t.Helper()
	rows, err := f.db.QueryContext(f.t.Context(), `SELECT user_id, via, session_id, token_id, token_label,
		address, action, resource, resource_id, version FROM action_audit ORDER BY id`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var got []auditRow
	for rows.Next() {
		var r auditRow
		err := rows.Scan(&r.UserID, &r.Via, &r.SessionID, &r.TokenID, &r.TokenLabel, &r.Address,
			&r.Action, &r.Resource, &r.ResourceID, &r.Version)
		if err != nil {
			f.t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return got
}

func TestItemRoutesRecordWhoActed(t *testing.T) {
	tests := []struct {
		name      string
		isTrusted bool
		header    string
		// expected is the address a throttle would count the request against.
		expected string
	}{
		{"a client behind a trusted proxy", true, "198.51.100.9", "198.51.100.9"},
		{"an IPv6 client behind a trusted proxy", true, "2001:db8:1:2:3:4:5:6", "2001:db8:1:2::/64"},
		{"a header from a peer that is not trusted", false, "198.51.100.9", "192.0.2.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.isTrusted {
				// httptest requests come from 192.0.2.1.
				f.api.o.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
			}
			owner := f.user("ann")
			secret, tok := f.token(owner, auth.ScopeReadWrite)
			before := len(f.auditRows())

			send := func(method, target, contentType, body, ifMatch string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(method, target, strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer "+secret)
				r.Header.Set("X-Forwarded-For", tt.header)
				if contentType != "" {
					r.Header.Set("Content-Type", contentType)
				}
				if ifMatch != "" {
					r.Header.Set("If-Match", ifMatch)
				}
				return f.serve(r)
			}
			// check expects the requests sent since the last check to have
			// recorded action on item id, or nothing when action is empty.
			check := func(t *testing.T, id int64, action string) {
				t.Helper()
				rows := f.auditRows()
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
				item, err := f.items.Get(t.Context(), id)
				if err != nil {
					t.Fatal(err)
				}
				expected := auditRow{
					UserID:     owner.ID,
					Via:        audit.ViaToken,
					TokenID:    sql.NullInt64{Int64: tok.ID, Valid: true},
					TokenLabel: sql.NullString{String: tok.Label, Valid: true},
					Address:    sql.NullString{String: tt.expected, Valid: true},
					Action:     action,
					Resource:   "items",
					ResourceID: id,
					Version:    sql.NullInt64{Int64: item.Version, Valid: true},
				}
				if got := rows[len(rows)-1]; !reflect.DeepEqual(got, expected) {
					t.Errorf("audit row %+v, want %+v", got, expected)
				}
			}
			wantStatus := func(t *testing.T, rec *httptest.ResponseRecorder, status int) {
				t.Helper()
				if rec.Code != status {
					t.Fatalf("status = %d, want %d (body %q)", rec.Code, status, rec.Body.String())
				}
			}

			rec := send(http.MethodPost, "/api/v1/items", "application/json", `{"sku":"A","name":"Lamp","unit":"pcs"}`, "")
			wantStatus(t, rec, http.StatusCreated)
			id := f.itemIDBySKU("A")
			check(t, id, "item.create")

			rec = send(http.MethodPatch, itemPath(id), "application/json", `{"name":"Lamp two"}`, etag(1))
			wantStatus(t, rec, http.StatusOK)
			check(t, id, "item.edit")

			// Nothing changes, the version is stale, the input is invalid:
			// none of them is recorded.
			rec = send(http.MethodPatch, itemPath(id), "application/json", `{"name":"Lamp two"}`, etag(2))
			wantStatus(t, rec, http.StatusOK)
			check(t, id, "")
			rec = send(http.MethodPatch, itemPath(id), "application/json", `{"name":"Stale"}`, etag(1))
			wantStatus(t, rec, http.StatusPreconditionFailed)
			check(t, id, "")
			rec = send(http.MethodPatch, itemPath(id), "application/json", `{"name":""}`, etag(2))
			wantStatus(t, rec, http.StatusUnprocessableEntity)
			check(t, id, "")

			rec = send(http.MethodPut, imagePath(id), "image/png", string(pngImage), etag(2))
			wantStatus(t, rec, http.StatusNoContent)
			check(t, id, "item.set_image")
			rec = send(http.MethodPut, imagePath(id), "image/png", string(pngImage), etag(3))
			wantStatus(t, rec, http.StatusNoContent)
			check(t, id, "")
			rec = send(http.MethodDelete, imagePath(id), "", "", etag(3))
			wantStatus(t, rec, http.StatusNoContent)
			check(t, id, "item.remove_image")

			rec = send(http.MethodPost, itemPath(id)+"/archive", "", "", "")
			wantStatus(t, rec, http.StatusNoContent)
			check(t, id, "item.archive")
			rec = send(http.MethodPatch, itemPath(id), "application/json", `{"name":"Again"}`, etag(5))
			if rec.Code < 400 {
				t.Fatalf("editing an archived item = %d, want a refusal", rec.Code)
			}
			check(t, id, "")
			rec = send(http.MethodPost, itemPath(id)+"/unarchive", "", "", "")
			wantStatus(t, rec, http.StatusNoContent)
			check(t, id, "item.unarchive")
		})
	}
}

func (f *fixture) itemIDBySKU(sku string) int64 {
	f.t.Helper()
	var id int64
	err := f.db.QueryRowContext(f.t.Context(), "SELECT id FROM items WHERE sku = ?", sku).Scan(&id)
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}
