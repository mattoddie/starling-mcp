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
	schedule  bool // a standing order: it carries the whole schedule, not one date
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
		exacts = append(exacts, exact{so.PayeeName, so.Reference, so.Amount, dates, true})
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
		exacts = append(exacts, exact{sp.PayeeName, sp.Reference, sp.Amount, []time.Time{d}, false})
		if in(d) {
			res.Items = append(res.Items, Upcoming{Date: d, Counterparty: firstNonEmpty(sp.PayeeName, sp.Reference, "Scheduled payment"),
				Amount: sp.Amount, Kind: "scheduled", Basis: "scheduled payment"})
		}
	}

	merged := mergeWithExact(recurring, exacts)
	for i, r := range recurring {
		if !isOutStream(r) || r.Status == "stopped" || r.NextExpected.IsZero() || merged.full[i] {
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
		note := ""
		if next.Before(fromD) && !merged.occ[i][dayNum(next)] {
			if late(next, r.Interval, fromD) {
				res.Items = append(res.Items, Upcoming{Date: fromD, Counterparty: r.Counterparty, Amount: r.Typical, Kind: kind, Estimate: true,
					Basis: fmt.Sprintf("%s; overdue (expected %s)", basis, next.Format("2006-01-02"))})
			} else if overdue(next, r.Interval, fromD) {
				note = fmt.Sprintf("; last expected %s not seen", next.Format("2006-01-02"))
			}
		}
		for _, d := range projectFrom(next, months, days, fromD, toD) {
			if merged.occ[i][dayNum(d)] {
				continue
			}
			res.Items = append(res.Items, Upcoming{Date: d, Counterparty: r.Counterparty, Amount: r.Typical, Kind: kind, Estimate: true, Basis: basis + note})
			note = ""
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
		note := ""
		for _, d := range projectFrom(last, 1, 0, last.AddDate(0, 0, 1), toD) {
			basis := "last direct debit payment (low confidence: monthly assumed)"
			if d.Before(fromD) {
				if !late(d, "monthly", fromD) {
					note = fmt.Sprintf("; last expected %s not seen", d.Format("2006-01-02"))
					continue
				}
				basis = fmt.Sprintf("%s; overdue (expected %s)", basis, d.Format("2006-01-02"))
				d = fromD
			} else {
				basis += note
				note = ""
			}
			res.Items = append(res.Items, Upcoming{Date: d, Counterparty: m.Originator, Amount: m.LastPayment.Amount, Kind: "direct-debit", Estimate: true, Basis: basis})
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

	res.NextIncome = NextPayday(income, fromD)
	return res
}

// late says whether a payment expected on next, before from, is only a
// little late (the cadence's tolerance plus a day), so is likely still to come.
func late(next time.Time, interval string, from time.Time) bool {
	for _, c := range cadences {
		if c.name == interval {
			return dayNum(from)-dayNum(next) <= c.tol+1
		}
	}
	return false
}

// overdue says whether a payment expected on next, before from, is within one
// interval and tolerance: the stream may still be live though the payment was
// missed or skipped.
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

// merges says which streams, and which of their occurrences, an exact entry
// replaces.
type merges struct {
	full map[int]bool         // streams that are a standing order's whole schedule
	occ  map[int]map[int]bool // stream to the day numbers of occurrences a scheduled payment replaces
}

// mergeWithExact finds the streams that are the same payment as an exact
// entry. Only standing-order and transfer streams can merge. A standing order
// carries the whole schedule: a name or reference match merges the whole
// stream whatever the amounts; without a name the amount must agree, a date
// must fall within dateTol days of the stream's schedule, and the order's day
// of month (weekday for weekly streams) must be the stream's last payment's.
// A scheduled payment is one date, so it replaces only the stream's
// occurrence within dateTol days of that date, on the same name or amount
// and schedule evidence. Pairs are taken best first, each entry once and each
// occurrence once.
func mergeWithExact(rs []Recurring, exacts []exact) merges {
	type pair struct{ r, e, score, occ int }
	var pairs []pair
	for i, r := range rs {
		if !isOutStream(r) || r.Status == "stopped" || r.NextExpected.IsZero() || (r.Kind != "standing-order" && r.Kind != "transfer") {
			continue
		}
		for j, e := range exacts {
			named := (e.name != "" && namesMatch(e.name, r.Counterparty)) || (e.ref != "" && namesMatch(e.ref, r.Counterparty))
			dist, occ, ok := nearestOccurrence(r, e, named)
			switch {
			case e.schedule && named:
				pairs = append(pairs, pair{i, j, 0, 0})
			case ok:
				pairs = append(pairs, pair{i, j, 1 + dist, occ})
				if named {
					pairs[len(pairs)-1].score = dist
				}
			}
		}
	}
	sort.SliceStable(pairs, func(a, b int) bool { return pairs[a].score < pairs[b].score })
	m := merges{full: map[int]bool{}, occ: map[int]map[int]bool{}}
	usedE := map[int]bool{}
	for _, p := range pairs {
		if usedE[p.e] || m.full[p.r] {
			continue
		}
		if exacts[p.e].schedule {
			m.full[p.r] = true
		} else {
			if m.occ[p.r] == nil {
				m.occ[p.r] = map[int]bool{}
			}
			if m.occ[p.r][p.occ] {
				continue
			}
			m.occ[p.r][p.occ] = true
		}
		usedE[p.e] = true
	}
	return m
}

// nearestOccurrence finds the stream's occurrence closest to one of the
// entry's dates, within dateTol days. Without a name match the amount must
// agree and the entry's date must fall on the stream's day of month (or
// weekday). It returns the distance in days and the occurrence's day number.
func nearestOccurrence(r Recurring, e exact, named bool) (dist, occ int, ok bool) {
	days := cadenceDays(r.Interval)
	if !named {
		a := e.amount
		if a.Currency != r.Typical.Currency || (a.MinorUnits != r.Typical.MinorUnits && a.MinorUnits != r.Last.MinorUnits) || r.LastDate.IsZero() {
			return 0, 0, false
		}
	}
	last := ukDay(r.LastDate)
	for _, d := range e.dates {
		d = ukDay(d)
		if !named && !sameSlot(last, d, days) {
			continue
		}
		for _, o := range projectFrom(ukDay(r.NextExpected), cadenceMonths(r.Interval), days, d.AddDate(0, 0, -3*dateTol), d.AddDate(0, 0, 3*dateTol)) {
			if diff := absInt(dayNum(o) - dayNum(d)); diff <= dateTol && (!ok || diff < dist) {
				dist, occ, ok = diff, dayNum(o), true
			}
		}
	}
	return dist, occ, ok
}

// sameSlot says whether two dates fall on the same weekday (fixed-day
// cadences) or day of month. At a month end a payment is clipped to the month's
// length, so a payment on the last day of its month matches a day at or after
// it, and the reverse.
func sameSlot(a, b time.Time, days int) bool {
	if days > 0 {
		return a.Weekday() == b.Weekday()
	}
	return a.Day() == b.Day() || (isLastDay(a) && b.Day() >= a.Day()) || (isLastDay(b) && a.Day() >= b.Day())
}

func isLastDay(t time.Time) bool { return t.AddDate(0, 0, 1).Day() == 1 }

// NextPayday picks the income stream that says when the next payday is, from
// streams expected on or after from (a UK day) with a positive amount and a
// confidence above low. Owner pay and salary come before other kinds, and
// within each, streams paid at most monthly (weekly, fortnightly, four-weekly,
// monthly) come before less frequent ones, so that a quarterly dividend does
// not stretch the window while a monthly salary exists. In the first tier with
// any stream the largest typical amount wins (so a small side stream never
// sets payday), then the earlier date. It returns nil when no stream qualifies.
func NextPayday(income []IncomeStream, from time.Time) *IncomeStream {
	fromD := ukDay(from)
	pick := func(pay, frequent bool) *IncomeStream {
		var best *IncomeStream
		for i := range income {
			s := income[i]
			isPay := s.Kind == "owner-pay" || s.Kind == "salary"
			isFrequent := s.Interval == "weekly" || s.Interval == "fortnightly" || s.Interval == "four-weekly" || s.Interval == "monthly"
			if s.NextExpected.IsZero() || ukDay(s.NextExpected).Before(fromD) || s.Typical.MinorUnits <= 0 || s.Confidence == "low" ||
				isPay != pay || isFrequent != frequent {
				continue
			}
			if best == nil || s.Typical.MinorUnits > best.Typical.MinorUnits ||
				(s.Typical.MinorUnits == best.Typical.MinorUnits && s.NextExpected.Before(best.NextExpected)) {
				c := s
				best = &c
			}
		}
		return best
	}
	for _, t := range [][2]bool{{true, true}, {true, false}, {false, true}, {false, false}} {
		if b := pick(t[0], t[1]); b != nil {
			return b
		}
	}
	return nil
}
