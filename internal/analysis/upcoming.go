package analysis

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// Upcoming is one payment expected to leave the account. Amount is the
// positive amount going out.
type Upcoming struct {
	Date         time.Time
	Counterparty string
	Amount       starling.Money
	Kind         string // standing-order|scheduled|direct-debit|card|transfer
	Estimate     bool   // true when worked out from past payments, not known from Starling
	Basis        string
}

// UpcomingResult is what is going out between From and To (both inclusive).
// Total and BalanceAfter count only items in BalanceNow's currency; items in
// another currency are listed, never added in, and totalled per currency in
// Excluded. Pending card payments are in neither BalanceNow nor the forecast,
// so BalanceAfter is optimistic by whatever is still pending.
type UpcomingResult struct {
	From, To     time.Time
	Items        []Upcoming
	Total        starling.Money
	Excluded     []starling.Money // per other currency, the total of items not in Total
	BalanceNow   starling.Money
	BalanceAfter starling.Money
	NextIncome   *IncomeStream
}

// KnownPayments are the payments Starling itself knows about.
type KnownPayments struct {
	StandingOrders []starling.StandingOrder
	Upcoming       map[string][]time.Time // standing order UID to its upcoming dates
	Scheduled      []starling.ScheduledPayment
	Mandates       []starling.Mandate
}

// dateTol is how far apart, in days, a standing order and a detected
// transfer stream's date may be and still be the same payment.
const dateTol = 4

// exact is a payment Starling knows exactly: a standing order or scheduled
// payment, with every date known for it (in or out of the window).
type exact struct {
	name, ref string
	amount    starling.Money
	dates     []time.Time
}

