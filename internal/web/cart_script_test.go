package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
	"github.com/AhmdSkr/invend/internal/fieldcheck"
)

// The cart's figures are worked out in the browser by cart.js, by the rules
// the server checks a purchase with. These tests run that script under node and
// hold its answers against the server's own code (the currency package, the
// costing rules and the form's reading of a quantity), so a rule changed on one
// side and not the other fails here.

// cartJob is one call of an exported function of a script.
type cartJob struct {
	Fn   string `json:"fn"`
	Args []any  `json:"args"`
}

// big is a whole number as the driver reads it, so it keeps all its digits.
func big(n int64) map[string]string { return map[string]string{"big": strconv.FormatInt(n, 10)} }

// runCart runs the jobs on cart.js, as runScript does.
func runCart(t *testing.T, jobs []cartJob) []json.RawMessage {
	t.Helper()
	return runScript(t, "cart.js", jobs)
}

// jsonMu serialises the JSON calls of runScript. The tests that call it run in
// parallel, and the first use of a type by two of them at once races inside the
// standard library's reflection cache under the race detector.
var jsonMu sync.Mutex

// runScript runs the jobs on the static script name under node and returns each
// job's JSON answer. The test is skipped where node is not installed.
func runScript(t *testing.T, name string, jobs []cartJob) []json.RawMessage {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on the PATH, so " + name + " is not checked")
	}
	driver, err := filepath.Abs(filepath.Join("testdata", "cart-check.js"))
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("static", name))
	if err != nil {
		t.Fatal(err)
	}
	jsonMu.Lock()
	input, err := json.Marshal(jobs)
	jsonMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, driver, script)
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("node failed: %v\n%s", err, exit.Stderr)
		}
		t.Fatalf("node failed: %v", err)
	}
	var answers []json.RawMessage
	jsonMu.Lock()
	err = json.Unmarshal(out, &answers)
	jsonMu.Unlock()
	if err != nil || len(answers) != len(jobs) {
		t.Fatalf("node gave %d answers (%v), want %d: %s", len(answers), err, len(jobs), out)
	}
	return answers
}

// reading is what cart.js says of a typed value.
type reading struct {
	State  string `json:"state"`
	Minor  string `json:"minor"`
	Value  string `json:"value"`
	Reason string `json:"reason"`
}

// cartFailure is a rule a check of the cart says is broken.
type cartFailure struct {
	Rule    string   `json:"rule"`
	Field   string   `json:"field"`
	Marks   []string `json:"marks"`
	Reason  string   `json:"reason"`
	IsStock bool     `json:"isStock"`
}

// typedLine is a line as the page reads it from its row, with plenty of stock
// for a sale and none for a purchase, and its stock rules put aside.
func typedLine(quantity, money string, exponent int, code string, isQuantityTouched, isMoneyTouched bool) map[string]any {
	return map[string]any{
		"quantity": quantity, "money": money, "stockQuantity": big(costing.MaxQuantity), "stockValue": big(0), "unit": "",
		"exponent": exponent, "code": code, "isQuantityTouched": isQuantityTouched, "isMoneyTouched": isMoneyTouched,
	}
}

// failuresOf reads the answer of a check of one line or field.
func failuresOf(t *testing.T, raw json.RawMessage) []cartFailure {
	t.Helper()
	var got []cartFailure
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// reasonOfField is the reason of the first broken rule whose name starts with
// one of prefixes, or "".
func reasonOfField(t *testing.T, raw json.RawMessage, prefixes ...string) string {
	t.Helper()
	for _, f := range failuresOf(t, raw) {
		for _, p := range prefixes {
			if strings.HasPrefix(f.Rule, p) {
				return f.Reason
			}
		}
	}
	return ""
}

func TestCartReadsACostAsTheServerDoes(t *testing.T) {
	t.Parallel()
	texts := []string{
		"", "0", "00", "12", "12.5", "12.50", "12.505", "12.", ".5", "1.2.3", " 1", "1 ", "1,5", "-1", "+1", "1e3", "０", "٣",
		"0.001", "0.00", "007.50", "1000000000000", "1000000000000.00", "1000000000000.001", "1000000000000.01", "10000000000000.00",
		"1000000000000000", "1000000000000001", "1000000000000000.000", "99999999999999999999", "123456789012345678901234567890",
	}
	for _, c := range []currency.Currency{{Code: "JPY", Exponent: 0}, {Code: "USD", Exponent: 2}, {Code: "KWD", Exponent: 3}} {
		t.Run(c.Code, func(t *testing.T) {
			jobs := make([]cartJob, len(texts))
			for i, text := range texts {
				jobs[i] = cartJob{"parseCost", []any{text, c.Exponent, c.Code}}
			}
			for i, raw := range runCart(t, jobs) {
				var got reading
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatal(err)
				}
				want := reading{State: "ok"}
				minor, err := c.Parse(texts[i])
				switch {
				case texts[i] == "":
					want = reading{State: "blank"}
				case err != nil:
					want = reading{State: "invalid", Reason: sentence(err.Error())}
				case minor > costing.MaxUnitCost:
					want = reading{State: "invalid", Reason: sentence("a unit cost is at most " + c.Format(costing.MaxUnitCost))}
				default:
					want.Minor = strconv.FormatInt(minor, 10)
				}
				if got != want {
					t.Errorf("parseCost(%q, %s) = %+v, want %+v", texts[i], c.Code, got, want)
				}
			}
		})
	}
}

func TestCartReadsAQuantityAsTheServerDoes(t *testing.T) {
	t.Parallel()
	texts := []string{
		"", " ", "1", " 7 ", "+5", "-3", "0", "007", "1000000000", "1000000001", "9223372036854775807", "9223372036854775808",
		"-9223372036854775808", "-9223372036854775809", "1.5", "1e3", "٣", "five", "0x10", "1_000", "5 5", "99999999999999999999999",
	}
	jobs := make([]cartJob, len(texts))
	for i, text := range texts {
		jobs[i] = cartJob{"parseQuantity", []any{text}}
	}
	for i, raw := range runCart(t, jobs) {
		var got reading
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		want := reading{State: "ok"}
		n, err := strconv.ParseInt(strings.TrimSpace(texts[i]), 10, 64)
		switch {
		case strings.TrimSpace(texts[i]) == "":
			want = reading{State: "blank"}
		case err != nil:
			want = reading{State: "invalid", Reason: purchaseQuantityUnread}
		case n < 1 || n > costing.MaxQuantity:
			want = reading{State: "invalid", Reason: sentence("a quantity is 1 to " + strconv.FormatInt(costing.MaxQuantity, 10))}
		default:
			want.Value = strconv.FormatInt(n, 10)
		}
		if got != want {
			t.Errorf("parseQuantity(%q) = %+v, want %+v", texts[i], got, want)
		}
	}
}

