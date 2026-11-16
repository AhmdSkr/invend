package db_test

import (
	"crypto/sha256"
	"io/fs"
	"path/filepath"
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
	insert := "INSERT INTO item_images (item_id, type, bytes) VALUES "
	runEach(t, d, []allowedCase{
		{"a gif", insert + "(1, 'image/gif', x'00')", false},
		{"no bytes", insert + "(1, 'image/png', x'')", false},
		{"bytes over the cap", insert + "(1, 'image/png', zeroblob(512001))", false},
		{"bytes at the cap", insert + "(1, 'image/webp', zeroblob(512000))", true},
		{"a second image", insert + "(1, 'image/png', x'00')", false},
		{"an image of a missing item", insert + "(99, 'image/png', x'00')", false},
		{"a jpeg", insert + "(2, 'image/jpeg', x'00')", true},
	})
}

func TestTagsAndImagesHoldOntoTheirItem(t *testing.T) {
	d := openItems(t,
		"INSERT INTO item_tags (item_id, tag) VALUES (1, 'red')",
		"INSERT INTO item_images (item_id, type, bytes) VALUES (2, 'image/png', x'00')",
		// Without the delete trigger only the references stand in the way.
		"DROP TRIGGER items_never_deleted",
	)
	runEach(t, d, []allowedCase{
		{"delete an item with a tag", "DELETE FROM items WHERE id = 1", false},
		{"delete an item with an image", "DELETE FROM items WHERE id = 2", false},
		{"move a tag to a missing item", "UPDATE item_tags SET item_id = 99", false},
	})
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
