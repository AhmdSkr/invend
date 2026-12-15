package report

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AhmdSkr/invend/internal/ledger"
)

const (
	dayLayout = "2006-01-02"
	// MaxSearchLen is the longest search, in characters.
	MaxSearchLen = 200
	// maxYears is the longest period, in years.
	maxYears = 5
	// defaultDays is the length of the period when none is given.
	defaultDays = 30
)

// FieldError says which parameter is wrong and why, in words fit to show.
type FieldError struct{ Param, Detail string }

func (e FieldError) Error() string { return e.Param + ": " + e.Detail }

// Params are what a report is run with. From and To are the first and last day
// of the period, both included, each at 00:00 in Location; they are zero for a
// report with no period.
type Params struct {
	From, To time.Time
	Group    string
	Category string
	Search   string
	Location *time.Location
}

// midnight is the start of the given calendar day in loc.
func midnight(y int, m time.Month, d int, loc *time.Location) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// dayStart is the start of t's day in loc.
func dayStart(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return midnight(y, m, d, loc)
}

// addDays moves a day start by n calendar days.
func addDays(t time.Time, n int, loc *time.Location) time.Time {
	y, m, d := t.Date()
	return midnight(y, m, d+n, loc)
}

// ParseParams reads the parameters of a report from a query. now and loc say
// what today is. A group or category is read as given, spaces included. Unknown parameters are ignored, and so are the period's for a
// report without one. Every fault is returned, not only the first.
func ParseParams(def Def, q url.Values, now time.Time, loc *time.Location) (Params, []FieldError) {
	if loc == nil {
		loc = time.UTC
	}
	p := Params{Location: loc}
	var errs []FieldError

	if def.HasPeriod {
		today := dayStart(now, loc)
		from, to := parseDay(q.Get("from"), loc), parseDay(q.Get("to"), loc)
		if from.err != "" {
			errs = append(errs, FieldError{"from", from.err})
		}
		if to.err != "" {
			errs = append(errs, FieldError{"to", to.err})
		}
		if from.err == "" && to.err == "" {
			switch {
			case !from.set && !to.set:
				p.To = today
				p.From = addDays(today, 1-defaultDays, loc)
			case !from.set:
				p.To = to.t
				p.From = addDays(to.t, 1-defaultDays, loc)
			case !to.set:
				p.From, p.To = from.t, today
			default:
				p.From, p.To = from.t, to.t
			}
			switch {
			case p.From.After(p.To):
				errs = append(errs, FieldError{"from", "the first day is after the last day"})
			case addDays(p.To, 1, loc).After(midnight(p.From.Year()+maxYears, p.From.Month(), p.From.Day(), loc)):
				errs = append(errs, FieldError{"to", fmt.Sprintf("the period is longer than %d years", maxYears)})
			}
		}
	}

	if len(def.Groups) > 0 {
		g := q.Get("group")
		switch {
		case g == "":
			p.Group = def.DefaultGroup()
		case def.hasGroup(g):
			p.Group = g
		default:
			errs = append(errs, FieldError{"group", "the report cannot be grouped by " + g})
		}
	}
	if def.HasCategory {
		p.Category = q.Get("category")
	}
	if def.HasSearch {
		p.Search = strings.TrimSpace(q.Get("search"))
		if utf8.RuneCountInString(p.Search) > MaxSearchLen {
			errs = append(errs, FieldError{"search", fmt.Sprintf("the search is at most %d characters", MaxSearchLen)})
		}
	}
	if len(errs) > 0 {
		return Params{}, errs
	}
	return p, nil
}

type parsedDay struct {
	t   time.Time
	set bool
	err string
}

func parseDay(s string, loc *time.Location) parsedDay {
	s = strings.TrimSpace(s)
	if s == "" {
		return parsedDay{}
	}
	t, err := time.Parse(dayLayout, s)
	if err != nil {
		return parsedDay{err: "a day is written YYYY-MM-DD, like 2026-12-31"}
	}
	return parsedDay{t: midnight(t.Year(), t.Month(), t.Day(), loc), set: true}
}

// Period is the days of the parameters as the ledger reads them: from the
// start of the first day to the start of the day after the last, in Location.
func (p Params) Period() ledger.ReportPeriod {
	loc := p.Location
	if loc == nil {
		loc = time.UTC
	}
	return ledger.ReportPeriod{
		Location: loc,
		From:     dayStart(p.From, loc),
		To:       addDays(dayStart(p.To, loc), 1, loc),
	}
}

// Preset is a quick choice of period.
type Preset struct {
	Key, Label string
	From, To   time.Time
}

// Presets lists the quick periods, as days in loc, ending with today or the
// end of the month or year they name.
func Presets(now time.Time, loc *time.Location) []Preset {
	if loc == nil {
		loc = time.UTC
	}
	today := dayStart(now, loc)
	y, m, _ := today.Date()
	firstOfMonth := midnight(y, m, 1, loc)
	return []Preset{
		{"today", "Today", today, today},
		{"7-days", "Last 7 days", addDays(today, -6, loc), today},
		{"30-days", "Last 30 days", addDays(today, -29, loc), today},
		{"this-month", "This month", firstOfMonth, today},
		{"last-month", "Last month", midnight(y, m-1, 1, loc), addDays(firstOfMonth, -1, loc)},
		{"this-year", "This year", midnight(y, 1, 1, loc), today},
	}
}
