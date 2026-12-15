package web

import (
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/currency"
)

func same(s string) diffPart    { return diffPart{Text: s, State: diffSame} }
func removed(s string) diffPart { return diffPart{Text: s, State: diffRemoved} }
func added(s string) diffPart   { return diffPart{Text: s, State: diffAdded} }

func TestWordDiffMarksOnlyChangedWords(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		old, cur string
		want     []diffPart
	}{
		{
			name: "one word replaced",
			old:  "the quick brown fox", cur: "the quick red fox",
			want: []diffPart{same("the quick"), removed("brown"), added("red"), same("fox")},
		},
		{
			name: "words added at the end",
			old:  "a sturdy box", cur: "a sturdy box with a lid",
			want: []diffPart{same("a sturdy box"), added("with a lid")},
		},
		{
			name: "words removed in the middle",
			old:  "one two three four", cur: "one four",
			want: []diffPart{same("one"), removed("two three"), same("four")},
		},
		{
			name: "spacing alone is no change",
			old:  "a  b   c", cur: "a b c",
			want: []diffPart{same("a b c")},
		},
		{
			name: "from empty",
			old:  "", cur: "new text",
			want: []diffPart{added("new text")},
		},
		{
			name: "to empty",
			old:  "old text", cur: "",
			want: []diffPart{removed("old text")},
		},
		{
			name: "both empty",
			old:  "", cur: "",
			want: []diffPart{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := wordDiff(tt.old, tt.cur); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("wordDiff(%q, %q) = %v, want %v", tt.old, tt.cur, got, tt.want)
			}
		})
	}
}

func TestWordDiffKeepsLineBreaks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		old, cur string
		want     []diffPart
	}{
		{
			name: "a word changed on the second line",
			old:  "first line\nsecond line", cur: "first line\nsecond row",
			want: []diffPart{same("first line"), same("\n"), same("second"), removed("line"), added("row")},
		},
		{
			name: "a line break added",
			old:  "one two", cur: "one\ntwo",
			want: []diffPart{same("one"), added("\n"), same("two")},
		},
		{
			name: "a blank line kept",
			old:  "a\n\nb", cur: "a\n\nc",
			want: []diffPart{same("a"), same("\n"), same("\n"), removed("b"), added("c")},
		},
		{
			name: "a carriage return is not a word",
			old:  "a\r\nb", cur: "a\r\nb",
			want: []diffPart{same("a"), same("\n"), same("b")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := wordDiff(tt.old, tt.cur); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("wordDiff(%q, %q) = %v, want %v", tt.old, tt.cur, got, tt.want)
			}
		})
	}
}

func words(prefix string, n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = prefix + strconv.Itoa(i)
	}
	return strings.Join(w, " ")
}

// Not parallel: it bounds wall-clock time, which tests running beside it would stretch.
func TestWordDiffFallsBackPastTheCap(t *testing.T) {
	tests := []struct {
		name     string
		old, cur string
		want     []diffPart
	}{
		{
			name: "just past the cap",
			old:  words("a", 1025), cur: words("b", 1025),
			want: []diffPart{removed(words("a", 1025)), added(words("b", 1025))},
		},
		{
			name: "two huge inputs",
			old:  words("a", 200_000), cur: words("b", 200_000),
			want: []diffPart{removed(words("a", 200_000)), added(words("b", 200_000))},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Now()
			got := wordDiff(tt.old, tt.cur)
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("wordDiff took %v, want it bounded", took)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("wordDiff fell back to %d parts, want one removed and one added", len(got))
			}
		})
	}
}

func tagsOf(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "tag" + strconv.Itoa(i)
	}
	return out
}

