package db_test

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/db"
)

// builtIn returns the named built-in migrations only.
func builtIn(t *testing.T, names ...string) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	for _, name := range names {
		body, err := fs.ReadFile(db.Migrations(), name)
		if err != nil {
			t.Fatal(err)
		}
		fsys[name] = &fstest.MapFile{Data: body}
	}
	return fsys
}

func TestUsersMigrationKeepsAccountsSessionsWorking(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, builtIn(t, "0001_accounts.sql"))
	if err != nil {
		t.Fatal(err)
	}
	const token = "a-session-token"
	hash := sha256.Sum256([]byte(token))
	now := time.Now().UnixMilli()
	_, err = old.ExecContext(t.Context(), `
		INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', randomblob(32), 1, 0, 0);
		INSERT INTO sessions (token_hash, user_id, device, created_at, last_used_at, expires_at) VALUES (?, 1, 'Firefox on Linux', ?, ?, ?);`,
		hash[:], now, now, now+time.Hour.Milliseconds())
	if err != nil {
		t.Fatal(err)
	}
	old.Close()

	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	defer d.Close()
	user, _, err := auth.NewSessions(d).Lookup(t.Context(), token)
	if err != nil {
		t.Fatalf("session from before the migration: %v", err)
	}
	if user.ID != 1 || user.KeyVersion != 1 || !user.Active() {
		t.Errorf("user = %+v, want active root at key version 1", user)
	}
}

func TestUsersMigrationChecksDeactivationAndKeyVersion(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, err = d.ExecContext(t.Context(), `
		INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('root', randomblob(32), 1, 0, 0);
		INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('ann', randomblob(32), 0, 0, 0);`)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		update  string
		allowed bool
	}{
		{"deactivate a user", "UPDATE users SET deactivated_at = 1 WHERE name = 'ann'", true},
		{"deactivate root", "UPDATE users SET deactivated_at = 1 WHERE name = 'root'", false},
		{"key version zero", "UPDATE users SET key_version = 0 WHERE name = 'ann'", false},
		{"key version two", "UPDATE users SET key_version = 2 WHERE name = 'ann'", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := d.ExecContext(t.Context(), tt.update)
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}
}

func TestNoUserBecomesRootOrStopsBeingRoot(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	_, err = d.ExecContext(t.Context(), `
		INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('root', randomblob(32), 1, 0, 0);
		INSERT INTO users (name, key_hash, is_root, created_at, key_issued_at) VALUES ('ann', randomblob(32), 0, 0, 0);`)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		update  string
		allowed bool
	}{
		{"a user becomes root", "UPDATE users SET is_root = 1 WHERE name = 'ann'", false},
		{"root stops being root", "UPDATE users SET is_root = 0 WHERE name = 'root'", false},
		{"root swaps with a user", "UPDATE users SET is_root = 1 - is_root", false},
		{"is_root set to what it is", "UPDATE users SET is_root = is_root", true},
		{"another column", "UPDATE users SET name = 'ann2' WHERE name = 'ann'", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := d.ExecContext(t.Context(), tt.update)
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}
	var roots []string
	rows, err := d.QueryContext(t.Context(), "SELECT name FROM users WHERE is_root = 1")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		roots = append(roots, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(roots) != 1 || roots[0] != "root" {
		t.Errorf("roots = %v, want only root", roots)
	}
}

// openItems opens a fully migrated database holding items 1 (KIT-1) and 2
// (KIT-2), neither priced, then runs each statement of setup.
func openItems(t *testing.T, setup ...string) *db.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "invend.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	stmts := append([]string{
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (1, 'KIT-1', 'Kit', 0, 0)",
		"INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (2, 'KIT-2', 'Kit', 0, 0)",
	}, setup...)
	for _, s := range stmts {
		if _, err := d.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	return d
}

const (
	setUSD   = "INSERT INTO currency (id, code, exponent, symbol) VALUES (1, 'USD', 2, '$')"
	priceKit = "UPDATE items SET selling_price = 1250 WHERE id = 1"
)

type allowedCase struct {
	name    string
	stmt    string
	allowed bool
}

