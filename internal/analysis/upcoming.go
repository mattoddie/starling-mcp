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

// UpcomingResult is what is going out between From and To. Total and
// BalanceAfter count only items in BalanceNow's currency; an item in another
// currency is listed but never added in.
type UpcomingResult struct {
	From, To     time.Time
	Items        []Upcoming
	Total        starling.Money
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

// UpcomingPayments lists what is due to go out from from to to (both
// inclusive, UK days). Each payment appears once: a standing order or
// scheduled payment known to Starling is exact and replaces any detected
// stream for it, and a direct debit stream stands for its mandate. Stopped
// streams and cancelled mandates are left out. Detected streams are
// estimates and are projected on their schedule, not moved for weekends.
func UpcomingPayments(known KnownPayments, recurring []Recurring, income []IncomeStream, balance starling.Money, from, to time.Time) UpcomingResult {
	fromD, toD := ukDay(from), ukDay(to)
	res := UpcomingResult{From: fromD, To: toD, BalanceNow: balance}
	in := func(d time.Time) bool { return !d.Before(fromD) && !d.After(toD) }

	type exact struct {
		name, ref string
		amount    starling.Money
		dates     []time.Time // every known date, in or out of the window
	}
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
		d := ukDay(sp.NextDate)
		if sp.NextDate.IsZero() {
			continue
		}
		exacts = append(exacts, exact{sp.PayeeName, sp.Reference, sp.Amount, []time.Time{d}})
		if in(d) {
			res.Items = append(res.Items, Upcoming{Date: d, Counterparty: firstNonEmpty(sp.PayeeName, sp.Reference, "Scheduled payment"),
				Amount: sp.Amount, Kind: "scheduled", Basis: "scheduled payment"})
		}
	}

	for _, r := range recurring {
		if !isOutStream(r) || r.Status == "stopped" || r.NextExpected.IsZero() {
			continue
		}
		if r.Kind == "direct-debit" {
			if cancelledMandate(known.Mandates, r.Counterparty) {
				continue
			}
		}
		if r.Kind == "standing-order" || r.Kind == "transfer" {
			covered := false
			for _, e := range exacts {
				if sameTransfer(r, e.name, e.ref, e.amount, e.dates) {
					covered = true
					break
				}
			}
			if covered {
				continue
			}
		}
		for _, d := range projectFrom(ukDay(r.NextExpected), cadenceMonths(r.Interval), cadenceDays(r.Interval), fromD, toD) {
			if !in(d) {
				continue
			}
			res.Items = append(res.Items, Upcoming{Date: d, Counterparty: r.Counterparty, Amount: r.Typical, Kind: streamKind(r.Kind), Estimate: true,
				Basis: fmt.Sprintf("estimated from %s", firstNonEmpty(r.Evidence, r.Interval+" payments"))})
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
	for _, it := range res.Items {
		if it.Amount.Currency == balance.Currency {
			res.Total.MinorUnits += it.Amount.MinorUnits
		}
	}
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

// isOutStream says whether a detected stream is a payment out. Income, owner
// pay and refunds are money in; internal moves are not payments to anyone.
func isOutStream(r Recurring) bool {
	switch r.Class {
	case ledger.Income, ledger.OwnerPay, ledger.Refund, ledger.Ignored, ledger.Internal:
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

// sameTransfer says whether a detected stream is the standing order or
// scheduled payment with the given details. The amount must agree; then the
// payee name (when Starling gives one) or a date within dateTol days of the
// stream's schedule settles it, since standing orders carry no payee name.
func sameTransfer(r Recurring, name, ref string, amount starling.Money, dates []time.Time) bool {
	if amount.Currency != r.Typical.Currency || (amount.MinorUnits != r.Typical.MinorUnits && amount.MinorUnits != r.Last.MinorUnits) {
		return false
	}
	if (name != "" && namesMatch(name, r.Counterparty)) || (ref != "" && namesMatch(ref, r.Counterparty)) {
		return true
	}
	if len(dates) == 0 {
		return false
	}
	lo, hi := ukDay(dates[0]), ukDay(dates[0])
	for _, d := range dates {
		d = ukDay(d)
		if d.Before(lo) {
			lo = d
		}
		if d.After(hi) {
			hi = d
		}
	}
	lo, hi = lo.AddDate(0, 0, -dateTol), hi.AddDate(0, 0, dateTol)
	occ := projectFrom(ukDay(r.NextExpected), cadenceMonths(r.Interval), cadenceDays(r.Interval), lo.AddDate(0, 0, -dateTol), hi.AddDate(0, 0, dateTol))
	for _, o := range occ {
		for _, d := range dates {
			if diff := dayNum(o) - dayNum(d); diff >= -dateTol && diff <= dateTol {
				return true
			}
		}
	}
	return false
}
