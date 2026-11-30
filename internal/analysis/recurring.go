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

// Recurring is one recurring payment stream: a subscription, bill, standing
// order, salary or regular transfer.
type Recurring struct {
	Counterparty string
	Interval     string // weekly|fortnightly|four-weekly|monthly|quarterly|annual
	Typical      starling.Money
	Last         starling.Money
	LastDate     time.Time
	NextExpected time.Time // the next payment date by the schedule (not moved for weekends)
	YearlyCost   starling.Money
	Count        int
	Kind         string // direct-debit|standing-order|card|transfer
	PriceChanges []PriceChange
	Status       string // active|new|stopped
	Confidence   string // high|medium|low
	Evidence     string // "12 payments, monthly on the 3rd ±2 days"
	Category     string // the most common Starling spending category
	Class        ledger.Class
}

// PriceChange is a lasting step in a stream's amount. ChangePct is in percent.
type PriceChange struct {
	Date      time.Time
	From, To  starling.Money
	ChangePct float64
}

// cadence is a schedule a stream can follow: a fixed number of days, or a
// number of calendar months on a day of the month (clamped to short months).
type cadence struct {
	name    string
	days    int   // fixed period in days, or 0
	months  int   // calendar period in months, or 0
	tol     int   // days either side of the scheduled date a payment may fall
	perYear int64 // payments a year
	min     int   // fewest payments that can establish the cadence
}

// cadences in order of preference when two fit equally well.
var cadences = []cadence{
	{"weekly", 7, 0, 1, 52, 3},
	{"fortnightly", 14, 0, 2, 26, 3},
	{"monthly", 0, 1, 5, 12, 3},
	{"four-weekly", 28, 0, 3, 13, 3},
	{"quarterly", 0, 3, 6, 4, 2},
	{"annual", 0, 12, 15, 1, 2},
}

func (c cadence) approxDays() float64 {
	if c.days > 0 {
		return float64(c.days)
	}
	return float64(c.months) * 30.44
}

const (
	clusterGap = 0.15 // amounts within 15% of each other belong together,
	clusterMin = 50   // or within 50 minor units, so that pennies are not each a price
	stepMin    = 0.03 // a price change is a step of at least 3%
)

type payment struct {
	tx  ledger.Txn
	day int // London calendar day number
	mi  int // month index: year*12 + month-1
	amt int64
}

// FindRecurring finds the recurring streams in txns in one direction: "out"
// (the default), "in" or "both". now decides whether a stream has stopped.
//
// Payments are grouped by counterparty: the merchant name for cards (without
// processor decoration or store numbers), the payee's account for bank
// transfers, the originator for direct debits. A group is one stream when its
// timing is regular; otherwise it is split into amount clusters (within 15%),
// time-ordered clusters are rejoined where a price step joins them, and each
// cluster (or failing that, its most common exact amount) is tested on its
// own.
//
// A schedule is fitted, not read off consecutive gaps, so that a card charge
// drifting a few days either side of its date stays one stream: it fits when
// at least 80% of payments fall within its tolerance of the scheduled date
// (weekly ±1 day, monthly ±5, quarterly ±6, annual ±15; monthly dates past a
// short month's end fall on its last day) and at least 80% of consecutive
// payments are exactly one period apart. Weekly and monthly streams need three
// payments, quarterly and annual two. Thin evidence is treated sceptically:
// three payments a few weeks apart must have a steady amount (unless by direct
// debit), two only count when they are all that was ever paid to that
// counterparty, and a stream picked out of a counterparty's other payments or
// with a freely varying amount must be on schedule every time.
//
// A stream has stopped when now is more than 1.5 tolerances past its next
// scheduled date. It is new when it began during the history (more than two
// periods after the earliest transaction in txns) and within the last year.
// Ignored transactions and refunds never count.
func FindRecurring(txns []ledger.Txn, now time.Time, direction string) []Recurring {
	dir := strings.ToUpper(direction)
	if dir == "" {
		dir = "OUT"
	}
	out := []Recurring{}
	start := math.MaxInt
	groups := map[string][]payment{}
	var keys []string
	for _, t := range txns {
		l := localOf(t)
		d := dayNum(l)
		start = min(start, d)
		if t.Class == ledger.Ignored || t.Class == ledger.Refund || t.Amount.MinorUnits <= 0 {
			continue
		}
		if dir != "BOTH" && t.Direction != dir {
			continue
		}
		k := streamGroup(t)
		if _, ok := groups[k]; !ok {
			keys = append(keys, k)
		}
		groups[k] = append(groups[k], payment{tx: t, day: d, mi: l.Year()*12 + int(l.Month()) - 1, amt: t.Amount.MinorUnits})
	}
	nowDay := dayNum(now.In(london))
	for _, k := range keys {
		g := groups[k]
		sort.SliceStable(g, func(i, j int) bool { return g[i].day < g[j].day })
		for _, s := range streamsOf(g) {
			out = append(out, describe(s.ps, s.fit, nowDay, start))
		}
	}
	rank := map[string]int{"active": 0, "new": 0, "stopped": 1}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if rank[a.Status] != rank[b.Status] {
			return rank[a.Status] < rank[b.Status]
		}
		if a.YearlyCost.MinorUnits != b.YearlyCost.MinorUnits {
			return a.YearlyCost.MinorUnits > b.YearlyCost.MinorUnits
		}
		return a.Counterparty < b.Counterparty
	})
	return out
}