// runEach runs each case's statement in its own subtest. The cases share the
// database, so an allowed one stays applied for the cases after it.
func runEach(t *testing.T, d *db.DB, tests []allowedCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := d.ExecContext(t.Context(), tt.stmt)
			if got := err == nil; got != tt.allowed {
				t.Errorf("allowed = %v (%v), want %v", got, err, tt.allowed)
			}
		})
	}
}

func TestItemColumnsAreChecked(t *testing.T) {
	d := openItems(t, setUSD)
	insert := func(cols, vals string) string {
		return "INSERT INTO items (sku, name, created_at, updated_at" + cols + ") VALUES (" + vals + ")"
	}
	runEach(t, d, []allowedCase{
		{"an empty sku", insert("", "'', 'Kit', 0, 0"), false},
		{"an empty name", insert("", "'A', '', 0, 0"), false},
		{"no sku", "INSERT INTO items (name, created_at, updated_at) VALUES ('Kit', 0, 0)", false},
		{"no created time", "INSERT INTO items (sku, name, updated_at) VALUES ('B', 'Kit', 0)", false},
		{"a negative price", insert(", selling_price", "'C', 'Kit', 0, 0, -1"), false},
		{"a price above the cap", insert(", selling_price", "'D', 'Kit', 0, 0, 1000000000000001"), false},
		{"a price as text", insert(", selling_price", "'E', 'Kit', 0, 0, 'ten'"), false},
		{"a zero price", insert(", selling_price", "'F', 'Kit', 0, 0, 0"), true},
		{"the largest price", insert(", selling_price", "'G', 'Kit', 0, 0, 1000000000000000"), true},
		{"no optional fields", insert("", "'H', 'Kit', 0, 0"), true},
		{"version zero", "UPDATE items SET version = 0 WHERE id = 1", false},
		{"version two", "UPDATE items SET version = 2 WHERE id = 1", true},
	})
}

func TestItemSKUsAreUniqueIgnoringCaseAndKeptAsTyped(t *testing.T) {
	d := openItems(t)
	if _, err := d.ExecContext(t.Context(),
		"INSERT INTO items (sku, name, created_at, updated_at) VALUES ('kit-1', 'Kit', 0, 0)"); err == nil {
		t.Error("kit-1 was stored beside KIT-1")
	}
	var sku string
	if err := d.QueryRowContext(t.Context(), "SELECT sku FROM items WHERE sku = 'kit-1'").Scan(&sku); err != nil {
		t.Fatal(err)
	}
	if sku != "KIT-1" {
		t.Errorf("sku = %q, want KIT-1", sku)
	}
}

func TestItemsAreNeverDeleted(t *testing.T) {
	d := openItems(t)
	runEach(t, d, []allowedCase{
		{"delete one item", "DELETE FROM items WHERE id = 1", false},
		{"delete every item", "DELETE FROM items", false},
	})
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM items").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("%d items left, want 2", n)
	}
}

func TestAReplaceCannotDeleteAnItem(t *testing.T) {
	d := openItems(t)
	replace := "INSERT OR REPLACE INTO items (id, sku, name, created_at, updated_at) VALUES "
	runEach(t, d, []allowedCase{
		{"colliding on id", replace + "(1, 'NEW-1', 'New', 0, 0)", false},
		{"colliding on sku", replace + "(3, 'kit-1', 'New', 0, 0)", false},
	})
	var id int64
	var sku, name string
	if err := d.QueryRowContext(t.Context(), "SELECT id, sku, name FROM items WHERE id = 1").Scan(&id, &sku, &name); err != nil {
		t.Fatal(err)
	}
	if sku != "KIT-1" || name != "Kit" {
		t.Errorf("item 1 = %q %q, want KIT-1 Kit", sku, name)
	}
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM items").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("%d items, want 2", n)
	}
}

func TestTagsAreUniquePerItemIgnoringCase(t *testing.T) {
	d := openItems(t)
	runEach(t, d, []allowedCase{
		{"a tag", "INSERT INTO item_tags (item_id, tag) VALUES (1, 'Red')", true},
		{"the same tag in another case", "INSERT INTO item_tags (item_id, tag) VALUES (1, 'red')", false},
		{"the same tag on another item", "INSERT INTO item_tags (item_id, tag) VALUES (2, 'red')", true},
		{"an empty tag", "INSERT INTO item_tags (item_id, tag) VALUES (1, '')", false},
		{"a tag on a missing item", "INSERT INTO item_tags (item_id, tag) VALUES (99, 'red')", false},
	})
}