func TestTagChangesListRemovedAndAdded(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 50)
	twenty := append(tagsOf(19), long)
	tests := []struct {
		name        string
		old, cur    []string
		wantChange  bool
		wantRemoved []string
		wantAdded   []string
	}{
		{
			name: "one removed and one added",
			old:  []string{"blue", "large"}, cur: []string{"large", "red"},
			wantChange: true, wantRemoved: []string{"blue"}, wantAdded: []string{"red"},
		},
		{
			name: "casing alone is no change",
			old:  []string{"Blue", "large"}, cur: []string{"blue", "LARGE"},
		},
		{
			name: "no tags to twenty with one of 50 characters",
			old:  []string{}, cur: twenty,
			wantChange: true, wantRemoved: []string{}, wantAdded: sortedTags(twenty),
		},
		{
			name: "twenty to none",
			old:  twenty, cur: []string{},
			wantChange: true, wantRemoved: sortedTags(twenty), wantAdded: []string{},
		},
		{
			name: "the same tags",
			old:  twenty, cur: twenty,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev := &catalog.Item{Name: "n", Tags: tt.old}
			cur := &catalog.Item{Name: "n", Tags: tt.cur}
			got := itemChanges(prev, cur, prices{})
			if !tt.wantChange {
				if len(got) != 0 {
					t.Fatalf("itemChanges = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Kind != changeTags {
				t.Fatalf("itemChanges = %+v, want one tags change", got)
			}
			if !reflect.DeepEqual(got[0].RemovedTags, tt.wantRemoved) {
				t.Errorf("removed = %q, want %q", got[0].RemovedTags, tt.wantRemoved)
			}
			if !reflect.DeepEqual(got[0].AddedTags, tt.wantAdded) {
				t.Errorf("added = %q, want %q", got[0].AddedTags, tt.wantAdded)
			}
		})
	}
}

// sortedTags is tags in the order the diff lists them, which for these
// lower-case tags is byte order.
func sortedTags(tags []string) []string {
	out := append([]string{}, tags...)
	for i := range out {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func ptr(n int64) *int64 { return &n }

func baseItem() catalog.Item {
	return catalog.Item{
		ID: 7, SKU: "BOX-1", Name: "Box", Description: "A box.", Unit: "piece", Category: "Packing",
		Tags: []string{"brown"}, SellingPrice: ptr(150), ImageID: ptr(3), HasImage: true, Version: 2,
	}
}

func labels(cs []fieldChange) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.Label)
	}
	return out
}

func TestItemChangesListOnlyWhatChanged(t *testing.T) {
	t.Parallel()
	usd := prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}}
	longDescription := "A sturdy cardboard box for shipping small parts and samples."
	tests := []struct {
		name string
		edit func(*catalog.Item)
		want []fieldChange
	}{
		{
			name: "nothing changed",
			edit: func(*catalog.Item) {},
			want: []fieldChange{},
		},
		{
			name: "a rename",
			edit: func(it *catalog.Item) { it.Name = "Crate" },
			want: []fieldChange{{Label: "Name", Kind: changeInline, Old: "Box", New: "Crate"}},
		},
		{
			name: "a long description is a word diff",
			edit: func(it *catalog.Item) { it.Description = longDescription },
			want: []fieldChange{{
				Label: "Description", Kind: changeWords, Old: "A box.", New: longDescription,
				Words: wordDiff("A box.", longDescription),
			}},
		},
		{
			name: "the category cleared",
			edit: func(it *catalog.Item) { it.Category = "" },
			want: []fieldChange{{Label: "Category", Kind: changeInline, Old: "Packing", New: ""}},
		},
		{
			name: "the price removed",
			edit: func(it *catalog.Item) { it.SellingPrice = nil },
			want: []fieldChange{{Label: "Selling price", Kind: changeInline, Old: "$" + noBreakSpace + "1.50"}},
		},
		{
			name: "a threshold set",
			edit: func(it *catalog.Item) { it.LowStockThreshold = ptr(0) },
			want: []fieldChange{{Label: "Low-stock threshold", Kind: changeInline, New: "0"}},
		},
		{
			name: "the image replaced",
			edit: func(it *catalog.Item) { it.ImageID = ptr(9) },
			want: []fieldChange{{Label: "Image", Kind: changeImage, OldImage: 3, NewImage: 9}},
		},
		{
			name: "the image removed",
			edit: func(it *catalog.Item) { it.ImageID, it.HasImage = nil, false },
			want: []fieldChange{{Label: "Image", Kind: changeImage, OldImage: 3}},
		},
		{
			name: "archived",
			edit: func(it *catalog.Item) { it.ArchivedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
			want: []fieldChange{{Label: "Status", Kind: changeInline, Old: "Active", New: "Archived"}},
		},
		{
			name: "the version alone",
			edit: func(it *catalog.Item) { it.Version++ },
			want: []fieldChange{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev, cur := baseItem(), baseItem()
			tt.edit(&cur)
			if got := itemChanges(&prev, &cur, usd); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("itemChanges = %+v, want %+v", got, tt.want)
			}
		})
	}
	t.Run("every field in order", func(t *testing.T) {
		prev, cur := baseItem(), catalog.Item{
			SKU: "CRATE-2", Name: "Crate", Description: "Wood.", Unit: "set", Category: "Storage",
			Tags: []string{"pine"}, SellingPrice: ptr(9), LowStockThreshold: ptr(2), ArchivedAt: time.Now(),
		}
		want := []string{"Name", "SKU", "Category", "Unit", "Selling price", "Low-stock threshold", "Description", "Tags", "Image", "Status"}
		if got := labels(itemChanges(&prev, &cur, usd)); !reflect.DeepEqual(got, want) {
			t.Errorf("labels = %q, want %q", got, want)
		}
	})
}

