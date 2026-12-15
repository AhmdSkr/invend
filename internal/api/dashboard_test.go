package api

import (
	"net/http"
	"reflect"
	"testing"
	"time"
	_ "time/tzdata" // so time zone names resolve on a system without the database

	"github.com/AhmdSkr/invend/internal/auth"
	"github.com/AhmdSkr/invend/internal/catalog"
)

const dashboardPath = "/api/v1/dashboard"

// figures is a period's figures as the dashboard shows them.
func figures(sales float64, netSales, grossProfit, netPurchases, stockLost string) map[string]any {
	return map[string]any{
		"sales":         sales,
		"net_sales":     netSales,
		"gross_profit":  grossProfit,
		"net_purchases": netPurchases,
		"stock_lost":    stockLost,
	}
}

// dayOf is the net sales and gross profit of the day of body starting at at.
func dayOf(t *testing.T, body map[string]any, at time.Time) [2]any {
	t.Helper()
	days, _ := body["days"].([]any)
	for _, raw := range days {
		day := raw.(map[string]any)
		if day["at"] == at.UTC().Format(time.RFC3339) {
			if len(day) != 3 {
				t.Errorf("day = %v, want at, net_sales and gross_profit", day)
			}
			return [2]any{day["net_sales"], day["gross_profit"]}
		}
	}
	t.Fatalf("days = %v, want one at %v", days, at)
	return [2]any{}
}

func TestGetDashboardAddsUpWhatWasBoughtAndSold(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	price := "8.00"
	item := s.item(catalog.NewItem{SKU: "C-3", Name: "Cherry", SellingPrice: &price})
	s.buy(item, 10, "5.00")
	sale := s.sell(item, 6, price)

	// Read as of the day of the sale, unless midnight passed since.
	body := readJSON(t, s.get(dashboardPath, s.secret))
	want := figures(1, "48.00", "18.00", "50.00", "0.00")
	for _, key := range []string{"last_7_days", "last_30_days"} {
		if !reflect.DeepEqual(body[key], want) {
			t.Errorf("%s = %v, want %v", key, body[key], want)
		}
	}
	day := sale.CreatedAt.UTC().Truncate(24 * time.Hour)
	if time.Now().UTC().Truncate(24*time.Hour).Equal(day) && !reflect.DeepEqual(body["today"], want) {
		t.Errorf("today = %v, want %v", body["today"], want)
	}
	if body["stock_value"] != "20.00" {
		t.Errorf("stock_value = %v, want 20.00", body["stock_value"])
	}
	if got := dayOf(t, body, day); got != [2]any{"48.00", "18.00"} {
		t.Errorf("day of the sale = %v, want 48.00 and 18.00", got)
	}
	if len(body) != 5 {
		t.Errorf("body = %v, want five fields", body)
	}
}

func TestGetDashboardCountsDaysInTheTimeZone(t *testing.T) {
	t.Parallel()
	s := newShop(t)
	s.buy(s.a, 1, "5.00")
	sale := s.sell(s.a, 1, "8.00")
	// 20:00 UTC is 05:00 the next day in Tokyo.
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -3)
	if _, err := s.db.ExecContext(t.Context(), "UPDATE sales SET created_at = ?, version = version + 1 WHERE id = ?",
		day.Add(20*time.Hour).UnixMilli(), sale.ID); err != nil {
		t.Fatal(err)
	}

	utc := readJSON(t, s.get(dashboardPath, s.secret))
	if got := dayOf(t, utc, day); got != [2]any{"8.00", "3.00"} {
		t.Errorf("UTC day = %v, want the sale", got)
	}
	tokyo := readJSON(t, s.get(dashboardPath+"?tz=Asia/Tokyo", s.secret))
	// Midnight in Tokyo is 15:00 UTC the day before.
	if got := dayOf(t, tokyo, day.Add(-9*time.Hour)); got != [2]any{"0.00", "0.00"} {
		t.Errorf("Tokyo day of the UTC date = %v, want nothing", got)
	}
	if got := dayOf(t, tokyo, day.Add(15*time.Hour)); got != [2]any{"8.00", "3.00"} {
		t.Errorf("next Tokyo day = %v, want the sale", got)
	}
}

func TestGetDashboardOfAnEmptyShopIsZero(t *testing.T) {
	t.Parallel()
	for _, code := range []string{"", "USD"} {
		f := newFixture(t)
		zero := "0"
		if code != "" {
			f.setCurrency(code)
			zero = "0.00"
		}
		secret, _ := f.token(f.root(), auth.ScopeRead)

		body := readJSON(t, f.get(dashboardPath, secret))
		want := figures(0, zero, zero, zero, zero)
		for _, key := range []string{"today", "last_7_days", "last_30_days"} {
			if !reflect.DeepEqual(body[key], want) {
				t.Errorf("%s = %v, want %v", key, body[key], want)
			}
		}
		if body["stock_value"] != zero {
			t.Errorf("stock_value = %v, want %v", body["stock_value"], zero)
		}
		days, _ := body["days"].([]any)
		if len(days) != 30 {
			t.Fatalf("days = %v, want 30", days)
		}
		for _, raw := range days {
			day := raw.(map[string]any)
			at, _ := day["at"].(string)
			if !utcSecond.MatchString(at) || day["net_sales"] != zero || day["gross_profit"] != zero {
				t.Errorf("day = %v, want a time and zeros", day)
			}
		}
	}
}

func TestGetDashboardRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	s := newShop(t)

	for _, query := range []string{"tz=Mars/Olympus", "tz=", "tz=Local", "tz=UTC&tz=UTC", "tz=%zz"} {
		t.Run(query, func(t *testing.T) {
			readProblem(t, s.get(dashboardPath+"?"+query, s.secret), http.StatusBadRequest)
		})
	}
}

func TestGetDashboardNeedsAToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	readProblem(t, f.get(dashboardPath, ""), http.StatusUnauthorized)
}