func TestImagesAreChecked(t *testing.T) {
	d := openItems(t)
	insert := "INSERT INTO images (sha256, type, bytes, created_at) VALUES "
	sum := "randomblob(32)"
	runEach(t, d, []allowedCase{
		{"a gif", insert + "(" + sum + ", 'image/gif', x'00', 0)", false},
		{"no bytes", insert + "(" + sum + ", 'image/png', x'', 0)", false},
		{"bytes over the cap", insert + "(" + sum + ", 'image/png', zeroblob(512001), 0)", false},
		{"bytes at the cap", insert + "(" + sum + ", 'image/webp', zeroblob(512000), 0)", true},
		{"a digest of 31 bytes", insert + "(randomblob(31), 'image/png', x'00', 0)", false},
		{"a digest of 33 bytes", insert + "(randomblob(33), 'image/png', x'00', 0)", false},
		{"no digest", insert + "(NULL, 'image/png', x'00', 0)", false},
		{"no time", insert + "(" + sum + ", 'image/png', x'00', NULL)", false},
		{"a jpeg", insert + "(" + sum + ", 'image/jpeg', x'00', 0)", true},
	})
}

func TestImageDigestsAreUniqueOnlyWhenReal(t *testing.T) {
	d := openItems(t)
	insert := "INSERT INTO images (sha256, type, bytes, created_at) VALUES "
	runEach(t, d, []allowedCase{
		{"an empty digest", insert + "(x'', 'image/png', x'00', 0)", true},
		{"another empty digest", insert + "(x'', 'image/png', x'01', 0)", true},
		{"a real digest", insert + "(zeroblob(32), 'image/png', x'02', 0)", true},
		{"the same real digest", insert + "(zeroblob(32), 'image/png', x'03', 0)", false},
		{"another real digest", insert + "(randomblob(32), 'image/png', x'04', 0)", true},
	})
}

func TestImagesRefuseUpdateAndDelete(t *testing.T) {
	d := openItems(t, "INSERT INTO images (id, sha256, type, bytes, created_at) VALUES (1, x'', 'image/png', x'00', 0)")
	runEach(t, d, []allowedCase{
		{"change the bytes", "UPDATE images SET bytes = x'01' WHERE id = 1", false},
		{"change the type", "UPDATE images SET type = 'image/jpeg'", false},
		{"delete an image", "DELETE FROM images WHERE id = 1", false},
		{"delete every image", "DELETE FROM images", false},
	})
}

func TestItemsHoldOntoTheirImage(t *testing.T) {
	d := openItems(t,
		"INSERT INTO images (id, sha256, type, bytes, created_at) VALUES (1, x'', 'image/png', x'00', 0)",
		"UPDATE items SET image_id = 1 WHERE id = 2",
	)
	runEach(t, d, []allowedCase{
		{"point an item at a missing image", "UPDATE items SET image_id = 99 WHERE id = 1", false},
		{"point an item at an image", "UPDATE items SET image_id = 1 WHERE id = 1", true},
		{"empty an item's image", "UPDATE items SET image_id = NULL WHERE id = 1", true},
	})
}

func TestTagsHoldOntoTheirItem(t *testing.T) {
	d := openItems(t,
		"INSERT INTO item_tags (item_id, tag) VALUES (1, 'red')",
		// Without the delete trigger only the references stand in the way.
		"DROP TRIGGER items_never_deleted",
	)
	runEach(t, d, []allowedCase{
		{"delete an item with a tag", "DELETE FROM items WHERE id = 1", false},
		{"move a tag to a missing item", "UPDATE item_tags SET item_id = 99", false},
	})
}

