package analysis

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// describe turns an accepted stream into a Recurring.
func describe(ps []payment, f fit, nowDay, startDay int) Recurring {
	cur := ps[0].tx.Amount.Currency
	money := func(v int64) starling.Money { return starling.Money{Currency: cur, MinorUnits: v} }
	n := len(ps)
	last := ps[n-1]
	isDD := ps[0].tx.Source == "DIRECT_DEBIT" || ps[0].tx.Source == "SEPA_DIRECT_DEBIT"
	variable := variableAmounts(ps)

	r := Recurring{Counterparty: displayName(ps), Interval: f.c.name, Count: n, Last: money(last.amt),
		LastDate: localOf(last.tx), NextExpected: fromDayNum(f.next()), Category: mostCommon(ps, func(p payment) string { return p.tx.SpendingCategory }),
		Class: ledger.Class(mostCommon(ps, func(p payment) string { return string(p.tx.Class) }))}

	since := 0
	if !variable {
		r.PriceChanges, since = priceChanges(ps, f.c, startDay)
	}
	amts := make([]int64, 0, n)
	for _, p := range ps[since:] {
		amts = append(amts, p.amt)
	}
	if variable {
		amts = amts[max(0, len(amts)-12):]
	}
	r.Typical = money(median(amts))
	r.YearlyCost = money(r.Typical.MinorUnits * f.c.perYear)
	if variable {
		recent := amts[max(0, len(amts)-int(f.c.perYear)):]
		var sum int64
		for _, a := range recent {
			sum += a
		}
		r.YearlyCost = money(int64(math.Round(float64(sum) / float64(len(recent)) * float64(f.c.perYear))))
	}

	switch src := ps[0].tx.Source; {
	case isDD:
		r.Kind = "direct-debit"
	case src == "MASTER_CARD":
		r.Kind = "card"
	case src == "FASTER_PAYMENTS_OUT" && !variable:
		r.Kind = "standing-order"
	default:
		r.Kind = "transfer"
	}

	// A weekly or fortnightly payment skipped once (a holiday) is not an end.
	grace := 1.5 * float64(f.c.tol)
	if f.c.days > 0 && f.c.days < 28 {
		grace += float64(f.c.days)
	}
	switch first := ps[0].day; {
	case float64(nowDay-f.next()) > grace:
		r.Status = "stopped"
	case float64(first-startDay) > 2*f.c.approxDays() && nowDay-first <= 366:
		r.Status = "new"
	default:
		r.Status = "active"
	}

	frac := float64(f.within) / float64(n)
	switch {
	case n >= 6 && frac >= 0.9:
		r.Confidence = "high"
	case n >= 4 || (n >= 3 && frac == 1):
		r.Confidence = "medium"
	case n == 2 && f.c.name == "quarterly" && steps(ps) == 0:
		r.Confidence = "medium"
	default:
		r.Confidence = "low"
	}
	if variable && !isDD && r.Confidence == "high" {
		r.Confidence = "medium"
	}

	spread := 0
	for _, d := range f.resid {
		if absInt(d) <= f.c.tol {
			spread = max(spread, absInt(d))
		}
	}
	r.Evidence = fmt.Sprintf("%d payments, %s", n, schedule(f))
	if spread > 0 {
		r.Evidence += fmt.Sprintf(" ±%d day", spread)
		if spread > 1 {
			r.Evidence += "s"
		}
	}
	if miss := n - f.within; miss > 0 {
		r.Evidence += fmt.Sprintf(" (%d off schedule)", miss)
	}
	if variable {
		r.Evidence += ", amount varies"
	}
	return r
}