// UpcomingPayments lists what is due to go out from from to to (both
// inclusive, UK days). Each payment appears once. A standing order or
// scheduled payment known to Starling is exact and replaces the detected
// stream for it: a stream merges with an entry whose payee name or reference
// matches it (using the entry's amount), or, failing a name, whose amount
// and date agree and whose day of month (weekday for weekly streams) is the
// stream's; each stream and each entry merges at most once. A direct debit
// stream stands for its mandate; a live mandate with no stream gets a
// low-confidence estimate from its last payment. Stopped streams and
// cancelled mandates are left out. Owner pay and moves to your own spaces
// leave the main balance and are included. Detected streams are estimates,
// projected on their schedule (not moved for weekends); one that is a little
// overdue is dated from. Payments still pending are not in the forecast.
func UpcomingPayments(known KnownPayments, recurring []Recurring, income []IncomeStream, balance starling.Money, from, to time.Time) UpcomingResult {
	fromD, toD := ukDay(from), ukDay(to)
	res := UpcomingResult{From: fromD, To: toD, BalanceNow: balance}
	in := func(d time.Time) bool { return !d.Before(fromD) && !d.After(toD) }

	var exacts []exact
	for _, so := range known.StandingOrders {
		dates := known.Upcoming[so.UID]
		if len(dates) == 0 {
			dates = projectFrom(ukDay(so.NextDate), frequencyMonths(so.Frequency), frequencyDays(so.Frequency), fromD, toD)
			if !so.NextDate.IsZero() {
				dates = append(dates, so.NextDate)
			}
		}
		dates = uniqueDays(dates)
		name := firstNonEmpty(so.PayeeName, so.Reference, "Standing order")
		exacts = append(exacts, exact{so.PayeeName, so.Reference, so.Amount, dates})
		for _, d := range dates {
			if in(d) {
				res.Items = append(res.Items, Upcoming{Date: d, Counterparty: name, Amount: so.Amount, Kind: "standing-order",
					Basis: "standing order, " + strings.ToLower(strings.ReplaceAll(so.Frequency, "_", " "))})
			}
		}
	}
	for _, sp := range known.Scheduled {
		if sp.NextDate.IsZero() {
			continue
		}
		d := ukDay(sp.NextDate)
		exacts = append(exacts, exact{sp.PayeeName, sp.Reference, sp.Amount, []time.Time{d}})
		if in(d) {
			res.Items = append(res.Items, Upcoming{Date: d, Counterparty: firstNonEmpty(sp.PayeeName, sp.Reference, "Scheduled payment"),
				Amount: sp.Amount, Kind: "scheduled", Basis: "scheduled payment"})
		}
	}

	merged := mergeWithExact(recurring, exacts)
	for i, r := range recurring {
		if !isOutStream(r) || r.Status == "stopped" || r.NextExpected.IsZero() || merged[i] {
			continue
		}
		if r.Kind == "direct-debit" && cancelledMandate(known.Mandates, r.Counterparty) {
			continue
		}
		basis := fmt.Sprintf("estimated from %s", firstNonEmpty(r.Evidence, r.Interval+" payments"))
		kind := streamKind(r.Kind)
		switch {
		case r.Class == ledger.OwnerPay:
			basis += "; owner pay"
		case r.Class == ledger.Internal:
			kind, basis = "transfer", basis+"; to your space or account"
		}
		months, days := cadenceMonths(r.Interval), cadenceDays(r.Interval)
		next := ukDay(r.NextExpected)
		if next.Before(fromD) && overdue(next, r.Interval, fromD) {
			res.Items = append(res.Items, Upcoming{Date: fromD, Counterparty: r.Counterparty, Amount: r.Typical, Kind: kind, Estimate: true,
				Basis: fmt.Sprintf("%s; overdue (expected %s)", basis, next.Format("2006-01-02"))})
		}
		for _, d := range projectFrom(next, months, days, fromD, toD) {
			res.Items = append(res.Items, Upcoming{Date: d, Counterparty: r.Counterparty, Amount: r.Typical, Kind: kind, Estimate: true, Basis: basis})
		}
	}

	for _, m := range known.Mandates {
		if !liveMandate(m) || m.LastPayment == nil || representedByStream(recurring, m.Originator) {
			continue
		}
		// Only a last payment is known, so assume a monthly debit when it was
		// recent enough to be the previous month's; anything else is skipped.
		last := ukDay(m.LastPayment.Date)
		if gap := dayNum(fromD) - dayNum(last); gap > 62 {
			continue
		}
		for i, d := range projectFrom(last, 1, 0, last.AddDate(0, 0, 1), toD) {
			if d.Before(fromD) {
				if i > 0 || !overdue(d, "monthly", fromD) {
					continue
				}
				d = fromD
			}
			res.Items = append(res.Items, Upcoming{Date: d, Counterparty: m.Originator, Amount: m.LastPayment.Amount, Kind: "direct-debit", Estimate: true,
				Basis: "last direct debit payment (low confidence: monthly assumed)"})
		}
	}

	sort.SliceStable(res.Items, func(i, j int) bool {
		a, b := res.Items[i], res.Items[j]
		if !a.Date.Equal(b.Date) {
			return a.Date.Before(b.Date)
		}
		return a.Counterparty < b.Counterparty
	})

	res.Total = starling.Money{Currency: balance.Currency}
	other := map[string]int64{}
	for _, it := range res.Items {
		if it.Amount.Currency == balance.Currency {
			res.Total.MinorUnits += it.Amount.MinorUnits
		} else {
			other[it.Amount.Currency] += it.Amount.MinorUnits
		}
	}
	for cur, v := range other {
		res.Excluded = append(res.Excluded, starling.Money{Currency: cur, MinorUnits: v})
	}
	sort.Slice(res.Excluded, func(i, j int) bool { return res.Excluded[i].Currency < res.Excluded[j].Currency })
	res.BalanceAfter = starling.Money{Currency: balance.Currency, MinorUnits: balance.MinorUnits - res.Total.MinorUnits}

	for i := range income {
		s := income[i]
		if s.NextExpected.IsZero() || ukDay(s.NextExpected).Before(fromD) || s.Typical.MinorUnits <= 0 {
			continue
		}
		if res.NextIncome == nil || s.NextExpected.Before(res.NextIncome.NextExpected) ||
			(s.NextExpected.Equal(res.NextIncome.NextExpected) && s.Typical.MinorUnits > res.NextIncome.Typical.MinorUnits) {
			c := s
			res.NextIncome = &c
		}
	}
	return res
}

