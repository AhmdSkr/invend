package api

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // so time zone names resolve on a system without the database

	"github.com/AhmdSkr/invend/internal/auth"
)

// chart reads the series of target without the points' times, which it checks
// are RFC 3339 UTC times.
func (s shop) chart(target, secret string) map[string]any {
	s.t.Helper()
	body := readJSON(s.t, s.get(target, secret))
	for _, key := range []string{"stock", "prices"} {
		points, ok := body[key].([]any)
		if !ok {
			s.t.Fatalf("%s = %v, want an array", key, body[key])
		}
		for _, raw := range points {
			point := raw.(map[string]any)
			if at, _ := point["at"].(string); !utcSecond.MatchString(at) {
				s.t.Errorf("at = %q, want an RFC 3339 UTC time", point["at"])
			}
			delete(point, "at")
		}
	}
	return body
}

// boughtAndSold is a shop that bought 3 of A at 10.00 and sold 2 at 15.00, a
// moment apart so that each has its own point.
func boughtAndSold(t *testing.T) shop {
	t.Helper()
	s := newShop(t)
	s.buy(s.a, 3, "10.00")
	time.Sleep(5 * time.Millisecond)
	s.sell(s.a, 2, "15.00")
	return s
}

func TestGetItemSeriesShowsEachChange(t *testing.T) {
	t.Parallel()
	s := boughtAndSold(t)

	want := map[string]any{
		"group": "each",
		"stock": []any{
			map[string]any{"quantity": 3.0, "value": "30.00"},
			map[string]any{"quantity": 1.0, "value": "10.00"},
		},
		"prices": []any{
			map[string]any{"sale_price": nil, "purchase_cost": "10.00", "average_cost": "10.00"},
			map[string]any{"sale_price": "15.00", "purchase_cost": nil, "average_cost": "10.00"},
		},
	}
	for _, query := range []string{"", "?range=90d&group=each&view=corrected&tz=UTC", "?range=all&view=recorded"} {
		if body := s.chart(itemPath(s.a.ID)+"/series"+query, s.secret); !reflect.DeepEqual(body, want) {
			t.Errorf("series%s = %v, want %v", query, body, want)
		}
	}
}

func TestGetItemSeriesGroupedByAPeriodCountsItsChanges(t *testing.T) {
	t.Parallel()
	s := boughtAndSold(t)

	want := map[string]any{
		"group": "year",
		"stock": []any{
			map[string]any{"quantity": 1.0, "value": "10.00", "changes": 2.0, "unfinished": true},
		},
		"prices": []any{
			map[string]any{"sale_price": "15.00", "purchase_cost": "10.00", "average_cost": "10.00"},
		},
	}
	if body := s.chart(itemPath(s.a.ID)+"/series?group=year", s.secret); !reflect.DeepEqual(body, want) {
		t.Errorf("series = %v, want %v", body, want)
	}
}

func TestGetItemSeriesStartsItsDaysInTheTimeZone(t *testing.T) {
	t.Parallel()
	s := boughtAndSold(t)

	body := readJSON(t, s.get(itemPath(s.a.ID)+"/series?group=day&tz=Asia/Tokyo", s.secret))
	for _, key := range []string{"stock", "prices"} {
		points := body[key].([]any)
		at, _ := points[0].(map[string]any)["at"].(string)
		if !strings.HasSuffix(at, "T15:00:00Z") {
			t.Errorf("%s at = %q, want midnight in Tokyo", key, at)
		}
	}
}

func TestGetItemTotalsAddsUpTheItemsLife(t *testing.T) {
	t.Parallel()
	s := newWasteShop(t)
	s.buy(s.a, 10, "5.00")
	sold := s.sell(s.a, 4, "4.00")
	s.refundUnits(sold, 1)
	s.waste(s.a, 2, "dropped")
	stocktakes := stocktakeShop{shop: s.shop, stocktakes: s.stocktakes}
	stocktakes.stocktake(s.a, 5, 4, "", "short")

	amount := func(units float64, money string) map[string]any {
		return map[string]any{"units": units, "money": money}
	}
	want := map[string]any{
		"bought":             amount(10, "50.00"),
		"returned":           amount(0, "0.00"),
		"sold":               amount(4, "16.00"),
		"refunded":           amount(1, "4.00"),
		"cost_of_goods_sold": "15.00",
		"wasted":             amount(2, "10.00"),
		"stocktake":          amount(-1, "-5.00"),
		"gross_profit":       "-3.00",
	}
	if body := readJSON(t, s.get(itemPath(s.a.ID)+"/totals", s.secret)); !reflect.DeepEqual(body, want) {
		t.Errorf("totals = %v, want %v", body, want)
	}
}

func TestItemSeriesAndTotalsAreReadByAReadTokenAndForArchivedItems(t *testing.T) {
	t.Parallel()
	s := boughtAndSold(t)
	secret, _ := s.token(s.root(), auth.ScopeRead)
	if _, err := s.items.Archive(t.Context(), s.actor(), s.a.ID); err != nil {
		t.Fatal(err)
	}

	if body := s.chart(itemPath(s.a.ID)+"/series", secret); len(body["stock"].([]any)) != 2 {
		t.Errorf("series = %v, want its two stock points", body)
	}
	if body := readJSON(t, s.get(itemPath(s.a.ID)+"/totals", secret)); body["gross_profit"] != "10.00" {
		t.Errorf("totals = %v, want a gross profit of 10.00", body)
	}
}

func TestItemSeriesAndTotalsOfAnItemWithNothingAreEmpty(t *testing.T) {
	t.Parallel()
	s := newShop(t)

	for _, group := range []string{"each", "month"} {
		want := map[string]any{"group": group, "stock": []any{}, "prices": []any{}}
		if body := s.chart(itemPath(s.b.ID)+"/series?group="+group, s.secret); !reflect.DeepEqual(body, want) {
			t.Errorf("series = %v, want %v", body, want)
		}
	}
	body := readJSON(t, s.get(itemPath(s.b.ID)+"/totals", s.secret))
	if len(body) != 8 || body["gross_profit"] != "0.00" {
		t.Errorf("totals = %v, want eight fields of zero", body)
	}
}

func TestItemSeriesAndTotalsAnswer404ForAnUnknownItem(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	for _, target := range []string{
		"/api/v1/items/99/series",
		"/api/v1/items/0/series",
		"/api/v1/items/x/series",
		"/api/v1/items/99/totals",
		"/api/v1/items/01/totals",
	} {
		readProblem(t, s.get(target, s.secret), http.StatusNotFound)
	}
}

func TestGetItemSeriesRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	s := newShop(t)

	for _, query := range []string{
		"range=2d",
		"range=",
		"range=7d&range=30d",
		"group=hour",
		"group=",
		"group=day&group=day",
		"view=bogus",
		"view=",
		"tz=Mars/Olympus",
		"tz=",
		"tz=Local",
		"tz=UTC&tz=UTC",
		"tz=%zz",
	} {
		t.Run(query, func(t *testing.T) {
			readProblem(t, s.get(itemPath(s.a.ID)+"/series?"+query, s.secret), http.StatusBadRequest)
		})
	}
}