func TestItemChangesOfTheFirstVersionHaveNothingToCompare(t *testing.T) {
	t.Parallel()
	cur := baseItem()
	tests := []struct {
		name      string
		prev, cur *catalog.Item
	}{
		{name: "no earlier version", prev: nil, cur: &cur},
		{name: "neither version", prev: nil, cur: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := itemChanges(tt.prev, tt.cur, prices{})
			if got == nil || len(got) != 0 {
				t.Errorf("itemChanges = %#v, want an empty list", got)
			}
		})
	}
}

func TestPriceChangeUsesTheMoneyFormatter(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		cur      currency.Currency
		symbol   string
		old, new *int64
		wantOld  string
		wantNew  string
	}{
		{
			name: "the largest price in USD", cur: currency.Currency{Code: "USD", Exponent: 2}, symbol: "$",
			old: ptr(1), new: ptr(currency.MaxPrice),
			wantOld: "$" + noBreakSpace + "0.01", wantNew: "$" + noBreakSpace + "10,000,000,000,000.00",
		},
		{
			name: "the largest price in JPY", cur: currency.Currency{Code: "JPY", Exponent: 0}, symbol: "¥",
			old: nil, new: ptr(currency.MaxPrice),
			wantOld: "", wantNew: "¥" + noBreakSpace + "1,000,000,000,000,000",
		},
		{
			name: "three decimals in KWD", cur: currency.Currency{Code: "KWD", Exponent: 3}, symbol: "KD",
			old: ptr(1250), new: ptr(0),
			wantOld: "KD" + noBreakSpace + "1.250", wantNew: "KD" + noBreakSpace + "0.000",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			money := prices{setting: &catalog.CurrencySetting{Currency: tt.cur, Symbol: tt.symbol}}
			prev, cur := baseItem(), baseItem()
			prev.SellingPrice, cur.SellingPrice = tt.old, tt.new
			got := itemChanges(&prev, &cur, money)
			want := []fieldChange{{Label: "Selling price", Kind: changeInline, Old: tt.wantOld, New: tt.wantNew}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("itemChanges = %+v, want %+v", got, want)
			}
		})
	}
}