// overdue says whether a payment expected on next, before from, is only a
// little late: within one interval and the cadence's tolerance.
func overdue(next time.Time, interval string, from time.Time) bool {
	for _, c := range cadences {
		if c.name == interval {
			return float64(dayNum(from)-dayNum(next)) <= c.approxDays()+float64(c.tol)
		}
	}
	return false
}

// liveMandate says whether a mandate can still collect.
func liveMandate(m starling.Mandate) bool {
	if !m.Cancelled.IsZero() {
		return false
	}
	switch strings.ToUpper(m.Status) {
	case "", "LIVE", "ACTIVE":
		return true
	}
	return false
}

// representedByStream says whether a detected direct debit stream is for the
// originator, so the mandate need not be estimated separately.
func representedByStream(rs []Recurring, originator string) bool {
	for _, r := range rs {
		if r.Kind == "direct-debit" && namesMatch(originator, r.Counterparty) {
			return true
		}
	}
	return false
}

func ukDay(t time.Time) time.Time {
	t = t.In(london)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, london)
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func uniqueDays(ds []time.Time) []time.Time {
	seen := map[int]bool{}
	var out []time.Time
	for _, d := range ds {
		d = ukDay(d)
		if n := dayNum(d); !seen[n] {
			seen[n] = true
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

// isOutStream says whether a detected stream takes money out of the main
// balance. Owner pay out is the company paying the director, and moves to your
// own spaces or accounts leave the main balance too; income and refunds are
// money in and ignored items are nothing.
func isOutStream(r Recurring) bool {
	switch r.Class {
	case ledger.Income, ledger.Refund, ledger.Ignored:
		return false
	}
	return true
}

func streamKind(k string) string {
	switch k {
	case "direct-debit", "standing-order", "card", "transfer":
		return k
	}
	return "transfer"
}

func cadenceMonths(name string) int {
	for _, c := range cadences {
		if c.name == name {
			return c.months
		}
	}
	return 0
}

func cadenceDays(name string) int {
	for _, c := range cadences {
		if c.name == name {
			return c.days
		}
	}
	return 0
}

func frequencyMonths(f string) int {
	switch strings.ToUpper(f) {
	case "MONTHLY":
		return 1
	case "QUARTERLY", "EVERY_THREE_MONTHS":
		return 3
	case "ANNUALLY", "YEARLY", "ANNUAL":
		return 12
	}
	return 0
}

func frequencyDays(f string) int {
	switch strings.ToUpper(f) {
	case "WEEKLY":
		return 7
	case "EVERY_TWO_WEEKS", "FORTNIGHTLY":
		return 14
	case "EVERY_FOUR_WEEKS", "FOUR_WEEKLY":
		return 28
	}
	return 0
}

// projectFrom returns the dates in [from, to] on the schedule through anchor:
// every days days, or every months calendar months on the anchor's day of
// month (clamped in short months). With neither it returns anchor alone when
// it falls in the window.
func projectFrom(anchor time.Time, months, days int, from, to time.Time) []time.Time {
	var out []time.Time
	switch {
	case days > 0:
		n := dayNum(anchor)
		lo, hi := dayNum(from), dayNum(to)
		first := n + floorDiv(lo-n+days-1, days)*days
		for d := first; d <= hi; d += days {
			out = append(out, fromDayNum(d))
		}
	case months > 0:
		a := anchor.In(london)
		base := a.Year()*12 + int(a.Month()) - 1
		for k := -(60 / months) - 1; ; k++ {
			mi := base + k*months
			d := time.Date(mi/12, time.Month(mi%12+1), min(a.Day(), daysIn(mi)), 0, 0, 0, 0, london)
			if d.After(to) {
				break
			}
			if !d.Before(from) {
				out = append(out, d)
			}
		}
	default:
		if !anchor.Before(from) && !anchor.After(to) {
			out = append(out, anchor)
		}
	}
	return out
}

// namesMatch says whether two counterparty names are the same payee: equal
// once normalised, or one is the other followed by more words.
func namesMatch(a, b string) bool {
	na, nb := strings.TrimSuffix(ledger.MerchantKey(a), " LTD"), strings.TrimSuffix(ledger.MerchantKey(b), " LTD")
	if na == "" || nb == "" {
		return false
	}
	return na == nb || strings.HasPrefix(na+" ", nb+" ") || strings.HasPrefix(nb+" ", na+" ")
}

// cancelledMandate reports whether the payee has a cancelled mandate and no
// live one, so a stream for it will not recur.
func cancelledMandate(ms []starling.Mandate, counterparty string) bool {
	cancelled, live := false, false
	for _, m := range ms {
		if !namesMatch(m.Originator, counterparty) {
			continue
		}
		if strings.EqualFold(m.Status, "CANCELLED") || !m.Cancelled.IsZero() {
			cancelled = true
		} else {
			live = true
		}
	}
	return cancelled && !live
}

// mergeWithExact says which streams are the same payment as an exact entry.
// Only standing-order and transfer streams can merge. A name or reference
// match merges whatever the amounts; without one the amount must agree, a
// date must fall within dateTol days of the stream's schedule, and the
// entry's day of month (weekday for weekly streams) must be the stream's last
// payment's. Pairs are taken best first, each stream and entry at most once.
func mergeWithExact(rs []Recurring, exacts []exact) map[int]bool {
	type pair struct{ r, e, score int }
	var pairs []pair
	for i, r := range rs {
		if !isOutStream(r) || r.Status == "stopped" || r.NextExpected.IsZero() || (r.Kind != "standing-order" && r.Kind != "transfer") {
			continue
		}
		for j, e := range exacts {
			if (e.name != "" && namesMatch(e.name, r.Counterparty)) || (e.ref != "" && namesMatch(e.ref, r.Counterparty)) {
				pairs = append(pairs, pair{i, j, 0})
			} else if dist, ok := dateMatch(r, e); ok {
				pairs = append(pairs, pair{i, j, 1 + dist})
			}
		}
	}
	sort.SliceStable(pairs, func(a, b int) bool { return pairs[a].score < pairs[b].score })
	usedE, merged := map[int]bool{}, map[int]bool{}
	for _, p := range pairs {
		if !merged[p.r] && !usedE[p.e] {
			merged[p.r], usedE[p.e] = true, true
		}
	}
	return merged
}

// dateMatch says whether a stream and an entry agree on amount and schedule
// without a name, and how many days apart the closest dates are.
func dateMatch(r Recurring, e exact) (int, bool) {
	a := e.amount
	if a.Currency != r.Typical.Currency || (a.MinorUnits != r.Typical.MinorUnits && a.MinorUnits != r.Last.MinorUnits) {
		return 0, false
	}
	days := cadenceDays(r.Interval)
	last := ukDay(r.LastDate)
	best, ok := 0, false
	for _, d := range e.dates {
		d = ukDay(d)
		if r.LastDate.IsZero() || (days > 0 && last.Weekday() != d.Weekday()) || (days == 0 && last.Day() != d.Day()) {
			continue
		}
		lo, hi := d.AddDate(0, 0, -3*dateTol), d.AddDate(0, 0, 3*dateTol)
		for _, o := range projectFrom(ukDay(r.NextExpected), cadenceMonths(r.Interval), days, lo, hi) {
			diff := absInt(dayNum(o) - dayNum(d))
			if diff <= dateTol && (!ok || diff < best) {
				best, ok = diff, true
			}
		}
	}
	return best, ok
}