func TestCartFormatsMoneyAsTheCurrencyDoes(t *testing.T) {
	t.Parallel()
	values := []int64{0, 1, 5, 9, 10, 99, 100, 999, 1000, 1250, 99999, 100000, 123456789, 1_000_000_000_000, currency.MaxPrice, costing.MaxValue}
	for _, c := range []currency.Currency{{Code: "JPY", Exponent: 0}, {Code: "USD", Exponent: 2}, {Code: "KWD", Exponent: 3}} {
		var jobs []cartJob
		var want []string
		for _, v := range values {
			jobs = append(jobs, cartJob{"format", []any{big(v), c.Exponent, false}}, cartJob{"format", []any{big(v), c.Exponent, true}})
			want = append(want, c.Format(v), c.Display(v))
		}
		for i, raw := range runCart(t, jobs) {
			var got string
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if got != want[i] {
				t.Errorf("%s: %s = %q, want %q", c.Code, fmt.Sprint(jobs[i].Args), got, want[i])
			}
		}
	}
}

// A blank quantity or cost gets the reason a value that cannot be read gets,
// but only once its field was touched: a new line starts with a quantity of 1
// and a blank cost on purpose.
func TestCartExplainsABlankFieldOnlyOnceTouched(t *testing.T) {
	t.Parallel()
	type said struct {
		Quantity string `json:"quantity"`
		Cost     string `json:"cost"`
	}
	quantities := []string{"", "  ", "1", "x", "0", "1000000001"}
	costs := []string{"", "x", "1.005", "12.50", "1000000000001"}
	for _, c := range []currency.Currency{{Code: "JPY", Exponent: 0}, {Code: "USD", Exponent: 2}} {
		t.Run(c.Code, func(t *testing.T) {
			type try struct {
				quantity, cost                   string
				isQuantityTouched, isCostTouched bool
			}
			var tries []try
			var jobs []cartJob
			for _, q := range quantities {
				for _, cost := range costs {
					for _, qt := range []bool{false, true} {
						for _, ct := range []bool{false, true} {
							tries = append(tries, try{q, cost, qt, ct})
							jobs = append(jobs, cartJob{"checkLine", []any{"purchase", typedLine(q, cost, c.Exponent, c.Code, qt, ct)}})
						}
					}
				}
			}
			for i, raw := range runCart(t, jobs) {
				got := said{Quantity: reasonOfField(t, raw, "quantity-"), Cost: reasonOfField(t, raw, "money-", "unit-limit", "price-min")}
				tr := tries[i]
				var want said
				switch n, err := strconv.ParseInt(strings.TrimSpace(tr.quantity), 10, 64); {
				case strings.TrimSpace(tr.quantity) == "":
					if tr.isQuantityTouched {
						want.Quantity = purchaseQuantityUnread
					}
				case err != nil:
					want.Quantity = purchaseQuantityUnread
				case n < 1 || n > costing.MaxQuantity:
					want.Quantity = sentence("a quantity is 1 to " + strconv.FormatInt(costing.MaxQuantity, 10))
				}
				minor, err := c.Parse(tr.cost)
				switch {
				case tr.cost == "":
					if tr.isCostTouched {
						want.Cost = sentence(err.Error())
					}
				case err != nil:
					want.Cost = sentence(err.Error())
				case minor > costing.MaxUnitCost:
					want.Cost = sentence("a unit cost is at most " + c.Format(costing.MaxUnitCost))
				}
				if got != want {
					t.Errorf("checkLine(purchase, %+v) = %+v, want %+v", tr, got, want)
				}
			}
		})
	}
}

// After Escape puts the list away, ArrowDown shows it again at once, with its
// first option selected, if it was searched for the text now in the box.
func TestCartReopensAPutAwayList(t *testing.T) {
	t.Parallel()
	type parked struct {
		Text  string   `json:"text"`
		Items []string `json:"items"`
	}
	cases := []struct {
		name   string
		parked *parked
		text   string
		want   []string
	}{
		{"same text", &parked{"lamp", []string{"a", "b"}}, "lamp", []string{"a", "b"}},
		{"empty text", &parked{"", []string{"a"}}, "", []string{"a"}},
		{"other text", &parked{"lamp", []string{"a"}}, "lamps", nil},
		{"nothing put away", nil, "lamp", nil},
		{"no items matched", &parked{"zzz", []string{}}, "zzz", nil},
	}
	jobs := make([]cartJob, len(cases))
	for i, c := range cases {
		jobs[i] = cartJob{"reopened", []any{c.parked, c.text}}
	}
	for i, raw := range runCart(t, jobs) {
		var got []string
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, cases[i].want) {
			t.Errorf("%s: reopened = %v, want %v", cases[i].name, got, cases[i].want)
		}
	}
}

func TestCartSelectsTheFirstOptionOfAListShown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		count      int
		text       string
		wantsFirst bool
		want       int
	}{
		{3, "lamp", false, 0}, {3, "lamp", true, 0}, {3, "", true, 0}, {3, "", false, -1},
		{0, "lamp", false, -1}, {0, "", true, -1},
	}
	jobs := make([]cartJob, len(cases))
	for i, c := range cases {
		jobs[i] = cartJob{"firstActive", []any{c.count, c.text, c.wantsFirst}}
	}
	for i, raw := range runCart(t, jobs) {
		var got int
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got != cases[i].want {
			t.Errorf("firstActive(%+v) = %d, want %d", cases[i], got, cases[i].want)
		}
	}
}

// The arrow keys of the cart's list pass over an archived item, which is shown
// but cannot be chosen.
func TestCartStepsOverArchivedItems(t *testing.T) {
	t.Parallel()
	type item struct {
		IsArchived bool `json:"isArchived"`
	}
	list := []item{{false}, {true}, {false}, {true}}
	cases := []struct {
		name  string
		items []item
		from  int
		step  int
		want  int
	}{
		{"down from none", list, -1, 1, 0},
		{"down skips an archived item", list, 0, 1, 2},
		{"down wraps past the archived end", list, 2, 1, 0},
		{"up from none", list, -1, -1, 2},
		{"up skips an archived item", list, 2, -1, 0},
		{"up wraps", list, 0, -1, 2},
		{"all archived", []item{{true}, {true}}, -1, 1, -1},
		{"none shown", []item{}, -1, 1, -1},
	}
	jobs := make([]cartJob, len(cases))
	for i, c := range cases {
		jobs[i] = cartJob{"nextSelectable", []any{c.items, c.from, c.step}}
	}
	for i, raw := range runCart(t, jobs) {
		var got int
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got != cases[i].want {
			t.Errorf("%s: nextSelectable = %d, want %d", cases[i].name, got, cases[i].want)
		}
	}
}

// An archived result is an option marked aria-disabled with the word Archived,
// and neither a click, Enter nor a scan adds it.
func TestACartResultOfAnArchivedItemCannotBeChosen(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "cart.js"))
	for _, want := range []string{
		`a.setAttribute("aria-disabled", "true")`, `a.setAttribute("data-archived", "")`, `el("span", "badge badge-ghost badge-sm shrink-0", "Archived")`,
		"isArchived: o.archived === true", "if (item.isArchived) return;", "nextSelectable(shown, active, step)",
		"if (!item.isArchived) setActive(i)", "is archived and can't be added",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("cart.js is missing %s", want)
		}
	}
}