func localOf(t ledger.Txn) time.Time {
	if !t.Local.IsZero() {
		return t.Local.In(london)
	}
	return t.TransactionTime.In(london)
}

func dayNum(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func fromDayNum(n int) time.Time {
	u := time.Unix(int64(n)*86400, 0).UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, london)
}

// streamGroup says which counterparty a payment belongs to. Payments by card,
// by direct debit and by other means are never mixed.
func streamGroup(t ledger.Txn) string {
	base := t.Direction + "|" + t.Amount.Currency + "|"
	switch t.Source {
	case "MASTER_CARD":
		return base + "card|" + ledger.MerchantKey(t.CounterPartyName)
	case "DIRECT_DEBIT", "SEPA_DIRECT_DEBIT":
		return base + "dd|" + ledger.MerchantKey(t.CounterPartyName)
	}
	if t.CounterPartySortCode != "" && t.CounterPartyAccountNumber != "" {
		return base + "acct|" + t.CounterPartySortCode + "/" + t.CounterPartyAccountNumber
	}
	return base + "name|" + ledger.MerchantKey(t.CounterPartyName)
}

type stream struct {
	ps  []payment
	fit fit
}

// How a candidate stream was picked out of a counterparty's payments.
type origin int

const (
	wholeGroup origin = iota // every payment to or from the counterparty
	band                     // one amount cluster, possibly rejoined across a price step
	exactPrice               // the payments at one exact amount within a band
)

// streamsOf splits one counterparty's payments into recurring streams.
func streamsOf(g []payment) []stream {
	if f, ok := accept(g, wholeGroup, len(g)); ok {
		return []stream{{g, f}}
	}
	var out []stream
	for _, c := range rejoinSteps(clusters(g), len(g)) {
		if f, ok := accept(c, band, len(g)); ok {
			out = append(out, stream{c, f})
			continue
		}
		// A subscription at a shop also used for one-offs keeps an exact price.
		if s := modalAmount(c); len(s) < len(c) {
			if f, ok := accept(s, exactPrice, len(g)); ok {
				out = append(out, stream{s, f})
			}
		}
	}
	return out
}

// clusters groups payments whose amounts chain together within clusterGap;
// each cluster is in date order.
func clusters(g []payment) [][]payment {
	byAmt := append([]payment(nil), g...)
	sort.SliceStable(byAmt, func(i, j int) bool { return byAmt[i].amt < byAmt[j].amt })
	var out [][]payment
	for i, p := range byAmt {
		if prev := byAmt[max(i-1, 0)].amt; i == 0 || (float64(p.amt) > float64(prev)*(1+clusterGap) && p.amt-prev > clusterMin) {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], p)
	}
	for _, c := range out {
		sort.SliceStable(c, func(i, j int) bool { return c[i].day < c[j].day })
	}
	return out
}

