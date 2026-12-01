package catalog

import (
	"errors"
	"reflect"
	"testing"

	"github.com/AhmdSkr/invend/internal/audit"
	"github.com/AhmdSkr/invend/internal/db"
)

type auditRow struct {
	userID     int64
	via        string
	sessionID  *int64
	tokenID    *int64
	tokenLabel *string
	address    *string
	action     string
	resource   string
	resourceID int64
	version    *int64
}

func auditRows(t *testing.T, d *db.DB) []auditRow {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), `SELECT user_id, via, session_id, token_id, token_label, address,
		action, resource, resource_id, version FROM action_audit ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []auditRow
	for rows.Next() {
		var r auditRow
		err := rows.Scan(&r.userID, &r.via, &r.sessionID, &r.tokenID, &r.tokenLabel, &r.address,
			&r.action, &r.resource, &r.resourceID, &r.version)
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

func countRows(t *testing.T, d *db.DB, table string) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func newKit(t *testing.T, s *Items) Item {
	t.Helper()
	return mustCreate(t, s, NewItem{SKU: "KIT-1", Name: "Kit"})
}

// itemWrites are the writes, each with the item it starts from.
var itemWrites = []struct {
	name   string
	action string
	// start returns the item the write acts on; zero for a create.
	start func(t *testing.T, s *Items) Item
	do    func(t *testing.T, s *Items, it Item) (Item, error)
}{
	{
		name:   "create with an image",
		action: "item.create",
		start:  func(t *testing.T, s *Items) Item { return Item{} },
		do: func(t *testing.T, s *Items, it Item) (Item, error) {
			return s.Create(t.Context(), actor, NewItem{SKU: "NEW-1", Name: "New", Unit: "pcs", Image: pngBytes})
		},
	},
	{
		name:   "create with tags and no image",
		action: "item.create",
		start:  func(t *testing.T, s *Items) Item { return Item{} },
		do: func(t *testing.T, s *Items, it Item) (Item, error) {
			return s.Create(t.Context(), actor, NewItem{SKU: "NEW-2", Name: "New", Unit: "pcs", Tags: []string{"red", "blue"}})
		},
	},
	{
		name:   "edit tags only",
		action: "item.edit",
		start:  newKit,
		do: func(t *testing.T, s *Items, it Item) (Item, error) {
			return s.Patch(t.Context(), actor, it.ID, Patch{Tags: Set([]string{"red", "blue"})}, it.Version)
		},
	},
	{
		name:   "edit",
		action: "item.edit",
		start:  newKit,
		do: func(t *testing.T, s *Items, it Item) (Item, error) {
			return s.Patch(t.Context(), actor, it.ID, Patch{Name: Set("Kit two")}, it.Version)
		},
	},
	{
		name:   "archive",
		action: "item.archive",
		start:  newKit,
		do: func(t *testing.T, s *Items, it Item) (Item, error) {
			return s.Archive(t.Context(), actor, it.ID)
		},
	},
	{
		name:   "unarchive",
		action: "item.unarchive",
		start: func(t *testing.T, s *Items) Item {
			it, err := s.Archive(t.Context(), actor, newKit(t, s).ID)
			if err != nil {
				t.Fatal(err)
			}
			return it
		},
		do: func(t *testing.T, s *Items, it Item) (Item, error) {
			return s.Unarchive(t.Context(), actor, it.ID)
		},
	},
	{
		name:   "set image",
		action: "item.set_image",
		start:  newKit,
		do: func(t *testing.T, s *Items, it Item) (Item, error) {
			return s.SetImage(t.Context(), actor, it.ID, pngBytes, it.Version)
		},
	},
	{
		name:   "remove image",
		action: "item.remove_image",
		start:  func(t *testing.T, s *Items) Item { return mustSetImage(t, s, newKit(t, s), pngBytes) },
		do: func(t *testing.T, s *Items, it Item) (Item, error) {
			return s.RemoveImage(t.Context(), actor, it.ID, it.Version)
		},
	},
}

func TestItemWritesRecordOneAction(t *testing.T) {
	for _, tt := range itemWrites {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			s := NewItems(d)
			it := tt.start(t, s)
			before := len(auditRows(t, d))

			got, err := tt.do(t, s, it)
			if err != nil {
				t.Fatal(err)
			}

			rows := auditRows(t, d)
			if len(rows) != before+1 {
				t.Fatalf("%d audit rows, want %d", len(rows), before+1)
			}
			expected := auditRow{
				userID:     actor.UserID,
				via:        audit.ViaSession,
				sessionID:  actor.SessionID,
				address:    ptr(actor.Address),
				action:     tt.action,
				resource:   "items",
				resourceID: got.ID,
				version:    ptr(got.Version),
			}
			if row := rows[len(rows)-1]; !reflect.DeepEqual(row, expected) {
				t.Errorf("audit row %+v, want %+v", row, expected)
			}
			if tt.action == "item.create" && got.Version != 1 {
				t.Errorf("created at version %d, want 1", got.Version)
			}
		})
	}
}

func TestACreateWithAnImageRecordsOnlyTheCreate(t *testing.T) {
	d := openDB(t)
	s := NewItems(d)
	if _, err := s.Create(t.Context(), actor, NewItem{SKU: "KIT-1", Name: "Kit", Unit: "pcs", Image: pngBytes}); err != nil {
		t.Fatal(err)
	}
	if rows := auditRows(t, d); len(rows) != 1 || rows[0].action != "item.create" {
		t.Errorf("audit rows %+v, want one item.create", rows)
	}
}

func TestItemWritesRecordTheTokenAndItsLabel(t *testing.T) {
	d := openDB(t)
	who := audit.Actor{UserID: 1, Via: audit.ViaToken, TokenID: ptr(int64(7)), TokenLabel: "backup"}
	if _, err := NewItems(d).Create(t.Context(), who, NewItem{SKU: "KIT-1", Name: "Kit", Unit: "pcs"}); err != nil {
		t.Fatal(err)
	}
	expected := auditRow{
		userID: 1, via: audit.ViaToken, tokenID: ptr(int64(7)), tokenLabel: ptr("backup"),
		action: "item.create", resource: "items", resourceID: 1, version: ptr(int64(1)),
	}
	if rows := auditRows(t, d); len(rows) != 1 || !reflect.DeepEqual(rows[0], expected) {
		t.Errorf("audit rows %+v, want %+v", rows, expected)
	}
}

func TestItemWritesThatChangeNothingOrAreRefusedRecordNothing(t *testing.T) {
	tests := []struct {
		name     string
		do       func(t *testing.T, s *Items, it Item) error
		expected error
	}{
		{"a patch that changes nothing", func(t *testing.T, s *Items, it Item) error {
			_, err := s.Patch(t.Context(), actor, it.ID, Patch{Name: Set(it.Name)}, it.Version)
			return err
		}, nil},
		{"an empty patch", func(t *testing.T, s *Items, it Item) error {
			_, err := s.Patch(t.Context(), actor, it.ID, Patch{}, it.Version)
			return err
		}, nil},
		{"setting the image the item already has", func(t *testing.T, s *Items, it Item) error {
			_, err := s.SetImage(t.Context(), actor, it.ID, pngBytes, it.Version)
			return err
		}, nil},
		{"a stale patch", func(t *testing.T, s *Items, it Item) error {
			_, err := s.Patch(t.Context(), actor, it.ID, Patch{Name: Set("Other")}, it.Version+1)
			return err
		}, ErrStale},
		{"a stale image", func(t *testing.T, s *Items, it Item) error {
			_, err := s.SetImage(t.Context(), actor, it.ID, jpegBytes, it.Version+1)
			return err
		}, ErrStale},
		{"invalid fields", func(t *testing.T, s *Items, it Item) error {
			_, err := s.Patch(t.Context(), actor, it.ID, Patch{Name: Set("  ")}, it.Version)
			return err
		}, &ValidationError{}},
		{"an invalid new item", func(t *testing.T, s *Items, it Item) error {
			_, err := s.Create(t.Context(), actor, NewItem{})
			return err
		}, &ValidationError{}},
		{"a taken SKU", func(t *testing.T, s *Items, it Item) error {
			_, err := s.Create(t.Context(), actor, NewItem{SKU: it.SKU, Name: "Other", Unit: "pcs"})
			return err
		}, ErrSKUTaken},
		{"an image of the wrong type", func(t *testing.T, s *Items, it Item) error {
			_, err := s.SetImage(t.Context(), actor, it.ID, []byte("not an image"), it.Version)
			return err
		}, ErrImageType},
		{"archiving an item that is archived", func(t *testing.T, s *Items, it Item) error {
			archived, err := s.Archive(t.Context(), actor, it.ID)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.Archive(t.Context(), actor, archived.ID)
			return err
		}, ErrWrongState},
		{"editing an archived item", func(t *testing.T, s *Items, it Item) error {
			archived, err := s.Archive(t.Context(), actor, it.ID)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.Patch(t.Context(), actor, archived.ID, Patch{Name: Set("Other")}, archived.Version)
			return err
		}, ErrArchived},
		{"removing an image the item lacks", func(t *testing.T, s *Items, it Item) error {
			// Stored straight, so that making it records no action.
			res, err := s.db.ExecContext(t.Context(),
				"INSERT INTO items (sku, name, created_at, updated_at) VALUES ('KIT-2', 'Kit', 0, 0)")
			if err != nil {
				t.Fatal(err)
			}
			id, err := res.LastInsertId()
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.RemoveImage(t.Context(), actor, id, 1)
			return err
		}, ErrNoImage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			s := NewItems(d)
			it := mustSetImage(t, s, newKit(t, s), pngBytes)
			before := len(auditRows(t, d))
			history := countRows(t, d, "items_history")

			err := tt.do(t, s, it)

			switch expected := tt.expected.(type) {
			case nil:
				if err != nil {
					t.Fatal(err)
				}
			case *ValidationError:
				if _, ok := errors.AsType[*ValidationError](err); !ok {
					t.Fatalf("err = %v, want a *ValidationError", err)
				}
			default:
				if !errors.Is(err, expected) {
					t.Fatalf("err = %v, want %v", err, expected)
				}
			}
			// Only an archive made by the case itself may add a row, and
			// it adds one history row too.
			added := len(auditRows(t, d)) - before
			wantAdded := countRows(t, d, "items_history") - history
			if added != wantAdded {
				t.Errorf("%d audit rows added for %d versions raised, want as many", added, wantAdded)
			}
		})
	}
}

func TestAnAuditFailureLeavesTheItemWriteUndone(t *testing.T) {
	for _, tt := range itemWrites {
		t.Run(tt.name, func(t *testing.T) {
			d := openDB(t)
			s := NewItems(d)
			it := tt.start(t, s)
			tables := []string{"items", "items_history", "item_tags", "images", "action_audit"}
			before := map[string]int{}
			for _, table := range tables {
				before[table] = countRows(t, d, table)
			}
			var stored Item
			if it.ID != 0 {
				var err error
				if stored, err = s.Get(t.Context(), it.ID); err != nil {
					t.Fatal(err)
				}
			}
			_, err := d.ExecContext(t.Context(), `CREATE TRIGGER test_audit_fails BEFORE INSERT ON action_audit
				BEGIN SELECT RAISE(ABORT, 'audit refused'); END`)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := tt.do(t, s, it); err == nil {
				t.Fatal("the write succeeded although its audit row could not be written")
			}

			for _, table := range tables {
				if got := countRows(t, d, table); got != before[table] {
					t.Errorf("%d rows in %s, want %d", got, table, before[table])
				}
			}
			if it.ID != 0 {
				if got, err := s.Get(t.Context(), it.ID); err != nil || !reflect.DeepEqual(got, stored) {
					t.Errorf("item is now %+v (%v), want %+v", got, err, stored)
				}
			}
		})
	}
}