// The cart writes a cost as the receipt does: the symbol, a no-break space and
// the grouped amount.
func TestCartWritesMoneyAsTheReceiptDoes(t *testing.T) {
	t.Parallel()
	values := []int64{0, 1, 99, 100, 1250, 3000, 123456789, currency.MaxPrice, costing.MaxValue}
	for _, c := range []currency.Currency{{Code: "JPY", Exponent: 0}, {Code: "USD", Exponent: 2}, {Code: "KWD", Exponent: 3}} {
		for _, symbol := range []string{currency.DefaultSymbol(c.Code), "$", "R$", "ل.ل."} {
			money := prices{setting: &catalog.CurrencySetting{Currency: c, Symbol: symbol}}
			var jobs []cartJob
			var want []string
			for _, v := range values {
				jobs = append(jobs, cartJob{"money", []any{big(v), c.Exponent, symbol}})
				want = append(want, priceText(money, &v))
			}
			for i, raw := range runCart(t, jobs) {
				var got string
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatal(err)
				}
				if got != want[i] {
					t.Errorf("%s %q: money(%d) = %q, want %q", c.Code, symbol, values[i], got, want[i])
				}
			}
		}
	}
	var got string
	raw := runCart(t, []cartJob{{"money", []any{big(1250), 2, ""}}})[0]
	if err := json.Unmarshal(raw, &got); err != nil || got != "12.50" {
		t.Errorf("money without a symbol = %q (%v), want 12.50", got, err)
	}
}

// cartLineCase is a line as typed, and the stock its item has.
type cartLineCase struct {
	quantity, cost string
	stock, value   int64
	exponent       int
}

// lineFigures is what cart.js works out of a line.
type lineFigures struct {
	LineCost    *string `json:"lineCost"`
	LineReason  string  `json:"lineReason"`
	StockReason string  `json:"stockReason"`
	Before      *string `json:"before"`
	After       *string `json:"after"`
}

func TestCartWorksOutALineAsTheCostingRulesDo(t *testing.T) {
	t.Parallel()
	cases := []cartLineCase{
		{"2", "1.25", 3, 1000, 2},
		{"1", "0.01", 1, 1, 2},
		{"1", "0", 0, 0, 2},
		{"5", "2", 0, 0, 0},
		{"", "1.00", 1, 1, 2},
		{"2", "", 1, 1, 2},
		{"0", "1.00", 1, 1, 2},
		{"x", "1.00", 1, 1, 2},
		{"2", "1.005", 1, 1, 2},
		{"1", "1", 1, 5, 0},                       // 6 over 2, rounds to 3
		{"1", "0", 2, 1, 0},                       // a half rounds up: 1 over 3
		{"1", "0", 2, 3, 0},                       // 3 over 3
		{"1", "0", 3, 8, 0},                       // 8 over 4
		{"1", "0", 2, 7, 0},                       // 7 over 3
		{"1", "0", 0, 100, 0},                     // no stock, so no average, and none after one unit at no cost
		{"1000000000", "1000.01", 0, 0, 2},        // the line is over its limit
		{"1000000", "1000000.00", 0, 0, 2},        // so is this one
		{"1", "1000000000000", 0, 0, 0},           // the unit cost at its limit
		{"1", "1000000000001", 0, 0, 0},           // over it
		{"1000000", "1000000", 0, 0, 0},           // the line at its limit
		{"1", "1", costing.MaxQuantity, 0, 0},     // the quantity on hand over its limit
		{"1", "1", costing.MaxQuantity - 1, 0, 0}, // the quantity on hand at its limit
		{"1", "5", 1, costing.MaxValue - 4, 0},    // the value over its limit
		{"1", "4", 1, costing.MaxValue - 4, 0},    // the value at its limit
		{"1000000000", "1", 1, 0, 0},              // quantity over its limit for the stock
		{"1", "0.001", 7, 123456789, 3},
		{"3", "12.345", 11, 98765, 3},
	}
	rng := rand.New(rand.NewSource(1))
	for range 300 {
		cases = append(cases, cartLineCase{
			quantity: strconv.Itoa(1 + rng.Intn(2000)),
			cost:     fmt.Sprintf("%d.%02d", rng.Intn(5000), rng.Intn(100)),
			stock:    int64(rng.Intn(500)),
			value:    int64(rng.Intn(10_000_000)),
			exponent: 2,
		})
	}
	jobs := make([]cartJob, len(cases))
	for i, c := range cases {
		jobs[i] = cartJob{"figures", []any{c.quantity, c.cost, big(c.stock), big(c.value), c.exponent, "USD"}}
	}
	text := func(n int64, ok bool) *string {
		if !ok {
			return nil
		}
		s := strconv.FormatInt(n, 10)
		return &s
	}
	same := func(a, b *string) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	for i, raw := range runCart(t, jobs) {
		c := cases[i]
		var got lineFigures
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}

		var want lineFigures
		cur := currency.Currency{Code: "USD", Exponent: c.exponent}
		stock := costing.Stock{Quantity: c.stock, Value: c.value}
		want.Before = text(costing.Average(stock))
		quantity, quantityErr := strconv.ParseInt(strings.TrimSpace(c.quantity), 10, 64)
		unitCost, costErr := cur.Parse(c.cost)
		if quantityErr == nil && costErr == nil && 1 <= quantity && quantity <= costing.MaxQuantity && unitCost <= costing.MaxUnitCost {
			line, err := costing.LineCost(quantity, unitCost)
			if err != nil {
				want.LineReason = "set"
			} else {
				want.LineCost = text(line, true)
				next, err := costing.AddIncoming(stock, quantity, unitCost)
				if err != nil {
					want.StockReason = "set"
				} else {
					want.After = text(costing.Average(next))
				}
			}
		}

		if !same(got.LineCost, want.LineCost) || !same(got.Before, want.Before) || !same(got.After, want.After) ||
			(got.LineReason != "") != (want.LineReason != "") || (got.StockReason != "") != (want.StockReason != "") {
			t.Errorf("figures(%+v) = %s, want line cost %v, before %v, after %v, line refused %q, stock refused %q",
				c, raw, shownOrNone(want.LineCost), shownOrNone(want.Before), shownOrNone(want.After), want.LineReason, want.StockReason)
		}
	}
}