func TestImagesMigrationCarriesAnItemsImageOver(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, builtIn(t,
		"0001_accounts.sql", "0002_users.sql", "0003_tokens.sql", "0004_token_prune_indexes.sql",
		"0005_root_is_fixed.sql", "0006_items.sql"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.ExecContext(t.Context(), `
		INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (3, 'KIT-3', 'Kit', 0, 0);
		INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (5, 'KIT-5', 'Kit', 0, 0);
		INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (6, 'KIT-6', 'Kit', 0, 0);
		INSERT INTO item_images (item_id, type, bytes) VALUES (3, 'image/png', x'89504e47');
		INSERT INTO item_images (item_id, type, bytes) VALUES (5, 'image/jpeg', x'ffd8ff');`)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()

	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	defer d.Close()

	tests := []struct {
		name      string
		itemID    int64
		wantImage bool
		wantType  string
		wantBytes string
	}{
		{"a png", 3, true, "image/png", "\x89PNG"},
		{"a jpeg", 5, true, "image/jpeg", "\xff\xd8\xff"},
		{"an item without one", 6, false, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var imageID sql.NullInt64
			if err := d.QueryRowContext(t.Context(), "SELECT image_id FROM items WHERE id = ?", tt.itemID).Scan(&imageID); err != nil {
				t.Fatal(err)
			}
			if imageID.Valid != tt.wantImage || (imageID.Valid && imageID.Int64 != tt.itemID) {
				t.Fatalf("image_id = %+v, want the item's own ID %v", imageID, tt.wantImage)
			}
			if !tt.wantImage {
				return
			}
			var imageType string
			var data, digest []byte
			err := d.QueryRowContext(t.Context(), "SELECT type, bytes, sha256 FROM images WHERE id = ?", imageID.Int64).Scan(&imageType, &data, &digest)
			if err != nil {
				t.Fatal(err)
			}
			if imageType != tt.wantType || string(data) != tt.wantBytes || len(digest) != 0 {
				t.Errorf("image = %s %q with a %d-byte digest, want %s %q with none", imageType, data, len(digest), tt.wantType, tt.wantBytes)
			}
		})
	}
	var n int
	err = d.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE name = 'item_images'").Scan(&n)
	if err != nil || n != 0 {
		t.Errorf("item_images still exists (count %d, err %v)", n, err)
	}
}

func TestCurrencyIsOneCheckedRow(t *testing.T) {
	d := openItems(t)
	insert := "INSERT INTO currency (id, code, exponent, symbol) VALUES "
	runEach(t, d, []allowedCase{
		{"a second id", insert + "(2, 'USD', 2, '$')", false},
		{"a lower-case code", insert + "(1, 'usd', 2, '$')", false},
		{"a two-letter code", insert + "(1, 'US', 2, '$')", false},
		{"exponent four", insert + "(1, 'USD', 4, '$')", false},
		{"a negative exponent", insert + "(1, 'USD', -1, '$')", false},
		{"an empty symbol", insert + "(1, 'USD', 2, '')", false},
		{"usd", insert + "(1, 'USD', 2, '$')", true},
		{"a second row", insert + "(1, 'EUR', 2, '€')", false},
		{"version zero", "UPDATE currency SET version = 0", false},
	})
}

func TestCurrencyIsFixedOnceAPriceIsStored(t *testing.T) {
	t.Run("without a price", func(t *testing.T) {
		d := openItems(t, setUSD)
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'JPY', exponent = 0", true},
			{"remove the currency", "DELETE FROM currency", true},
		})
	})
	t.Run("with a price", func(t *testing.T) {
		d := openItems(t, setUSD, priceKit)
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'EUR'", false},
			{"change the exponent", "UPDATE currency SET exponent = 3", false},
			{"replace the row", "INSERT OR REPLACE INTO currency (id, code, exponent, symbol) VALUES (1, 'EUR', 2, '€')", false},
			{"remove the currency", "DELETE FROM currency", false},
			{"set the code it has", "UPDATE currency SET code = 'USD', exponent = 2", true},
			{"change the symbol", "UPDATE currency SET symbol = 'US$', version = version + 1", true},
		})
		var code string
		if err := d.QueryRowContext(t.Context(), "SELECT code FROM currency").Scan(&code); err != nil {
			t.Fatal(err)
		}
		if code != "USD" {
			t.Errorf("code = %q, want USD", code)
		}
	})
	t.Run("once the price is cleared", func(t *testing.T) {
		d := openItems(t, setUSD, priceKit, "UPDATE items SET selling_price = NULL")
		runEach(t, d, []allowedCase{
			{"change the code", "UPDATE currency SET code = 'EUR'", true},
		})
	})
}