// rejoinSteps joins clusters that follow one another in time when together
// they make one regular stream: a price step larger than clusterGap.
func rejoinSteps(cs [][]payment, groupSize int) [][]payment {
	for merged := true; merged; {
		merged = false
		sort.SliceStable(cs, func(i, j int) bool { return cs[i][0].day < cs[j][0].day })
		for i := 0; i < len(cs) && !merged; i++ {
			for j := i + 1; j < len(cs) && !merged; j++ {
				a, b := cs[i], cs[j]
				if a[len(a)-1].day >= b[0].day {
					continue
				}
				joined := append(append([]payment(nil), a...), b...)
				if _, ok := accept(joined, band, groupSize); ok {
					cs[i] = joined
					cs = append(cs[:j], cs[j+1:]...)
					merged = true
				}
			}
		}
	}
	return cs
}

// modalAmount returns the payments at the most common exact amount.
func modalAmount(c []payment) []payment {
	count := map[int64]int{}
	var best int64
	for _, p := range c {
		count[p.amt]++
		if count[p.amt] > count[best] || (count[p.amt] == count[best] && p.amt < best) {
			best = p.amt
		}
	}
	var out []payment
	for _, p := range c {
		if p.amt == best {
			out = append(out, p)
		}
	}
	return out
}

// accept fits every cadence to ps and returns the best that holds, after the
// checks on thin or picked-out evidence.
func accept(ps []payment, o origin, groupSize int) (fit, bool) {
	n := len(ps)
	if n < 2 {
		return fit{}, false
	}
	var f fit
	found := false
	for _, c := range cadences {
		if n < c.min {
			continue
		}
		if cf := fitCadence(ps, c); cf.holds() && (!found || cf.score < f.score) {
			f, found = cf, true
		}
	}
	if !found {
		return fit{}, false
	}
	isDD := ps[0].tx.Source == "DIRECT_DEBIT" || ps[0].tx.Source == "SEPA_DIRECT_DEBIT"
	variable := !isDD && variableAmounts(ps)
	switch {
	// Three payments a few weeks apart at varying amounts are as likely three
	// visits to a shop; a direct debit mandate is itself a standing arrangement.
	case n == 3 && f.c.months < 3 && !isDD && steps(ps) > 0:
		return fit{}, false
	// Two payments only count when they are all there is from that
	// counterparty, at a steady amount (or, a year apart, a renewal price).
	case n == 2 && (o != wholeGroup || groupSize != 2 || outsideBand(ps) || (f.c.months < 12 && steps(ps) > 0)):
		return fit{}, false
	// Picking a stream out of a counterparty's other payments by amount only
	// makes sense for a fixed price: random amounts would fall into a band by
	// chance.
	case o == band && exactChanges(ps) > 1 && exactChanges(ps)*6 > n:
		return fit{}, false
	// A stream picked out of a counterparty's other payments, or one whose
	// amount says nothing, has to be on schedule every time.
	case (o != wholeGroup || variable) && f.within < n:
		return fit{}, false
	// It also needs a long run: six payments, or four quarterly or annual ones.
	case (o == exactPrice || variable) && n < 6 && (f.c.months < 3 || n < 4):
		return fit{}, false
	}
	return f, true
}

// variableAmounts says whether the amount moves too often to be a price that
// changes now and then.
func variableAmounts(ps []payment) bool {
	s := steps(ps)
	return s > 2 && s*4 > len(ps)
}

// outsideBand says whether the amounts spread wider than one cluster.
func outsideBand(ps []payment) bool {
	lo, hi := ps[0].amt, ps[0].amt
	for _, p := range ps {
		lo, hi = min(lo, p.amt), max(hi, p.amt)
	}
	return float64(hi) > float64(lo)*(1+clusterGap)
}

// exactChanges counts consecutive payments of different amounts.
func exactChanges(ps []payment) int {
	n := 0
	for i := 1; i < len(ps); i++ {
		if ps[i].amt != ps[i-1].amt {
			n++
		}
	}
	return n
}

// steps counts consecutive payments whose amounts differ by stepMin or more.
func steps(ps []payment) int {
	n := 0
	for i := 1; i < len(ps); i++ {
		if changed(ps[i-1].amt, ps[i].amt) {
			n++
		}
	}
	return n
}

func changed(from, to int64) bool {
	return math.Abs(float64(to-from)) >= stepMin*float64(from)
}