func TestCartReadsAPriceAsTheServerDoes(t *testing.T) {
	t.Parallel()
	texts := []string{
		"", "0", "00", "0.0", "0.00", "0.000", "0.001", "0.01", "1", "12.50", "12.505", "1.2.3", " 1", "-1", "1e3", "007.50",
		"1000000000000", "1000000000000.00", "1000000000000.01", "1000000000000.001", "1000000000000000", "1000000000000001",
		"99999999999999999999",
	}
	for _, c := range []currency.Currency{{Code: "JPY", Exponent: 0}, {Code: "USD", Exponent: 2}, {Code: "KWD", Exponent: 3}} {
		t.Run(c.Code, func(t *testing.T) {
			jobs := make([]cartJob, len(texts))
			for i, text := range texts {
				jobs[i] = cartJob{"parsePrice", []any{text, c.Exponent, c.Code}}
			}
			for i, raw := range runCart(t, jobs) {
				var got reading
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatal(err)
				}
				want := reading{State: "ok"}
				minor, err := c.Parse(texts[i])
				switch {
				case texts[i] == "":
					want = reading{State: "blank"}
				case err != nil:
					want = reading{State: "invalid", Reason: sentence(err.Error())}
				case minor < 1:
					want = reading{State: "invalid", Reason: sentence("a unit price is at least " + c.Format(1))}
				case minor > costing.MaxUnitCost:
					want = reading{State: "invalid", Reason: sentence("a unit price is at most " + c.Format(costing.MaxUnitCost))}
				default:
					want.Minor = strconv.FormatInt(minor, 10)
				}
				if got != want {
					t.Errorf("parsePrice(%q, %s) = %+v, want %+v", texts[i], c.Code, got, want)
				}
			}
		})
	}
}

// cartSaleLine is what cart.js says of a sale line.
type cartSaleLine struct {
	Amount      *string `json:"amount"`
	LineReason  string  `json:"lineReason"`
	StockReason string  `json:"stockReason"`
}

func TestCartWorksOutASaleLineAsTheServerDoes(t *testing.T) {
	t.Parallel()
	type saleCase struct {
		name     string
		quantity string
		price    string
		stock    int64
		unit     string
		exponent int
		amount   string // minor units, or "" when there is none
		line     string // the line total refusal, or ""
		inStock  string // the stock flag, or ""
	}
	usd := currency.Currency{Code: "USD", Exponent: 2}
	jpy := currency.Currency{Code: "JPY", Exponent: 0}
	line := func(c currency.Currency) string {
		return sentence("a line totals at most " + c.Format(costing.MaxLineValue))
	}
	cases := []saleCase{
		{name: "an ordinary line", quantity: "2", price: "1.25", stock: 5, unit: "pcs", exponent: 2, amount: "250"},
		{name: "the smallest price", quantity: "1", price: "0.01", stock: 1, unit: "pcs", exponent: 2, amount: "1"},
		{name: "a price of nothing", quantity: "1", price: "0", stock: 1, unit: "pcs", exponent: 2},
		{name: "a price of nothing with decimals", quantity: "1", price: "0.00", stock: 1, unit: "pcs", exponent: 2},
		{name: "the quantity exactly at stock", quantity: "5", price: "2", stock: 5, unit: "pcs", exponent: 0, amount: "10"},
		{name: "one over stock", quantity: "6", price: "2", stock: 5, unit: "pcs", exponent: 0, amount: "12", inStock: "Only 5 pcs in stock."},
		{name: "one over stock of none", quantity: "1", price: "2", stock: 0, unit: "kg", exponent: 0, amount: "2", inStock: "Only 0 kg in stock."},
		{name: "over stock with no unit", quantity: "3", price: "2", stock: 2, unit: "", exponent: 0, amount: "6", inStock: "Only 2 in stock."},
		{name: "over stock with a bad price", quantity: "3", price: "x", stock: 2, unit: "pcs", exponent: 2, inStock: "Only 2 pcs in stock."},
		{name: "a bad quantity is no stock flag", quantity: "0", price: "1", stock: 0, unit: "pcs", exponent: 2},
		{name: "the unit price at its limit", quantity: "1", price: "1000000000000", stock: 1, unit: "pcs", exponent: 0, amount: "1000000000000"},
		{name: "the unit price over its limit", quantity: "1", price: "1000000000001", stock: 1, unit: "pcs", exponent: 0},
		{name: "the line at its limit", quantity: "1000000", price: "1000000", stock: 1000000, unit: "pcs", exponent: 0, amount: "1000000000000"},
		{name: "the line over its limit", quantity: "1000001", price: "1000000", stock: 1000001, unit: "pcs", exponent: 0, line: line(jpy)},
		{name: "the line over its limit in dollars", quantity: "1000000000", price: "1000.01", stock: 1000000000, unit: "pcs", exponent: 2, line: line(usd)},
		{name: "a blank price", quantity: "1", price: "", stock: 1, unit: "pcs", exponent: 2},
	}
	jobs := make([]cartJob, len(cases))
	for i, c := range cases {
		code := "USD"
		if c.exponent == 0 {
			code = "JPY"
		}
		jobs[i] = cartJob{"saleFigures", []any{c.quantity, c.price, big(c.stock), c.unit, c.exponent, code}}
	}
	for i, raw := range runCart(t, jobs) {
		c := cases[i]
		t.Run(c.name, func(t *testing.T) {
			var got cartSaleLine
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			amount := ""
			if got.Amount != nil {
				amount = *got.Amount
			}
			if amount != c.amount || got.LineReason != c.line || got.StockReason != c.inStock {
				t.Errorf("saleFigures(%+v) = %s, want amount %q, line refusal %q, stock flag %q", c, raw, c.amount, c.line, c.inStock)
			}
		})
	}
}

func TestCartExplainsABlankPriceOnlyOnceTouched(t *testing.T) {
	t.Parallel()
	type said struct {
		Quantity string `json:"quantity"`
		Price    string `json:"price"`
	}
	quantities := []string{"", "1", "x", "1000000001"}
	prices := []string{"", "x", "0", "0.00", "1.005", "12.50", "1000000000001"}
	for _, c := range []currency.Currency{{Code: "JPY", Exponent: 0}, {Code: "USD", Exponent: 2}} {
		t.Run(c.Code, func(t *testing.T) {
			type try struct {
				quantity, price                   string
				isQuantityTouched, isPriceTouched bool
			}
			var tries []try
			var jobs []cartJob
			for _, q := range quantities {
				for _, p := range prices {
					for _, qt := range []bool{false, true} {
						for _, pt := range []bool{false, true} {
							tries = append(tries, try{q, p, qt, pt})
							jobs = append(jobs, cartJob{"checkLine", []any{"sale", typedLine(q, p, c.Exponent, c.Code, qt, pt)}})
						}
					}
				}
			}
			for i, raw := range runCart(t, jobs) {
				got := said{Quantity: reasonOfField(t, raw, "quantity-"), Price: reasonOfField(t, raw, "money-", "unit-limit", "price-min")}
				tr := tries[i]
				var want said
				switch n, err := strconv.ParseInt(strings.TrimSpace(tr.quantity), 10, 64); {
				case strings.TrimSpace(tr.quantity) == "":
					if tr.isQuantityTouched {
						want.Quantity = purchaseQuantityUnread
					}
				case err != nil:
					want.Quantity = purchaseQuantityUnread
				case n < 1 || n > costing.MaxQuantity:
					want.Quantity = sentence("a quantity is 1 to " + strconv.FormatInt(costing.MaxQuantity, 10))
				}
				minor, err := c.Parse(tr.price)
				switch {
				case tr.price == "":
					if tr.isPriceTouched {
						want.Price = sentence(err.Error())
					}
				case err != nil:
					want.Price = sentence(err.Error())
				case minor < 1:
					want.Price = sentence("a unit price is at least " + c.Format(1))
				case minor > costing.MaxUnitCost:
					want.Price = sentence("a unit price is at most " + c.Format(costing.MaxUnitCost))
				}
				if got != want {
					t.Errorf("checkLine(sale, %+v) = %+v, want %+v", tr, got, want)
				}
			}
		})
	}
}