func TestNoPriceIsStoredBeforeTheCurrencyIsSet(t *testing.T) {
	d := openItems(t)
	runEach(t, d, []allowedCase{
		{"insert a priced item", "INSERT INTO items (sku, name, selling_price, created_at, updated_at) VALUES ('A', 'Kit', 0, 0, 0)", false},
		{"price an item", priceKit, false},
		{"insert an unpriced item", "INSERT INTO items (sku, name, created_at, updated_at) VALUES ('B', 'Kit', 0, 0)", true},
		{"clear a price", "UPDATE items SET selling_price = NULL WHERE id = 1", true},
		{"set the currency", setUSD, true},
		{"price an item once it is set", priceKit, true},
	})
}

// historyOf returns the history rows of item id as "version:tags", oldest first.
func historyOf(t *testing.T, d *db.DB, id int64) []string {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "SELECT version, tags FROM items_history WHERE id = ? ORDER BY version", id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var version int64
		var tags string
		if err := rows.Scan(&version, &tags); err != nil {
			t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%d:%s", version, tags))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func itemVersion(t *testing.T, d *db.DB, id int64) int64 {
	t.Helper()
	var v int64
	if err := d.QueryRowContext(t.Context(), "SELECT version FROM items WHERE id = ?", id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAnUpdateOfAnItemKeepsItsOldVersionInHistory(t *testing.T) {
	d := openItems(t,
		setUSD,
		"UPDATE items SET description = 'old', unit = 'box', category = 'tools', selling_price = 500, created_at = 7, updated_at = 8 WHERE id = 1",
		"INSERT INTO item_tags (item_id, tag) VALUES (1, 'red'), (1, 'Blue'), (1, 'green')",
	)
	// The setup updated item 1 once; take that as the starting version.
	start := itemVersion(t, d, 1)

	if _, err := d.ExecContext(t.Context(), "UPDATE items SET name = 'New', updated_at = 99 WHERE id = 1"); err != nil {
		t.Fatal(err)
	}

	if got := itemVersion(t, d, 1); got != start+1 {
		t.Errorf("version = %d, want %d: the raise must not fire the trigger again", got, start+1)
	}
	var (
		sku, name, description, unit, category, tags string
		price, created, updated                      int64
		version                                      int64
		imageID, archived                            sql.NullInt64
	)
	err := d.QueryRowContext(t.Context(), `SELECT sku, name, description, unit, category, selling_price,
		image_id, version, archived_at, created_at, updated_at, tags FROM items_history WHERE id = 1 AND version = ?`, start).Scan(
		&sku, &name, &description, &unit, &category, &price, &imageID, &version, &archived, &created, &updated, &tags)
	if err != nil {
		t.Fatal(err)
	}
	if sku != "KIT-1" || name != "Kit" || description != "old" || unit != "box" || category != "tools" ||
		price != 500 || imageID.Valid || version != start || archived.Valid || created != 7 || updated != 8 {
		t.Errorf("history holds %s %s %s %s %s %d %v v%d %v %d %d, want the values before the update",
			sku, name, description, unit, category, price, imageID, version, archived, created, updated)
	}
	if tags != "Blue,green,red" {
		t.Errorf("history tags = %q, want %q: tags as listed, joined by commas", tags, "Blue,green,red")
	}
}

func TestHistoryTagsAreEmptyWithoutTagsAndTwoUpdatesKeepTwoRows(t *testing.T) {
	d := openItems(t)
	for _, s := range []string{
		"UPDATE items SET updated_at = 1 WHERE id = 1",
		"INSERT INTO item_tags (item_id, tag) VALUES (1, 'red')",
		"UPDATE items SET updated_at = 2 WHERE id = 1",
	} {
		if _, err := d.ExecContext(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := historyOf(t, d, 1), []string{"1:", "2:red"}; !slices.Equal(got, want) {
		t.Errorf("history = %q, want %q", got, want)
	}
	if got := itemVersion(t, d, 1); got != 3 {
		t.Errorf("version = %d, want 3", got)
	}
	if got := historyOf(t, d, 2); len(got) != 0 {
		t.Errorf("an untouched item has history %q", got)
	}
}

func TestItemHistoryIsKeptAsWritten(t *testing.T) {
	d := openItems(t, "UPDATE items SET updated_at = 1 WHERE id = 1")
	runEach(t, d, []allowedCase{
		{"change a history row", "UPDATE items_history SET name = 'X'", false},
		{"delete a history row", "DELETE FROM items_history", false},
		{"replace a history row", "INSERT OR REPLACE INTO items_history (id, sku, name, version, created_at, updated_at, tags) VALUES (1, 'KIT-1', 'Kit', 1, 0, 0, '')", false},
		{"insert the same version twice", "INSERT INTO items_history (id, sku, name, version, created_at, updated_at, tags) VALUES (1, 'KIT-1', 'Kit', 1, 0, 0, '')", false},
		{"insert another version", "INSERT INTO items_history (id, sku, name, version, created_at, updated_at, tags) VALUES (1, 'KIT-1', 'Kit', 5, 0, 0, '')", true},
	})
}

func TestVersionsMigrationKeepsVersionsAndTagsAndRefusesCommas(t *testing.T) {
	names := []string{
		"0001_accounts.sql", "0002_users.sql", "0003_tokens.sql", "0004_token_prune_indexes.sql",
		"0005_root_is_fixed.sql", "0006_items.sql",
	}
	old := func(t *testing.T, tags string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "invend.db")
		d, err := db.OpenWith(t.Context(), path, builtIn(t, names...))
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		_, err = d.ExecContext(t.Context(), `
			INSERT INTO items (id, sku, name, version, created_at, updated_at) VALUES (4, 'KIT-4', 'Kit', 3, 0, 0);
			INSERT INTO items (id, sku, name, created_at, updated_at) VALUES (9, 'KIT-9', 'Kit', 0, 0);
			INSERT INTO item_tags (item_id, tag) VALUES (4, 'red'), (4, 'Blue'), (9, `+tags+`);`)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}

	t.Run("an item and its tags carry over", func(t *testing.T) {
		d, err := db.Open(t.Context(), old(t, "'a b'"))
		if err != nil {
			t.Fatalf("migrate: %v", err)
		}
		defer d.Close()
		if got := itemVersion(t, d, 4); got != 3 {
			t.Errorf("version = %d, want 3", got)
		}
		var tags string
		err = d.QueryRowContext(t.Context(), "SELECT group_concat(tag, '|') FROM (SELECT tag FROM item_tags WHERE item_id = 4 ORDER BY tag)").Scan(&tags)
		if err != nil || tags != "Blue|red" {
			t.Errorf("tags = %q (%v), want Blue|red", tags, err)
		}
		var n int
		if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM items_history").Scan(&n); err != nil || n != 0 {
			t.Errorf("history rows = %d (%v), want none", n, err)
		}
	})

	t.Run("a comma in a tag stops the migration naming the item", func(t *testing.T) {
		path := old(t, "'x,y'")
		_, err := db.Open(t.Context(), path)
		if err == nil || !strings.Contains(err.Error(), "KIT-9") || !strings.Contains(err.Error(), "0007") {
			t.Fatalf("got %v, want an error naming migration 0007 and item KIT-9", err)
		}
	})
}

func TestVersionsMigrationVersionsUsersAndDatesTheirLastChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, builtIn(t,
		"0001_accounts.sql", "0002_users.sql", "0003_tokens.sql", "0004_token_prune_indexes.sql",
		"0005_root_is_fixed.sql", "0006_items.sql"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.ExecContext(t.Context(), `
		INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (1, 'root', randomblob(32), 1, 100, 300);
		INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at, deactivated_at) VALUES (2, 'ann', randomblob(32), 0, 200, 200, 500);
		INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES (3, 'bob', randomblob(32), 0, 50, 50);`)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()

	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	defer d.Close()

	tests := []struct {
		name          string
		id            int64
		wantUpdatedAt int64
	}{
		{"root, whose key was issued last", 1, 300},
		{"a deactivated user, deactivated last", 2, 500},
		{"a user never changed since it was made", 3, 50},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var version, updatedAt int64
			err := d.QueryRowContext(t.Context(), "SELECT version, updated_at FROM users WHERE id = ?", tt.id).Scan(&version, &updatedAt)
			if err != nil {
				t.Fatal(err)
			}
			if version != 1 || updatedAt != tt.wantUpdatedAt {
				t.Errorf("version = %d, updated_at = %d, want 1 and %d", version, updatedAt, tt.wantUpdatedAt)
			}
		})
	}
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM users_history").Scan(&n); err != nil || n != 0 {
		t.Errorf("history rows = %d (%v), want none: the backfill is not a change", n, err)
	}
}

