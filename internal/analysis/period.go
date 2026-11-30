// Package analysis holds the pure, side-effect-free calculations over ledger
// data: periods, summaries, comparisons and the like.
package analysis

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Europe/London must resolve in minimal containers

	"github.com/mattoddie/starling-mcp/internal/config"
)

var london = func() *time.Location {
	loc, err := time.LoadLocation("Europe/London")
	if err != nil {
		panic("analysis: Europe/London unavailable: " + err.Error())
	}
	return loc
}()

// Period is a half-open range [From, To) in Europe/London.
type Period struct {
	Label    string
	From, To time.Time
}

func day(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, london)
}

// TaxYear returns the UK tax year (6 April to 6 April) containing t.
func TaxYear(t time.Time) Period {
	t = t.In(london)
	y := t.Year()
	if t.Before(day(y, time.April, 6)) {
		y--
	}
	return taxYearStarting(y)
}

func taxYearStarting(y int) Period {
	return Period{
		Label: fmt.Sprintf("%d-%02d tax year", y, (y+1)%100),
		From:  day(y, time.April, 6),
		To:    day(y+1, time.April, 6),
	}
}

func month(y int, m time.Month) Period {
	return Period{Label: day(y, m, 1).Format("January 2006"), From: day(y, m, 1), To: day(y, m+1, 1)}
}

func calendarYear(y int) Period {
	return Period{Label: strconv.Itoa(y), From: day(y, 1, 1), To: day(y+1, 1, 1)}
}

// accountingYear returns the accounting year containing t, where yearEnd is
// the last day of the year; the year runs from the day after it.
func accountingYear(t time.Time, yearEnd config.MonthDay) Period {
	t = day(t.In(london).Year(), t.In(london).Month(), t.In(london).Day())
	last := func(y int) time.Time { // last day of the accounting year ending in year y
		d := yearEnd.Day
		if yearEnd.Month == time.February && d == 29 && !isLeap(y) {
			d = 28
		}
		return day(y, yearEnd.Month, d)
	}
	y := t.Year()
	if t.After(last(y)) {
		y++
	}
	return rangeOf(last(y-1).AddDate(0, 0, 1), last(y).AddDate(0, 0, 1))
}

func isLeap(y int) bool { return y%4 == 0 && (y%100 != 0 || y%400 == 0) }

// rangeOf builds a period with an inferred label.
func rangeOf(from, to time.Time) Period {
	return Period{Label: labelFor(from, to), From: from, To: to}
}

// labelFor names a range: a calendar month, a calendar year or a tax year by
// name, anything else as a date range with an inclusive end day.
func labelFor(from, to time.Time) string {
	switch {
	case from.Day() == 1 && to.Equal(day(from.Year(), from.Month()+1, 1)):
		return from.Format("January 2006")
	case from.Month() == time.January && from.Day() == 1 && to.Equal(day(from.Year()+1, 1, 1)):
		return strconv.Itoa(from.Year())
	case from.Month() == time.April && from.Day() == 6 && to.Equal(day(from.Year()+1, time.April, 6)):
		return taxYearStarting(from.Year()).Label
	}
	last := to.AddDate(0, 0, -1)
	switch {
	case from.Year() == last.Year() && from.Month() == last.Month():
		if from.Day() == last.Day() {
			return from.Format("2 Jan 2006")
		}
		return fmt.Sprintf("%d–%s", from.Day(), last.Format("2 Jan 2006"))
	case from.Year() == last.Year():
		return from.Format("2 Jan") + "–" + last.Format("2 Jan 2006")
	}
	return from.Format("2 Jan 2006") + "–" + last.Format("2 Jan 2006")
}

// wholeMonths reports how many calendar months [from, to) spans when both
// bounds fall on the first of a month, else 0.
func wholeMonths(from, to time.Time) int {
	if from.Day() != 1 || to.Day() != 1 || !from.Before(to) {
		return 0
	}
	return (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
}

// Previous returns the period of the same length immediately before p. It is
// calendar-aware: the previous of a calendar month is the previous calendar
// month, of a whole year (calendar, tax or accounting) the previous year, and
// of any other range the same number of days immediately before it. A
// month-aligned last-N-days range cannot be told from a calendar month, so it
// is treated as one.
func Previous(p Period) Period {
	from, to := p.From.In(london), p.To.In(london)
	if to.Equal(from.AddDate(1, 0, 0)) {
		return rangeOf(yearBack(from), from)
	}
	if n := wholeMonths(from, to); n > 0 {
		return rangeOf(day(from.Year(), from.Month()-time.Month(n), 1), from)
	}
	days := calendarDays(from, to)
	return Period{Label: fmt.Sprintf("previous %d days", days), From: from.AddDate(0, 0, -days), To: from}
}

// SameLastYear returns p shifted back one calendar year.
func SameLastYear(p Period) Period {
	from, to := yearBack(p.From.In(london)), yearBack(p.To.In(london))
	if !to.After(from) {
		to = from.AddDate(0, 0, 1)
	}
	return rangeOf(from, to)
}

// yearBack moves t back one calendar year, clamping 29 Feb to 28 Feb.
func yearBack(t time.Time) time.Time {
	if t.Month() == time.February && t.Day() == 29 {
		return time.Date(t.Year()-1, time.February, 28, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), london)
	}
	return t.AddDate(-1, 0, 0)
}