// cartVerdict is what cart.js says of a whole form.
type cartVerdict struct {
	Cart    []cartFailure   `json:"cart"`
	Header  []cartFailure   `json:"header"`
	Lines   [][]cartFailure `json:"lines"`
	IsStale bool            `json:"isStale"`
	IsOk    bool            `json:"isOk"`
}

// sentLine is a line of a form as the page reads it from its row.
func formLine(item, quantity, money string, stock int64, unit string) map[string]any {
	return map[string]any{
		"item": item, "quantity": quantity, "money": money, "stockQuantity": big(stock), "stockValue": big(0), "unit": unit,
	}
}

// checkForm runs the whole form's check under node.
func checkForm(t *testing.T, mode string, fields map[string]string, lines []map[string]any) cartVerdict {
	t.Helper()
	form := map[string]any{"fields": fields, "lines": lines, "exponent": 2, "code": "USD"}
	var got cartVerdict
	if err := json.Unmarshal(runCart(t, []cartJob{{"checkForm", []any{mode, form}}})[0], &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func failureReasons(failures []cartFailure) []string {
	reasons := []string{}
	for _, f := range failures {
		reasons = append(reasons, f.Reason)
	}
	return reasons
}

// A header field is refused as the server's text rule refuses it, with its
// sentence, and with only the one reason the server gives.
func TestCartChecksAHeaderFieldAsTheServerDoes(t *testing.T) {
	t.Parallel()
	fields := []struct {
		mode, field, label string
		limit              int
		allowsLines        bool
	}{
		{"purchase", "supplier", "a supplier", 200, false},
		{"sale", "client", "a client", 200, false},
		{"purchase", "reference", "a reference", 100, false},
		{"sale", "reference", "a reference", 100, false},
		{"purchase", "note", "a note", 500, true},
		{"sale", "note", "a note", 500, true},
	}
	for _, f := range fields {
		t.Run(f.mode+" "+f.field, func(t *testing.T) {
			texts := []string{
				"", "x", " ", strings.Repeat("a", f.limit), strings.Repeat("a", f.limit+1), strings.Repeat("é", f.limit),
				strings.Repeat("é", f.limit+1), strings.Repeat("😀", f.limit), strings.Repeat("😀", f.limit+1),
				"  " + strings.Repeat("a", f.limit) + string(rune(0xa0)) + "\t", strings.Repeat(" ", f.limit+5), "\u0085" + strings.Repeat("a", f.limit),
				"a\x00b", "a\tb", "a\nb", "a\rb", "a\x7fb", "a\u0085b", "a\u009fb", "a" + string(rune(0xa0)) + "b", "a" + string(rune(0x200b)) + "b", "\nabc\n",
				strings.Repeat("a", f.limit+1) + "\x00", strings.Repeat("a", f.limit-1) + "\x00",
				strings.Repeat("a\r\n", f.limit/2), strings.Repeat("a\r\n", f.limit/2+1), "a\r\n\tb",
			}
			jobs := make([]cartJob, len(texts))
			for i, text := range texts {
				jobs[i] = cartJob{"checkHeader", []any{f.mode, f.field, text}}
			}
			for i, raw := range runCart(t, jobs) {
				want := []string{}
				if _, err := fieldcheck.Text(texts[i], fieldcheck.Rule{Label: f.label, MaxLen: f.limit, AllowsLines: f.allowsLines}); err != nil {
					want = append(want, sentence(err.Error()))
				}
				got := failuresOf(t, raw)
				if !slices.Equal(failureReasons(got), want) {
					t.Errorf("checkHeader(%s, %s, %q) = %v, want %v", f.mode, f.field, texts[i], failureReasons(got), want)
				}
				for _, g := range got {
					if !slices.Equal(g.Marks, []string{f.field}) {
						t.Errorf("checkHeader(%s, %s, %q) marks %v, want the field", f.mode, f.field, texts[i], g.Marks)
					}
				}
			}
		})
	}
}

// A field the other form has is no rule of this one.
func TestCartChecksOnlyTheHeaderFieldsOfItsForm(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 201)
	for field, mode := range map[string]string{"client": "purchase", "supplier": "sale"} {
		raw := runCart(t, []cartJob{{"checkHeader", []any{mode, field, long}}})[0]
		if got := failuresOf(t, raw); len(got) != 0 {
			t.Errorf("a %s form checks %s: %v", mode, field, got)
		}
	}
}

func TestCartChecksTheNumberOfLinesAsTheServerDoes(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"purchase", "sale"} {
		var counts []int
		var jobs []cartJob
		for _, n := range []int{0, 1, 2, 199, 200, 201, 1000} {
			counts = append(counts, n)
			jobs = append(jobs, cartJob{"checkCart", []any{mode, n}})
		}
		for i, raw := range runCart(t, jobs) {
			want := []string{}
			if counts[i] < 1 || counts[i] > 200 {
				want = append(want, sentence("a "+mode+" has 1 to 200 lines"))
			}
			if got := failureReasons(failuresOf(t, raw)); !slices.Equal(got, want) {
				t.Errorf("checkCart(%s, %d) = %v, want %v", mode, counts[i], got, want)
			}
		}
	}
}

// A sale line over the stock the page knows blocks the form, and the page
// says the stock may be out of date; a purchase has no such rule.
func TestCartBlocksALineOverStockOnlyInASale(t *testing.T) {
	t.Parallel()
	over := []map[string]any{formLine("1", "6", "2.00", 5, "pcs")}
	sale := checkForm(t, "sale", map[string]string{}, over)
	if sale.IsOk || !sale.IsStale {
		t.Fatalf("a sale of 6 of 5 in stock: ok %v, stale %v, want blocked and stale", sale.IsOk, sale.IsStale)
	}
	if got, want := failureReasons(sale.Lines[0]), []string{"Only 5 pcs in stock."}; !slices.Equal(got, want) {
		t.Errorf("the over-stock line says %v, want %v", got, want)
	}
	if got := sale.Lines[0][0]; !got.IsStock || !slices.Equal(got.Marks, []string{"quantity"}) {
		t.Errorf("the over-stock rule is %+v, want a stock rule marking the quantity", got)
	}
	purchase := checkForm(t, "purchase", map[string]string{}, over)
	if !purchase.IsOk || purchase.IsStale {
		t.Errorf("a purchase of 6 on 5 in stock: ok %v, stale %v, want sent", purchase.IsOk, purchase.IsStale)
	}
	atStock := checkForm(t, "sale", map[string]string{}, []map[string]any{formLine("1", "5", "2.00", 5, "pcs")})
	if !atStock.IsOk {
		t.Errorf("a sale of exactly the stock is blocked: %+v", atStock)
	}

	// A purchase can take an item's stock over its limit, which the server
	// refuses.
	full := checkForm(t, "purchase", map[string]string{}, []map[string]any{formLine("1", "1", "1.00", costing.MaxQuantity, "")})
	if want := []string{purchaseLineOverLimit}; full.IsOk || !full.IsStale || !slices.Equal(failureReasons(full.Lines[0]), want) {
		t.Errorf("a purchase over the stock limit = %+v, want blocked with %v", full, want)
	}
}