func TestVersionsMigrationKeepsTheCurrencyVersionAndDatesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invend.db")
	old, err := db.OpenWith(t.Context(), path, builtIn(t,
		"0001_accounts.sql", "0002_users.sql", "0003_tokens.sql", "0004_token_prune_indexes.sql",
		"0005_root_is_fixed.sql", "0006_items.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(t.Context(), "INSERT INTO currency (id, code, exponent, symbol, version) VALUES (1, 'USD', 2, '$', 3)"); err != nil {
		t.Fatal(err)
	}
	old.Close()

	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	defer d.Close()
	var version, updatedAt, history int64
	err = d.QueryRowContext(t.Context(),
		"SELECT version, updated_at, (SELECT count(*) FROM currency_history) FROM currency").Scan(&version, &updatedAt, &history)
	if err != nil {
		t.Fatal(err)
	}
	if version != 3 || updatedAt == 0 || history != 0 {
		t.Errorf("version = %d, updated_at = %d, history rows = %d; want 3, a date and none", version, updatedAt, history)
	}
}

func TestACurrencyUpdateKeepsItsOldVersionInHistory(t *testing.T) {
	d := openItems(t, setUSD)
	runEach(t, d, []allowedCase{
		{"change the symbol with plain SQL", "UPDATE currency SET symbol = 'US$'", true},
		{"change the code with plain SQL", "UPDATE currency SET code = 'EUR'", true},
	})
	rows, err := d.QueryContext(t.Context(), "SELECT code, symbol, version FROM currency_history ORDER BY version")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var code, symbol string
		var version int
		if err := rows.Scan(&code, &symbol, &version); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d:%s:%s", version, code, symbol))
	}
	if want := []string{"1:USD:$", "2:USD:US$"}; !slices.Equal(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
	var version int
	if err := d.QueryRowContext(t.Context(), "SELECT version FROM currency").Scan(&version); err != nil || version != 3 {
		t.Errorf("version = %d (%v), want 3: one raise per update", version, err)
	}
}

