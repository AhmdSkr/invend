package ledger

import (
	"errors"
	"time"
)

// ReportPeriod is the days a report covers: From is the first instant of the
// first day and To the first instant after the last day, both in Location.
// Days, weeks and months are those of Location. Only documents dated in
// [From, To) count.
type ReportPeriod struct {
	Location *time.Location
	From     time.Time
	To       time.Time
}

// check refuses a period with no time zone or no day.
func (p ReportPeriod) check() error {
	if p.Location == nil {
		return errors.New("no time zone")
	}
	if !p.To.After(p.From) {
		return errors.New("the period has no day")
	}
	return nil
}

// calendarOf is the periods of group g over p, which holds the first and last
// of them.
func (p ReportPeriod) calendarOf(g Group) (c calendar, first, last time.Time) {
	c = calendar{group: g, loc: p.Location}
	return c, c.periodOf(p.From), c.periodOf(p.To.Add(-time.Millisecond))
}