// On a sale's edit form a line's stock is the most it could take: a quantity
// over it blocks the form with the edit page's wording, one at it does not,
// and a line of an archived item is not checked. The new sale's cart keeps its
// own wording.
func TestCartBlocksALineOverItsLimitOnTheSaleEditForm(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "cart.js"))
	if !strings.Contains(js, "data-up-to") {
		t.Fatal("cart.js never names data-up-to")
	}
	upTo := func(quantity string, isArchived bool) []map[string]any {
		l := formLine("1", quantity, "2.00", 8, "pcs")
		l["isUpTo"], l["isArchived"] = true, isArchived
		return []map[string]any{l}
	}

	over := checkForm(t, "sale", map[string]string{}, upTo("9", false))
	if over.IsOk || !over.IsStale {
		t.Fatalf("a quantity of 9 over a limit of 8: ok %v, stale %v, want blocked and stale", over.IsOk, over.IsStale)
	}
	if got, want := failureReasons(over.Lines[0]), []string{"Up to 8 pcs, and the stock may have changed."}; !slices.Equal(got, want) {
		t.Errorf("the over-limit line says %v, want %v", got, want)
	}
	if got := over.Lines[0][0]; !got.IsStock || !slices.Equal(got.Marks, []string{"quantity"}) {
		t.Errorf("the over-limit rule is %+v, want a stock rule marking the quantity", got)
	}
	if atLimit := checkForm(t, "sale", map[string]string{}, upTo("8", false)); !atLimit.IsOk {
		t.Errorf("a quantity at the limit is blocked: %+v", atLimit)
	}
	if archived := checkForm(t, "sale", map[string]string{}, upTo("9", true)); !archived.IsOk {
		t.Errorf("a line of an archived item is blocked: %+v", archived)
	}
	plain := checkForm(t, "sale", map[string]string{}, []map[string]any{formLine("1", "9", "2.00", 8, "pcs")})
	if got, want := failureReasons(plain.Lines[0]), []string{"Only 8 pcs in stock."}; plain.IsOk || !slices.Equal(got, want) {
		t.Errorf("the new sale's cart says %v, want %v", got, want)
	}
}

// A sale's edit line says its limit once: the grey label gives way to the red
// reason when the quantity is over it, and stays otherwise.
func TestCartHidesTheLimitLabelWhileTheLineSaysItIsOver(t *testing.T) {
	t.Parallel()
	line := func(quantity string, isUpTo bool) map[string]any {
		l := typedLine(quantity, "2.00", 2, "USD", true, true)
		l["stockQuantity"], l["unit"], l["isUpTo"] = big(2), "pcs", isUpTo
		return l
	}
	cases := []struct {
		name     string
		quantity string
		isUpTo   bool
		hides    bool
	}{
		{"over its limit", "3", true, true},
		{"at its limit", "2", true, false},
		{"over the stock of a new sale", "3", false, false},
	}
	for _, c := range cases {
		var broken []cartFailure
		if err := json.Unmarshal(runCart(t, []cartJob{{"checkLine", []any{"sale", line(c.quantity, c.isUpTo)}}})[0], &broken); err != nil {
			t.Fatal(err)
		}
		var hides bool
		if err := json.Unmarshal(runCart(t, []cartJob{{"saysLimit", []any{broken, c.isUpTo}}})[0], &hides); err != nil {
			t.Fatal(err)
		}
		if hides != c.hides {
			t.Errorf("%s: the limit label is hidden %v, want %v", c.name, hides, c.hides)
		}
	}
}

// A form with several bad lines and fields gives every reason of every one,
// and a good form gives none.
func TestCartChecksAWholeForm(t *testing.T) {
	t.Parallel()
	good := checkForm(t, "sale", map[string]string{"client": "Ann", "reference": "A-1", "note": "hello"},
		[]map[string]any{formLine("1", "2", "1.50", 5, "pcs"), formLine("2", "1", "0.01", 1, "")})
	if !good.IsOk || len(good.Cart)+len(good.Header) != 0 || len(good.Lines) != 2 || len(good.Lines[0])+len(good.Lines[1]) != 0 {
		t.Errorf("a good sale has failures: %+v", good)
	}

	tooLong := func(n int) string { return strings.Repeat("a", n) }
	bad := checkForm(t, "sale", map[string]string{"client": tooLong(201), "reference": tooLong(101), "note": tooLong(501)}, []map[string]any{
		formLine("1", "0", "x", 9, "pcs"),
		formLine("1", "9", "0", 2, "kg"),
		formLine("2", "x", "1.005", 9, ""),
		formLine("3", "1", "1", 9, ""),
	})
	if bad.IsOk || !bad.IsStale {
		t.Errorf("a bad sale: ok %v, stale %v", bad.IsOk, bad.IsStale)
	}
	if want := []string{sentence("a client is at most 200 characters"), sentence("a reference is at most 100 characters"), sentence("a note is at most 500 characters")}; !slices.Equal(failureReasons(bad.Header), want) {
		t.Errorf("the header says %v, want %v", failureReasons(bad.Header), want)
	}
	usd := currency.Currency{Code: "USD", Exponent: 2}
	_, unreadable := usd.Parse("x")
	_, tooFine := usd.Parse("1.005")
	wantLines := [][]string{
		{sentence("a quantity is 1 to 1000000000"), sentence(unreadable.Error())},
		{sentence("an item appears once in a sale"), sentence("a unit price is at least " + usd.Format(1)), "Only 2 kg in stock."},
		{purchaseQuantityUnread, sentence(tooFine.Error())},
		{},
	}
	if len(bad.Lines) != len(wantLines) {
		t.Fatalf("the form has %d lines, want %d", len(bad.Lines), len(wantLines))
	}
	for i, want := range wantLines {
		if got := failureReasons(bad.Lines[i]); !slices.Equal(got, want) {
			t.Errorf("line %d says %v, want %v", i+1, got, want)
		}
	}

	empty := checkForm(t, "purchase", map[string]string{}, []map[string]any{})
	if want := []string{"A purchase has 1 to 200 lines."}; empty.IsOk || !slices.Equal(failureReasons(empty.Cart), want) {
		t.Errorf("an empty purchase = %+v, want blocked with %v", empty, want)
	}

	many := make([]map[string]any, 201)
	for i := range many {
		many[i] = formLine(strconv.Itoa(i+1), "1", "1.00", 1, "")
	}
	if got := checkForm(t, "sale", map[string]string{}, many); got.IsOk || !slices.Equal(failureReasons(got.Cart), []string{"A sale has 1 to 200 lines."}) {
		t.Errorf("a sale of 201 lines = %+v, want blocked with the line count", got.Cart)
	}
}

