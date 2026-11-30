package analysis

import (
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
)

func d(y int, m time.Month, dd int) time.Time { return time.Date(y, m, dd, 0, 0, 0, 0, london) }

var now = time.Date(2026, 11, 30, 10, 0, 0, 0, london)

func TestParsePeriod(t *testing.T) {
	ye := config.MonthDay{Month: 3, Day: 31}
	tests := []struct {
		in       string
		label    string
		from, to time.Time
	}{
		{"2026-11-01..2026-11-30", "November 2026", d(2026, 11, 1), d(2026, 12, 1)},
		{"2026-11-01..2026-11-29", "1–29 Nov 2026", d(2026, 11, 1), d(2026, 11, 30)},
		{"2026-10-20..2026-11-05", "20 Oct–5 Nov 2026", d(2026, 10, 20), d(2026, 11, 6)},
		{"2025-12-20..2026-01-05", "20 Dec 2025–5 Jan 2026", d(2025, 12, 20), d(2026, 1, 6)},
		{"2026-11", "November 2026", d(2026, 11, 1), d(2026, 12, 1)},
		{"2026", "2026", d(2026, 1, 1), d(2027, 1, 1)},
		{"this-month", "November 2026", d(2026, 11, 1), d(2026, 12, 1)},
		{"last-month", "October 2026", d(2026, 10, 1), d(2026, 11, 1)},
		{"last-30-days", "last 30 days", d(2026, 11, 1), d(2026, 12, 1)},
		{"last-90-days", "last 90 days", d(2026, 9, 2), d(2026, 12, 1)},
		{"this-year", "2026", d(2026, 1, 1), d(2027, 1, 1)},
		{"last-year", "2025", d(2025, 1, 1), d(2026, 1, 1)},
		{"tax-year", "2026-27 tax year", d(2026, 4, 6), d(2027, 4, 6)},
		{"last-tax-year", "2025-26 tax year", d(2025, 4, 6), d(2026, 4, 6)},
		{"2025-26", "2025-26 tax year", d(2025, 4, 6), d(2026, 4, 6)},
		{"2099-00", "2099-00 tax year", d(2099, 4, 6), d(2100, 4, 6)},
		{"accounting-year", "1 Apr 2026–31 Mar 2027", d(2026, 4, 1), d(2027, 4, 1)},
		{"last-accounting-year", "1 Apr 2025–31 Mar 2026", d(2025, 4, 1), d(2026, 4, 1)},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, err := ParsePeriod(tc.in, now, ye)
			if err != nil {
				t.Fatal(err)
			}
			if got.Label != tc.label || !got.From.Equal(tc.from) || !got.To.Equal(tc.to) {
				t.Errorf("got %q [%v, %v), want %q [%v, %v)", got.Label, got.From, got.To, tc.label, tc.from, tc.to)
			}
		})
	}
}

func TestAccountingYearBoundary(t *testing.T) {
	ye := config.MonthDay{Month: 3, Day: 31}
	// Before the year end falls in the year that began the previous April.
	got, err := ParsePeriod("accounting-year", d(2026, 3, 31), ye)
	if err != nil || !got.From.Equal(d(2025, 4, 1)) || !got.To.Equal(d(2026, 4, 1)) {
		t.Errorf("31 Mar: %+v %v", got, err)
	}
	got, _ = ParsePeriod("accounting-year", d(2026, 4, 1), ye)
	if !got.From.Equal(d(2026, 4, 1)) {
		t.Errorf("1 Apr: %+v", got)
	}
}

func TestParsePeriodErrors(t *testing.T) {
	for _, in := range []string{"", "yesterday", "2026-13", "2025-27", "2026-11-30..2026-11-01", "2026-11-01..x"} {
		if _, err := ParsePeriod(in, now, config.MonthDay{}); err == nil {
			t.Errorf("%q: want error", in)
		}
	}
	for _, in := range []string{"accounting-year", "last-accounting-year"} {
		_, err := ParsePeriod(in, now, config.MonthDay{})
		if err == nil || !strings.Contains(err.Error(), "STARLING_YEAR_END") {
			t.Errorf("%s: want error naming STARLING_YEAR_END, got %v", in, err)
		}
	}
}

func TestDSTBounds(t *testing.T) {
	p, err := ParsePeriod("2026-03", now, config.MonthDay{})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.From.UTC().Format(time.RFC3339); got != "2026-03-01T00:00:00Z" {
		t.Errorf("From = %s, want 00:00 GMT", got)
	}
	if got := p.To.UTC().Format(time.RFC3339); got != "2026-03-31T23:00:00Z" {
		t.Errorf("To = %s, want 00:00 BST (23:00Z)", got)
	}
}

func TestTaxYear(t *testing.T) {
	if p := TaxYear(d(2026, 4, 5)); p.Label != "2025-26 tax year" || !p.From.Equal(d(2025, 4, 6)) || !p.To.Equal(d(2026, 4, 6)) {
		t.Errorf("5 Apr: %+v", p)
	}
	if p := TaxYear(d(2026, 4, 6)); p.Label != "2026-27 tax year" {
		t.Errorf("6 Apr: %+v", p)
	}
	// 23:30 UTC on 5 Apr 2026 is already 00:30 BST on 6 Apr.
	if p := TaxYear(time.Date(2026, 4, 5, 23, 30, 0, 0, time.UTC)); p.Label != "2026-27 tax year" {
		t.Errorf("late 5 Apr UTC: %+v", p)
	}
}

