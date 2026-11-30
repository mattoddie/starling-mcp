package analysis

import (
	"fmt"
	"strings"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// IncomeStream is a regular source of money in: a salary, an owner's pay from
// their company, a retainer or a regular transfer.
type IncomeStream struct {
	Source       string
	Interval     string // weekly|fortnightly|four-weekly|monthly|quarterly|annual
	Typical      starling.Money
	LastDate     time.Time
	NextExpected time.Time
	PaydayRule   string // "25th, or the working day before"; empty unless the stream is monthly on a recognisable rule
	Kind         string // owner-pay|salary|transfer|other
	Confidence   string // high|medium|low
	Evidence     string
}

// FindIncome finds the regular streams of money in. Only income and owner pay
// count: refunds, internal moves and ignored items never make a stream.
//
// Kind is owner-pay when the money comes from the holder's own company (the
// ledger's classification); salary when it arrives at least monthly and is
// labelled as pay (spending category INCOME or SALARY, or a reference with
// "salary", "wage" or "payroll"); transfer when its category is a personal
// transfer; otherwise other (a client retainer, rent, a quarterly payment).
func FindIncome(txns []ledger.Txn, now time.Time) []IncomeStream {
	var in []ledger.Txn
	for _, t := range txns {
		if t.Class == ledger.Income || t.Class == ledger.OwnerPay {
			in = append(in, t)
		}
	}
	out := []IncomeStream{}
	for _, f := range findRecurring(in, now, "in") {
		s := IncomeStream{Source: f.Counterparty, Interval: f.Interval, Typical: f.Typical, LastDate: f.LastDate, NextExpected: f.NextExpected,
			Kind: incomeKind(f), Confidence: f.Confidence, Evidence: f.Evidence}
		if f.Interval == "monthly" {
			ds := make([]time.Time, len(f.ps))
			for i, p := range f.ps {
				ds[i] = localOf(p.tx)
			}
			s.PaydayRule = paydayRule(ds)
		}
		out = append(out, s)
	}
	return out
}

func incomeKind(f foundStream) string {
	if f.Class == ledger.OwnerPay {
		return "owner-pay"
	}
	switch f.Interval {
	case "weekly", "fortnightly", "four-weekly", "monthly":
		labelled := 0
		for _, p := range f.ps {
			ref := strings.ToLower(p.tx.Reference)
			if c := p.tx.SpendingCategory; c == "INCOME" || c == "SALARY" ||
				strings.Contains(ref, "salary") || strings.Contains(ref, "wage") || strings.Contains(ref, "payroll") {
				labelled++
			}
		}
		if labelled*2 > len(f.ps) {
			return "salary"
		}
	}
	if f.Category == "PERSONAL_TRANSFERS" || f.Category == "TRANSFERS" {
		return "transfer"
	}
	return "other"
}

// paydayRule names the rule a monthly stream's dates follow: "10th" (the same
// day every month), "last working day", or "25th, or the working day before"
// (the Nth, moved back over weekends and England and Wales bank holidays). It
// is empty when the dates fit none of these or there are fewer than three.
func paydayRule(dates []time.Time) string {
	if len(dates) < 3 {
		return ""
	}
	days := make([]time.Time, len(dates))
	maxDay := 0
	for i, d := range dates {
		days[i] = d.In(london)
		maxDay = max(maxDay, days[i].Day())
	}
	all := func(want func(y int, m time.Month) time.Time) bool {
		for _, d := range days {
			w := want(d.Year(), d.Month())
			if d.Year() != w.Year() || d.Month() != w.Month() || d.Day() != w.Day() {
				return false
			}
		}
		return true
	}
	nth := func(n int) func(int, time.Month) time.Time {
		return func(y int, m time.Month) time.Time { return day(y, m, min(n, daysIn(y*12+int(m)-1))) }
	}
	if all(nth(days[0].Day())) {
		return ordinal(days[0].Day())
	}
	if all(func(y int, m time.Month) time.Time { return onOrBeforeWorkingDay(day(y, m+1, 0)) }) {
		return "last working day"
	}
	for n := maxDay; n <= 31; n++ {
		if all(func(y int, m time.Month) time.Time { return onOrBeforeWorkingDay(nth(n)(y, m)) }) {
			return fmt.Sprintf("%s, or the working day before", ordinal(n))
		}
	}
	return ""
}