// fit is a cadence fitted to a sequence of payments.
type fit struct {
	c      cadence
	anchor int // day of month (calendar cadences) or day-number offset (fixed)
	phase  int // month index modulo c.months (calendar cadences)
	slots  []int
	resid  []int
	n      int
	within int     // payments within tolerance of their scheduled date
	onePer int     // consecutive payments exactly one period apart
	score  float64 // mean distance from the schedule, in tolerances
}

func (f fit) holds() bool {
	return f.n >= f.c.min && f.within*5 >= 4*f.n && f.onePer*5 >= 4*(f.n-1)
}

func daysIn(mi int) int {
	return time.Date(mi/12, time.Month(mi%12+1)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// scheduled is the scheduled day number of month index mi for a day of month.
func scheduled(mi, anchor int) int {
	return dayNum(time.Date(mi/12, time.Month(mi%12+1), min(anchor, daysIn(mi)), 0, 0, 0, 0, time.UTC))
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// place returns the slot (period number) and the signed distance in days of
// a payment from its nearest scheduled date.
func place(p payment, c cadence, anchor, phase int) (slot, r int) {
	if c.days > 0 {
		slot = floorDiv(p.day-anchor+c.days/2, c.days)
		return slot, p.day - (anchor + slot*c.days)
	}
	m := c.months
	k0 := p.mi - ((p.mi-phase)%m+m)%m
	best := 0
	for i, k := range []int{k0 - m, k0, k0 + m} {
		d := p.day - scheduled(k, anchor)
		if i == 0 || absInt(d) < absInt(r) {
			r, best = d, k
		}
	}
	return floorDiv(best-phase, m), r
}

// fitCadence finds the anchor (day of month and month phase, or day offset)
// that puts the payments closest to their schedule.
func fitCadence(ps []payment, c cadence) fit {
	type cand struct{ anchor, phase int }
	var cands []cand
	if c.days > 0 {
		for o := 0; o < c.days; o++ {
			cands = append(cands, cand{o, 0})
		}
	} else {
		seen := map[int]bool{}
		for _, p := range ps {
			ph := p.mi % c.months
			if seen[ph] {
				continue
			}
			seen[ph] = true
			for a := 1; a <= 31; a++ {
				cands = append(cands, cand{a, ph})
			}
		}
	}
	// Most payments on schedule first, then closest to it.
	best, bestCost := cand{}, math.Inf(1)
	for _, cd := range cands {
		cost := 0.0
		for _, p := range ps {
			_, r := place(p, c, cd.anchor, cd.phase)
			if absInt(r) <= c.tol {
				cost += float64(absInt(r))
			} else {
				cost += 1000
			}
			if cost >= bestCost {
				break
			}
		}
		if cost < bestCost {
			best, bestCost = cd, cost
		}
	}
	f := fit{c: c, anchor: best.anchor, phase: best.phase, n: len(ps)}
	sum := 0
	for i, p := range ps {
		s, r := place(p, c, best.anchor, best.phase)
		f.slots, f.resid = append(f.slots, s), append(f.resid, r)
		if absInt(r) <= c.tol {
			f.within++
		}
		sum += absInt(r)
		if i > 0 && s-f.slots[i-1] == 1 {
			f.onePer++
		}
	}
	f.score = float64(sum) / float64(len(ps)) / float64(c.tol)
	return f
}

// next is the scheduled day number after the last payment.
func (f fit) next() int {
	s := f.slots[len(f.slots)-1] + 1
	if f.c.days > 0 {
		return f.anchor + s*f.c.days
	}
	return scheduled(f.phase+s*f.c.months, f.anchor)
}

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
		r.PriceChanges, since = priceChanges(ps, f.c, money)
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

	switch first := ps[0].day; {
	case float64(nowDay-f.next()) > 1.5*float64(f.c.tol):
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

// priceChanges finds lasting steps in the amount: a payment at least stepMin
// away from the established price that the following payment repeats. For
// quarterly and annual streams the latest payment counts without waiting a
// further quarter or year, unless it looks like a doubled catch-up. It also
// returns the index of the first payment at the current price.
func priceChanges(ps []payment, c cadence, money func(int64) starling.Money) ([]PriceChange, int) {
	var out []PriceChange
	level, since := ps[0].amt, 0
	for i := 1; i < len(ps); i++ {
		a := ps[i].amt
		if !changed(level, a) {
			continue
		}
		lasts := i+1 < len(ps) && !changed(a, ps[i+1].amt)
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
