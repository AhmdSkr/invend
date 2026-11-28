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
	"testing"
	"time"

	"github.com/AhmdSkr/invend/internal/catalog"
	"github.com/AhmdSkr/invend/internal/costing"
	"github.com/AhmdSkr/invend/internal/currency"
)

// The cart's figures are worked out in the browser by cart.js, by the rules
// the server checks a purchase with. These tests run that script under node and
// hold its answers against the server's own code (the currency package, the
// costing rules and the form's reading of a quantity), so a rule changed on one
// side and not the other fails here.

// cartJob is one call of an exported function of cart.js.
type cartJob struct {
	Fn   string `json:"fn"`
	Args []any  `json:"args"`
}

// big is a whole number as the driver reads it, so it keeps all its digits.
func big(n int64) map[string]string { return map[string]string{"big": strconv.FormatInt(n, 10)} }

// runCart runs the jobs under node and returns each job's JSON answer. The
// test is skipped where node is not installed.
func runCart(t *testing.T, jobs []cartJob) []json.RawMessage {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on the PATH, so the cart script's figures are not checked against the server's")
	}
	driver, err := filepath.Abs(filepath.Join("testdata", "cart-check.js"))
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("static", "cart.js"))
	if err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(jobs)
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
	if err := json.Unmarshal(out, &answers); err != nil || len(answers) != len(jobs) {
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

func TestCartReadsACostAsTheServerDoes(t *testing.T) {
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
							jobs = append(jobs, cartJob{"fieldReasons", []any{q, cost, c.Exponent, c.Code, qt, ct}})
						}
					}
				}
			}
			for i, raw := range runCart(t, jobs) {
				var got said
				if err := json.Unmarshal(raw, &got); err != nil {
					t.Fatal(err)
				}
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
					t.Errorf("fieldReasons(%+v) = %+v, want %+v", tr, got, want)
				}
			}
		})
	}
}

// After Escape puts the list away, ArrowDown shows it again at once, with its
// first option selected, if it was searched for the text now in the box.
func TestCartReopensAPutAwayList(t *testing.T) {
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

// The cart writes a cost as the receipt does: the symbol, a no-break space and
// the grouped amount.
func TestCartWritesMoneyAsTheReceiptDoes(t *testing.T) {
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
	"cart-search", "cart-results", "cart-scan", "cart-lines", "cart-empty", "cart-total", "cart-line-template",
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
		Lines:  []cartLine{{ItemText: "4", Quantity: "3", Cost: "1.00", SKU: "LMP", Name: "Desk lamp", OnHand: 2, Value: 300, IsKnown: true, IsArchived: true, Reason: "This item is archived."}},
		Key:    "0123456789abcdef0123456789abcdef",
	}).Body.String()
}

func TestTheCartScriptFindsItsWayInThePage(t *testing.T) {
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
	add("text-error text-success")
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