func TestUserChangesNeverShowAKey(t *testing.T) {
	t.Parallel()
	base := auth.User{ID: 4, Name: "dana", KeyVersion: 1, Version: 3, KeyIssuedAt: time.Unix(100, 0)}
	tests := []struct {
		name string
		edit func(*auth.User)
		want []fieldChange
	}{
		{
			name: "a new key says only that it was replaced",
			edit: func(u *auth.User) { u.KeyVersion, u.KeyIssuedAt = 2, time.Unix(200, 0) },
			want: []fieldChange{{Label: "Key", Kind: changeText, New: "Replaced"}},
		},
		{
			name: "a rename",
			edit: func(u *auth.User) { u.Name = "dana-k" },
			want: []fieldChange{{Label: "Name", Kind: changeInline, Old: "dana", New: "dana-k"}},
		},
		{
			name: "deactivated",
			edit: func(u *auth.User) { u.DeactivatedAt = time.Unix(300, 0) },
			want: []fieldChange{{Label: "Status", Kind: changeInline, Old: "Active", New: "Deactivated"}},
		},
		{
			name: "nothing shown changed",
			edit: func(u *auth.User) { u.Version++ },
			want: []fieldChange{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev, cur := base, base
			tt.edit(&cur)
			if got := userChanges(&prev, &cur); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("userChanges = %+v, want %+v", got, tt.want)
			}
		})
	}
	t.Run("the first version", func(t *testing.T) {
		if got := userChanges(nil, &base); got == nil || len(got) != 0 {
			t.Errorf("userChanges = %#v, want an empty list", got)
		}
	})
}

func TestCurrencyChangesListCodeAndSymbol(t *testing.T) {
	t.Parallel()
	usd := catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}
	tests := []struct {
		name string
		prev *catalog.CurrencySetting
		cur  catalog.CurrencySetting
		want []fieldChange
	}{
		{
			name: "the code and symbol changed",
			prev: &usd, cur: catalog.CurrencySetting{Currency: currency.Currency{Code: "EUR", Exponent: 2}, Symbol: "€"},
			want: []fieldChange{
				{Label: "Currency", Kind: changeInline, Old: "USD", New: "EUR"},
				{Label: "Symbol", Kind: changeInline, Old: "$", New: "€"},
			},
		},
		{
			name: "the symbol alone",
			prev: &usd, cur: catalog.CurrencySetting{Currency: usd.Currency, Symbol: "US$"},
			want: []fieldChange{{Label: "Symbol", Kind: changeInline, Old: "$", New: "US$"}},
		},
		{name: "the first setting", prev: nil, cur: usd, want: []fieldChange{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := currencyChanges(tt.prev, &tt.cur); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("currencyChanges = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDiffNeverUsesTrustedHTML(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("diff.go")
	if err != nil {
		t.Fatalf("read diff.go: %v", err)
	}
	if strings.Contains(string(src), "template"+".HTML") {
		t.Error("diff.go uses trusted HTML; leave escaping to the template")
	}
}

func TestDiffChangesPassHostileTextThroughUnchanged(t *testing.T) {
	t.Parallel()
	unbroken := strings.Repeat("W", 180)
	tests := []struct {
		name string
		text string
	}{
		{name: "a script tag", text: `<script>alert("x")</script>`},
		{name: "quotes and an ampersand", text: `Tom & "Jerry's" <b>`},
		{name: "right-to-left text", text: "صندوق كرتون كبير mixed עברית"},
		{name: "an unbroken 180-character string", text: unbroken},
		{name: "a long hostile description", text: `<img src=x onerror="alert(1)"> & ` + unbroken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prev, cur := baseItem(), baseItem()
			cur.Name, cur.Description = tt.text, tt.text
			got := itemChanges(&prev, &cur, prices{})
			if len(got) != 2 {
				t.Fatalf("itemChanges = %+v, want the name and description", got)
			}
			for _, c := range got {
				if c.New != tt.text {
					t.Errorf("%s New = %q, want %q", c.Label, c.New, tt.text)
				}
				if c.Kind != changeWords {
					continue
				}
				var addedText []string
				for _, p := range c.Words {
					if p.State == diffAdded {
						addedText = append(addedText, p.Text)
					}
				}
				if joined := strings.Join(addedText, " "); joined != tt.text {
					t.Errorf("%s added words = %q, want %q", c.Label, joined, tt.text)
				}
			}
		})
	}
}