func TestCurrencyHistoryRefusesUpdateAndDelete(t *testing.T) {
	d := openItems(t, setUSD, "UPDATE currency SET symbol = 'US$'")
	runEach(t, d, []allowedCase{
		{"update a row", "UPDATE currency_history SET symbol = 'x'", false},
		{"delete a row", "DELETE FROM currency_history", false},
	})
}

func TestUsersAreNeverDeleted(t *testing.T) {
	const (
		insertUser = "INSERT INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES "
		replace    = "INSERT OR REPLACE INTO users (id, name, key_hash, is_root, created_at, key_issued_at) VALUES "
	)
	d := openItems(t,
		insertUser+"(1, 'root', randomblob(32), 1, 0, 0)",
		insertUser+"(2, 'ann', randomblob(32), 0, 0, 0)",
		"UPDATE users SET name = 'ann2' WHERE id = 2",
	)
	runEach(t, d, []allowedCase{
		{"delete a user", "DELETE FROM users WHERE id = 2", false},
		{"delete root", "DELETE FROM users WHERE id = 1", false},
		{"delete every user", "DELETE FROM users", false},
		{"replace on an existing id", replace + "(2, 'bob', randomblob(32), 0, 0, 0)", false},
		{"replace root on its id", replace + "(1, 'boss', randomblob(32), 1, 0, 0)", false},
		{"replace colliding on name", replace + "(3, 'ANN2', randomblob(32), 0, 0, 0)", false},
		{"insert a new user", insertUser + "(3, 'cy', randomblob(32), 0, 0, 0)", true},
		{"delete a user with no sessions, tokens or actions", "DELETE FROM users WHERE id = 3", false},
	})

	var name string
	var version int64
	if err := d.QueryRowContext(t.Context(), "SELECT name, version FROM users WHERE id = 2").Scan(&name, &version); err != nil {
		t.Fatal(err)
	}
	if name != "ann2" || version != 2 {
		t.Errorf("user 2 = %q at version %d, want ann2 at version 2", name, version)
	}
	var n int
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM users").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("%d users, want 3", n)
	}
	if err := d.QueryRowContext(t.Context(), "SELECT count(*) FROM users_history WHERE id = 2").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("%d history rows for user 2, want 1", n)
	}
}