func TestPrevious(t *testing.T) {
	tests := []struct {
		name     string
		in       Period
		label    string
		from, to time.Time
	}{
		{"month", month(2026, 3), "February 2026", d(2026, 2, 1), d(2026, 3, 1)},
		{"month across year", month(2026, 1), "December 2025", d(2025, 12, 1), d(2026, 1, 1)},
		{"calendar year", calendarYear(2026), "2025", d(2025, 1, 1), d(2026, 1, 1)},
		{"tax year", taxYearStarting(2025), "2024-25 tax year", d(2024, 4, 6), d(2025, 4, 6)},
		{"accounting year", rangeOf(d(2026, 4, 1), d(2027, 4, 1)), "1 Apr 2025–31 Mar 2026", d(2025, 4, 1), d(2026, 4, 1)},
		{"quarter", rangeOf(d(2026, 10, 1), d(2027, 1, 1)), "1 Jul–30 Sep 2026", d(2026, 7, 1), d(2026, 10, 1)},
		{"30 days", Period{From: d(2026, 11, 1), To: d(2026, 12, 1)}, "October 2026", d(2026, 10, 1), d(2026, 11, 1)},
		{"arbitrary range across DST", Period{From: d(2026, 3, 25), To: d(2026, 4, 5)}, "previous 11 days", d(2026, 3, 14), d(2026, 3, 25)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Previous(tc.in)
			if got.Label != tc.label || !got.From.Equal(tc.from) || !got.To.Equal(tc.to) {
				t.Errorf("got %q [%v, %v), want %q [%v, %v)", got.Label, got.From, got.To, tc.label, tc.from, tc.to)
			}
		})
	}
}

func TestSameLastYear(t *testing.T) {
	got := SameLastYear(month(2026, 11))
	if got.Label != "November 2025" || !got.From.Equal(d(2025, 11, 1)) || !got.To.Equal(d(2025, 12, 1)) {
		t.Errorf("month: %+v", got)
	}
	got = SameLastYear(taxYearStarting(2025))
	if got.Label != "2024-25 tax year" || !got.To.Equal(d(2025, 4, 6)) {
		t.Errorf("tax year: %+v", got)
	}
}

func TestAccountingYearYearEnds(t *testing.T) {
	cases := []struct {
		name     string
		ye       config.MonthDay
		now      time.Time
		kw       string
		from, to time.Time
	}{
		{"12-31 current", config.MonthDay{Month: 12, Day: 31}, now, "accounting-year", d(2026, 1, 1), d(2027, 1, 1)},
		{"12-31 last", config.MonthDay{Month: 12, Day: 31}, now, "last-accounting-year", d(2025, 1, 1), d(2026, 1, 1)},
		{"12-31 on year end", config.MonthDay{Month: 12, Day: 31}, d(2026, 12, 31), "accounting-year", d(2026, 1, 1), d(2027, 1, 1)},
		{"12-31 day after", config.MonthDay{Month: 12, Day: 31}, d(2027, 1, 1), "accounting-year", d(2027, 1, 1), d(2028, 1, 1)},
		{"02-29 current", config.MonthDay{Month: 2, Day: 29}, now, "accounting-year", d(2026, 3, 1), d(2027, 3, 1)},
		{"02-29 last", config.MonthDay{Month: 2, Day: 29}, now, "last-accounting-year", d(2025, 3, 1), d(2026, 3, 1)},
		{"02-29 leap on year end", config.MonthDay{Month: 2, Day: 29}, d(2028, 2, 29), "accounting-year", d(2027, 3, 1), d(2028, 3, 1)},
		{"02-29 leap day after", config.MonthDay{Month: 2, Day: 29}, d(2028, 3, 1), "accounting-year", d(2028, 3, 1), d(2029, 3, 1)},
		{"02-29 non-leap on 28 Feb", config.MonthDay{Month: 2, Day: 29}, d(2027, 2, 28), "accounting-year", d(2026, 3, 1), d(2027, 3, 1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParsePeriod(tc.kw, tc.now, tc.ye)
			if err != nil || !got.From.Equal(tc.from) || !got.To.Equal(tc.to) {
				t.Errorf("got %+v %v, want [%v, %v)", got, err, tc.from, tc.to)
			}
		})
	}
}

func TestSameLastYearLeapDay(t *testing.T) {
	got := SameLastYear(Period{From: d(2024, 2, 29), To: d(2024, 3, 1)})
	if !got.From.Equal(d(2023, 2, 28)) || !got.To.Equal(d(2023, 3, 1)) {
		t.Errorf("single day: %+v", got)
	}
	got = SameLastYear(Period{From: d(2024, 2, 29), To: d(2024, 3, 10)})
	if !got.From.Equal(d(2023, 2, 28)) || !got.To.Equal(d(2023, 3, 10)) {
		t.Errorf("range: %+v", got)
	}
	got = SameLastYear(month(2024, 2))
	if !got.From.Equal(d(2023, 2, 1)) || !got.To.Equal(d(2023, 3, 1)) {
		t.Errorf("february: %+v", got)
	}
}

func TestKeywordsCaseInsensitive(t *testing.T) {
	got, err := ParsePeriod(" This-Month ", now, config.MonthDay{})
	if err != nil || got.Label != "November 2026" {
		t.Errorf("%+v %v", got, err)
	}
}