// priceChanges finds lasting steps in the price: a payment at least stepMin
// away from the established price that the following payment repeats. Prices
// of foreign currency payments are compared in that currency. For quarterly
// and annual streams the latest payment counts without waiting a further
// quarter or year, unless it looks like a doubled catch-up. A lower first
// payment of a stream that began during the history is a part-period charge,
// not a price. It also returns the index of the first payment at the current
// price.
func priceChanges(ps []payment, c cadence, startDay int) ([]PriceChange, int) {
	money := func(v int64) starling.Money { return starling.Money{Currency: ps[0].priceCur, MinorUnits: v} }
	var out []PriceChange
	level, since := ps[0].price, 0
	if len(ps) >= 3 && float64(ps[0].day-startDay) > c.approxDays() &&
		ps[0].price < ps[1].price && changed(ps[0].price, ps[1].price) && !changed(ps[1].price, ps[2].price) {
		level, since = ps[1].price, 1
	}
	for i := since + 1; i < len(ps); i++ {
		a := ps[i].price
		if !changed(level, a) {
			continue
		}
		lasts := i+1 < len(ps) && !changed(a, ps[i+1].price)
		if i+1 == len(ps) && c.months >= 3 {
			ratio := float64(a) / float64(level)
			lasts = math.Abs(ratio-math.Round(ratio)) > 0.05 || math.Round(ratio) < 2
		}
		if !lasts {
			continue
		}
		pct := float64(a-level) / float64(level) * 100
		out = append(out, PriceChange{Date: localOf(ps[i].tx), From: money(level), To: money(a), ChangePct: pct})
		level, since = a, i
	}
	return out, since
}

func median(v []int64) int64 {
	s := append([]int64(nil), v...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// mostCommon returns the most frequent value of key, ties to the smallest.
func mostCommon(ps []payment, key func(payment) string) string {
	count := map[string]int{}
	best := ""
	for _, p := range ps {
		k := key(p)
		count[k]++
		if count[k] > count[best] || (count[k] == count[best] && k < best) {
			best = k
		}
	}
	return best
}

// displayName is the most common spelling of the counterparty without
// processor decoration or store numbers, falling back to the most common
// spelling of all.
func displayName(ps []payment) string {
	var clean []payment
	for _, p := range ps {
		if n := p.tx.CounterPartyName; ledger.MerchantKey(n) == ledger.NormName(n) {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		clean = ps
	}
	count := map[string]int{}
	for _, p := range clean {
		count[strings.TrimSpace(p.tx.CounterPartyName)]++
	}
	// Ties go to the spelling with lower case letters ("Corvane" over
	// "CORVANE"), then alphabetically.
	mixed := func(n string) bool { return n != strings.ToUpper(n) }
	best := ""
	for n, c := range count {
		switch b := count[best]; {
		case c != b:
			if c > b {
				best = n
			}
		case mixed(n) != mixed(best):
			if mixed(n) {
				best = n
			}
		case n < best:
			best = n
		}
	}
	return best
}

func ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return fmt.Sprintf("%d%s", n, suffix)
}

// schedule describes a fitted cadence in words: "monthly on the 3rd".
func schedule(f fit) string {
	switch f.c.name {
	case "weekly", "fortnightly", "four-weekly":
		wd := fromDayNum(f.anchor).Weekday().String() + "s"
		return map[string]string{"weekly": "weekly on ", "fortnightly": "every two weeks on ", "four-weekly": "every four weeks on "}[f.c.name] + wd
	case "monthly":
		return "monthly on the " + ordinal(f.anchor)
	case "quarterly":
		var ms []string
		for i := 0; i < 4; i++ {
			ms = append(ms, time.Month((f.phase+3*i)%12 + 1).String()[:3])
		}
		sort.Slice(ms, func(i, j int) bool { return monthNum(ms[i]) < monthNum(ms[j]) })
		return fmt.Sprintf("quarterly on the %s of %s, %s, %s and %s", ordinal(f.anchor), ms[0], ms[1], ms[2], ms[3])
	}
	return fmt.Sprintf("yearly on %d %s", min(f.anchor, daysIn(2025*12+f.phase)), time.Month(f.phase+1))
}

func monthNum(abbr string) int {
	t, _ := time.Parse("Jan", abbr)
	return int(t.Month())
}