func shownOrNone(s *string) string {
	if s == nil {
		return "none"
	}
	return *s
}

// cartHooks are the names cart.js finds its way by in the page. Each must be
// both in the script and in the page the server draws.
var cartHooks = []string{
	"data-purchase-form", "data-lookup-url", "data-currency-code", "data-currency-symbol", "data-currency-exponent",
	"cart-search", "cart-results", "cart-scan", "cart-error", "cart-lines", "cart-empty", "cart-total", "cart-count", "cart-line-template",
	"scan-dialog", "scan-view", "data-zxing-src",
	"data-cart-line", "data-line-sku", "data-line-name", "data-line-average", "data-line-cost", "data-line-reason", "data-remove-line",
	"data-item-id", "data-stock-quantity", "data-stock-value", "data-archived",
	"line_item[]", "line_quantity[]", "line_cost[]",
}

// The page the cart script works in, drawn with a refused line so every hook
// the server draws is there.
func cartPageBody(t *testing.T) string {
	t.Helper()
	return renderPage(t, purchaseFormPage{
		viewer: viewer{Username: "root", IsRoot: true},
		prices: prices{setting: &catalog.CurrencySetting{Currency: currency.Currency{Code: "USD", Exponent: 2}, Symbol: "$"}},
		Lines:  []cartLine{{ItemText: "4", Quantity: "3", Cost: "1.00", SKU: "LMP", Name: "Desk lamp", OnHand: 2, Value: 300, IsKnown: true, IsArchived: true, Reason: []messagePart{{Text: "This item is archived."}}}},
		Key:    "0123456789abcdef0123456789abcdef",
	}).Body.String()
}

func TestTheCartScriptFindsItsWayInThePage(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "cart.js"))
	body := cartPageBody(t)
	for _, hook := range cartHooks {
		if !strings.Contains(js, hook) {
			t.Errorf("cart.js never names %s", hook)
		}
		if !strings.Contains(body, hook) {
			t.Errorf("the page has no %s", hook)
		}
	}
	if !strings.Contains(body, `data-zxing-src="`+mustURL(t, "zxing.min.js")+`"`) {
		t.Error("the scan dialog does not name the hashed URL of zxing.min.js")
	}
	if !strings.Contains(body, `command="close" commandfor="scan-dialog"`) {
		t.Error("the scan dialog has no Close button with an invoker command")
	}
}

func mustURL(t *testing.T, name string) string {
	t.Helper()
	url, err := siteStatic.url(name)
	if err != nil {
		t.Fatal(err)
	}
	return url
}

// Item names, SKUs and scanned codes are hostile text, so the script only puts
// text into the page and builds its markup from the page's own template. It
// talks only to the page's lookup address, and only the camera it asks for is
// kept on, and stopped when the dialog closes.
func TestTheCartScriptIsCarefulWithText(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "cart.js"))
	for _, want := range []string{
		"textContent", `setAttribute("class"`, "encodeURIComponent", "response.redirected", "response.status === 401",
		`Accept: "application/json"`, "getTracks", "t.stop()", `dialog.addEventListener("close", stopScan)`,
		"BarcodeDetector", "window.ZXing", `getAttribute("data-zxing-src")`, "isSecureContext", "e.preventDefault(); // Enter adds the item",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("cart.js is missing %s", want)
		}
	}
	for _, banned := range []string{
		"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "className", ".style", "eval(", "new Function", "XMLHttpRequest",
		"createObjectURL", "localStorage", "sessionStorage", "sendBeacon", "http://", "https://",
	} {
		if strings.Contains(js, banned) {
			t.Errorf("cart.js uses %s", banned)
		}
	}
}

// The stylesheet is built from the templates, so a class that only the script
// uses may be missing from it. Every class the script gives an element must be
// in it.
func TestEveryClassTheCartScriptUsesIsInTheStylesheet(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "cart.js"))
	css := string(embeddedFile(t, "app.css"))
	classes := map[string]bool{}
	add := func(list string) {
		for c := range strings.FieldsSeq(list) {
			classes[c] = true
		}
	}
	for _, m := range regexp.MustCompile(`el\("[a-z]+", "([^"]+)"`).FindAllStringSubmatch(js, -1) {
		add(m[1])
	}
	for _, m := range regexp.MustCompile(`classList\.(?:add|remove|toggle)\("([^"]+)"`).FindAllStringSubmatch(js, -1) {
		add(m[1])
	}
	for _, m := range regexp.MustCompile(`(?:cls \+?= |var cls = )"([^"]+)"`).FindAllStringSubmatch(js, -1) {
		add(m[1])
	}
	add("text-error text-success textarea-error")
	if len(classes) < 15 {
		t.Fatalf("found only %d classes in cart.js: %v", len(classes), classes)
	}
	for c := range classes {
		escaped := strings.NewReplacer("/", `\/`, ":", `\:`).Replace(c)
		if !regexp.MustCompile(`\.` + regexp.QuoteMeta(escaped) + `(?:[^a-zA-Z0-9_-]|$)`).MatchString(css) {
			t.Errorf("app.css has no .%s, which cart.js gives an element", c)
		}
	}
}

// A result's name wraps, so a very long one never makes the list scroll
// sideways: the row and the name may shrink, the name breaks anywhere, and
// the SKU stays on one line.
func TestACartResultWrapsALongName(t *testing.T) {
	t.Parallel()
	js := string(embeddedFile(t, "cart.js"))
	classesOf := func(pattern string) []string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindStringSubmatch(js)
		if m == nil {
			t.Fatalf("cart.js has no %s", pattern)
		}
		return strings.Fields(m[1])
	}
	want := func(what string, got []string, classes ...string) {
		t.Helper()
		for _, c := range classes {
			if !slices.Contains(got, c) {
				t.Errorf("%s lacks %s, has %v", what, c, got)
			}
		}
	}
	want("the result row", classesOf(`var li = el\("li", "([^"]+)"`), "min-w-0", "flex-nowrap")
	want("the result's link", classesOf(`var a = el\("a", "([^"]+)"`), "flex", "w-full", "min-w-0")
	name := classesOf(`var left = el\("span", "([^"]+)"`)
	want("the item's name", name, "min-w-0", "whitespace-normal", "break-words", "wrap-anywhere")
	if slices.Contains(name, "truncate") {
		t.Error("the item's name is cut short instead of wrapped")
	}
	sku := classesOf(`el\("span", "([^"]+)", item\.sku\)`)
	want("the SKU", sku, "min-w-0", "wrap-anywhere")
	if slices.Contains(sku, "whitespace-nowrap") || slices.Contains(sku, "truncate") {
		t.Error("the SKU is kept on one line instead of wrapped")
	}
	want("the stock badge", classesOf(`el\("span", "(badge [^"]+)", item\.quantity`), "shrink-0")
	if !strings.Contains(cartPageBody(t), "overflow-x-hidden") {
		t.Error("the list of results is not kept from scrolling sideways")
	}
}