// calendarDays counts whole UK days in [from, to), unaffected by DST.
func calendarDays(from, to time.Time) int {
	a := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, time.UTC)
	b := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, time.UTC)
	return int(b.Sub(a).Hours() / 24)
}

// ParsePeriod parses a period expression relative to now. yearEnd is the last
// day of the company's accounting year (STARLING_YEAR_END); it may be zero.
//
// Accepted: YYYY-MM-DD..YYYY-MM-DD (inclusive end day), YYYY-MM, YYYY,
// YYYY-YY (tax year), this-month, last-month, last-30-days, last-90-days
// (ending today, inclusive), this-year, last-year (calendar), tax-year,
// last-tax-year, accounting-year, last-accounting-year. A value such as
// "2010-11" is read as a month, not a tax year.
func ParsePeriod(s string, now time.Time, yearEnd config.MonthDay) (Period, error) {
	now = now.In(london)
	s = strings.ToLower(strings.TrimSpace(s))
	today := day(now.Year(), now.Month(), now.Day())

	switch s {
	case "this-month":
		return month(now.Year(), now.Month()), nil
	case "last-month":
		return month(now.Year(), now.Month()-1), nil
	case "last-30-days", "last-90-days":
		n := 30
		if s == "last-90-days" {
			n = 90
		}
		return Period{
			Label: fmt.Sprintf("last %d days", n),
			From:  today.AddDate(0, 0, -(n - 1)),
			To:    today.AddDate(0, 0, 1),
		}, nil
	case "this-year":
		return calendarYear(now.Year()), nil
	case "last-year":
		return calendarYear(now.Year() - 1), nil
	case "tax-year":
		return TaxYear(now), nil
	case "last-tax-year":
		return Previous(TaxYear(now)), nil
	case "accounting-year", "last-accounting-year":
		if yearEnd.IsZero() {
			return Period{}, fmt.Errorf("%s needs STARLING_YEAR_END (the last day of the accounting year, as MM-DD) to be set", s)
		}
		p := accountingYear(now, yearEnd)
		if s == "last-accounting-year" {
			p = Previous(p)
		}
		return p, nil
	}

	if a, b, ok := strings.Cut(s, ".."); ok {
		from, err1 := time.ParseInLocation("2006-01-02", a, london)
		last, err2 := time.ParseInLocation("2006-01-02", b, london)
		if err1 != nil || err2 != nil {
			return Period{}, fmt.Errorf("invalid date range %q: want YYYY-MM-DD..YYYY-MM-DD", s)
		}
		if last.Before(from) {
			return Period{}, fmt.Errorf("invalid date range %q: end is before start", s)
		}
		return rangeOf(from, day(last.Year(), last.Month(), last.Day()+1)), nil
	}
	if t, err := time.ParseInLocation("2006-01", s, london); err == nil {
		return month(t.Year(), t.Month()), nil
	}
	if len(s) == 4 {
		if y, err := strconv.Atoi(s); err == nil {
			return calendarYear(y), nil
		}
	}
	if len(s) == 7 && s[4] == '-' {
		y, err1 := strconv.Atoi(s[:4])
		yy, err2 := strconv.Atoi(s[5:])
		if err1 == nil && err2 == nil && yy == (y+1)%100 {
			return taxYearStarting(y), nil
		}
		return Period{}, fmt.Errorf("invalid tax year %q: the second part must be the following year, as in 2025-26", s)
	}
	return Period{}, fmt.Errorf("unrecognised period %q: use YYYY-MM-DD..YYYY-MM-DD, YYYY-MM, YYYY, YYYY-YY, this-month, last-month, last-30-days, last-90-days, this-year, last-year, tax-year, last-tax-year, accounting-year or last-accounting-year", s)
}