// stocktakeFormLine is a stocktake line as the page reads it from its row: the
// count typed in quantity, the expected number sent, the cost typed, and the
// stock the row was drawn with.
func stocktakeFormLine(item, counted, expected, cost string, stock int64) map[string]any {
	return map[string]any{
		"item": item, "quantity": counted, "expected": expected, "money": cost, "stockQuantity": big(stock), "stockValue": big(0), "unit": "",
	}
}

// A stocktake is checked as the server checks one: its note is required, a
// count is a whole number from 0, an expected number must be the stock the line
// was added with, an item appears once, and a cost is required for units found
// of an item that holds none and is never read where the change is zero or
// less.
func TestCartChecksAStocktakeAsTheServerDoes(t *testing.T) {
	t.Parallel()
	note := map[string]string{"note": "Shelf count"}
	_, tooFine := currency.Currency{Code: "USD", Exponent: 2}.Parse("1.005")
	tests := []struct {
		name   string
		fields map[string]string
		lines  []map[string]any
		want   [][]string
		wantOk bool
	}{
		{
			name: "a good count", fields: note, wantOk: true,
			lines: []map[string]any{stocktakeFormLine("1", "0", "5", "", 5), stocktakeFormLine("2", "7", "5", "", 5)},
			want:  [][]string{{}, {}},
		},
		{
			name: "units found with a cost", fields: note, wantOk: true,
			lines: []map[string]any{stocktakeFormLine("1", "9", "5", "1.50", 5), stocktakeFormLine("2", "3", "0", "0", 0)},
			want:  [][]string{{}, {}},
		},
		{
			name: "no cost for units found of an item that holds none", fields: note,
			lines: []map[string]any{stocktakeFormLine("1", "3", "0", "", 0)},
			want:  [][]string{{"A cost is required."}},
		},
		{
			name: "a cost typed on a line that lost units is not read", fields: note, wantOk: true,
			lines: []map[string]any{stocktakeFormLine("1", "2", "5", "not money", 5)},
			want:  [][]string{{}},
		},
		{
			name: "a count that is not a whole number or out of range", fields: note,
			lines: []map[string]any{stocktakeFormLine("1", "two", "5", "", 5), stocktakeFormLine("2", "-1", "5", "", 5), stocktakeFormLine("3", "", "5", "", 5)},
			want: [][]string{
				{"A count is a whole number."}, {"A counted number is 0 to 1000000000."}, {"A count is required."},
			},
		},
		{
			name: "an expected number that is not the stock of the line", fields: note,
			lines: []map[string]any{stocktakeFormLine("1", "5", "6", "", 5), stocktakeFormLine("2", "5", "five", "", 5)},
			want: [][]string{
				{"This line's expected count could not be read."}, {"This line's expected count could not be read."},
			},
		},
		{
			name: "an item twice", fields: note,
			lines: []map[string]any{stocktakeFormLine("1", "5", "5", "", 5), stocktakeFormLine("1", "4", "5", "", 5)},
			want:  [][]string{{}, {"An item appears once in a stocktake."}},
		},
		{
			name: "a cost that is not money", fields: note,
			lines: []map[string]any{stocktakeFormLine("1", "9", "5", "1.005", 5)},
			want:  [][]string{{sentence(tooFine.Error())}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkForm(t, "stocktake", tt.fields, tt.lines)
			if got.IsOk != tt.wantOk {
				t.Errorf("ok = %v, want %v: %+v", got.IsOk, tt.wantOk, got)
			}
			if len(got.Lines) != len(tt.want) {
				t.Fatalf("the form has %d lines, want %d", len(got.Lines), len(tt.want))
			}
			for i, want := range tt.want {
				if reasons := failureReasons(got.Lines[i]); !slices.Equal(reasons, want) && (len(reasons) != 0 || len(want) != 0) {
					t.Errorf("line %d says %v, want %v", i+1, reasons, want)
				}
			}
		})
	}
	t.Run("the note is required and has no lines to check without a cart", func(t *testing.T) {
		got := checkForm(t, "stocktake", map[string]string{"note": "  "}, []map[string]any{})
		if want := []string{"A note is required."}; !slices.Equal(failureReasons(got.Header), want) {
			t.Errorf("the header says %v, want %v", failureReasons(got.Header), want)
		}
		if want := []string{"A stocktake has 1 to 200 lines."}; !slices.Equal(failureReasons(got.Cart), want) {
			t.Errorf("the cart says %v, want %v", failureReasons(got.Cart), want)
		}
	})
}

// costKept is what a stocktake line's cost box holds and what the line
// remembers of it, as cart.js says.
type costKept struct {
	Value string `json:"value"`
	Kept  string `json:"kept"`
}

// A stocktake line's cost box is emptied, so that no cost is sent, while the
// change is zero or less, and the text it held is put back once the change is
// positive again, so typing a count through a negative change loses no cost.
func TestCartKeepsATypedCostWhileItsCountIsRetyped(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		isShown bool
		current string
		kept    string
		want    costKept
	}{
		{"a cost stays while units are found", true, "8.00", "", costKept{Value: "8.00"}},
		{"a cost is emptied and remembered when the change is not positive", false, "8.00", "", costKept{Kept: "8.00"}},
		{"nothing is sent while the box stays hidden", false, "", "8.00", costKept{Kept: "8.00"}},
		{"the remembered cost comes back with the box", true, "", "8.00", costKept{Value: "8.00"}},
		{"what is typed in the box wins over the remembered text", true, "9.50", "8.00", costKept{Value: "9.50"}},
		{"a line that never had a cost stays empty", true, "", "", costKept{}},
		{"a hidden line that never had a cost stays empty", false, "", "", costKept{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got costKept
			if err := json.Unmarshal(runCart(t, []cartJob{{Fn: "keepCost", Args: []any{tt.isShown, tt.current, tt.kept}}})[0], &got); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("keepCost(%v, %q, %q) = %+v, want %+v", tt.isShown, tt.current, tt.kept, got, tt.want)
			}
		})
	}
	t.Run("counted typed as 1 then 12 on a line with a cost loses nothing and posts it", func(t *testing.T) {
		box, kept := "8.00", ""
		var posted []string
		for _, isShown := range []bool{false, true} { // the change after "1", then after "12"
			var got costKept
			if err := json.Unmarshal(runCart(t, []cartJob{{Fn: "keepCost", Args: []any{isShown, box, kept}}})[0], &got); err != nil {
				t.Fatal(err)
			}
			box, kept = got.Value, got.Kept
			posted = append(posted, box)
		}
		if want := []string{"", "8.00"}; !slices.Equal(posted, want) {
			t.Errorf("line_cost[] posted after each keystroke = %q, want %q", posted, want)
		}
	})
}
