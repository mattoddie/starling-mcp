package analysis

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// Recurring is one recurring payment stream: a subscription, bill, standing
// order, salary or regular transfer. Typical, Last and YearlyCost are in the
// account's currency; PriceChanges are in the currency the price is set in,
// which for a foreign currency card payment is the source currency.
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

const (
	clusterGap = 0.15 // amounts within 15% of each other belong together,
	clusterMin = 50   // or within 50 minor units, so that pennies are not each a price
	stepMin    = 0.03 // a price change is a step of at least 3%
)

type payment struct {
	tx  ledger.Txn
	day int   // London calendar day number
	mi  int   // month index: year*12 + month-1
	amt int64 // what the account paid, in the account's currency

	// The price as the counterparty set it: the source amount of a foreign
	// currency payment, so that exchange rate drift is not a price change.
	price    int64
	priceCur string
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
// counterparty or a year apart at exactly one price with nothing else near it,
// and a stream picked out of a counterparty's other payments or with a freely
// varying amount must be on schedule every time. Foreign currency payments are
// compared at their source price, so exchange rate drift is not a price change.
//
// Limits: a two-payment annual stream picked out of a busy counterparty's other
// payments is found only at an identical price, so a renewal at a new price
// there is not detected (a renewal step is recognised only when the two
// payments are all that counterparty received). A lower first payment at the
// start of a stream that began during the history (a part-period charge or a
// one-month introductory price) is not reported as a price change.
//
// A stream has stopped when now is more than 1.5 tolerances past its next
// scheduled date; a weekly or fortnightly one only once it has missed two
// payments in a row. It is new when it began during the history (more than two
// periods after the earliest transaction in txns) and within the last year.
// Ignored transactions and refunds never count.
func FindRecurring(txns []ledger.Txn, now time.Time, direction string) []Recurring {
	found := findRecurring(txns, now, direction)
	out := make([]Recurring, len(found))
	for i, f := range found {
		out[i] = f.Recurring
	}
	return out
}

// foundStream is a described stream with the payments it was made from.
type foundStream struct {
	Recurring
	ps []payment
}

func findRecurring(txns []ledger.Txn, now time.Time, direction string) []foundStream {
	dir := strings.ToUpper(direction)
	if dir == "" {
		dir = "OUT"
	}
	out := []foundStream{}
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
		p := payment{tx: t, day: d, mi: l.Year()*12 + int(l.Month()) - 1, amt: t.Amount.MinorUnits, price: t.Amount.MinorUnits, priceCur: t.Amount.Currency}
		if src := t.SourceAmount; src.Currency != "" && src.Currency != t.Amount.Currency && src.MinorUnits > 0 {
			p.price, p.priceCur = src.MinorUnits, src.Currency
		}
		groups[k] = append(groups[k], p)
	}
	nowDay := dayNum(now.In(london))
	for _, k := range keys {
		g := groups[k]
		sort.SliceStable(g, func(i, j int) bool { return g[i].day < g[j].day })
		for _, s := range streamsOf(g) {
			out = append(out, foundStream{describe(s.ps, s.fit, nowDay, start), s.ps})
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
	annualPair               // a band of just two payments at one price
)

// streamsOf splits one counterparty's payments into recurring streams.
func streamsOf(g []payment) []stream {
	// Prices in different currencies are never one stream; the amount bands
	// below keep each currency apart.
	if oneCurrency(g) {
		if f, ok := accept(g, wholeGroup, len(g)); ok {
			return []stream{{g, f}}
		}
	}
	var out []stream
	for _, c := range rejoinSteps(clusters(g), len(g)) {
		// An annual charge at a counterparty also paid for other things: two
		// payments a year apart at exactly one price, nothing else near it.
		if len(c) == 2 && exactChanges(c) == 0 {
			if f, ok := accept(c, annualPair, len(g)); ok {
				out = append(out, stream{c, f})
			}
			continue
		}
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

// clusters groups payments whose prices chain together within clusterGap;
// each cluster is in date order.
func clusters(g []payment) [][]payment { return chain(g, clusterGap, clusterMin) }

// chain groups payments whose prices, in one currency, chain together within
// a fraction gap or an absolute minGap; each group is in date order.
func chain(g []payment, gap float64, minGap int64) [][]payment {
	byAmt := append([]payment(nil), g...)
	sort.SliceStable(byAmt, func(i, j int) bool {
		if byAmt[i].priceCur != byAmt[j].priceCur {
			return byAmt[i].priceCur < byAmt[j].priceCur
		}
		return byAmt[i].price < byAmt[j].price
	})
	var out [][]payment
	for i, p := range byAmt {
		prev := byAmt[max(i-1, 0)]
		if i == 0 || p.priceCur != prev.priceCur || (float64(p.price) > float64(prev.price)*(1+gap) && p.price-prev.price > minGap) {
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
				if a[len(a)-1].day >= b[0].day || a[0].priceCur != b[0].priceCur {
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

// modalAmount returns the payments at the most common exact price.
func modalAmount(c []payment) []payment {
	count := map[int64]int{}
	var best int64
	for _, p := range c {
		count[p.price]++
		if count[p.price] > count[best] || (count[p.price] == count[best] && p.price < best) {
			best = p.price
		}
	}
	var out []payment
	for _, p := range c {
		if p.price == best {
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
	// counterparty, at a steady amount or, a year apart, a renewal price up to
	// half as much again; or when they are a year apart at exactly one price
	// with no other payment near it.
	case n == 2 && !(o == wholeGroup && groupSize == 2 && (f.c.months == 12 && !outsideRatio(ps, renewalMax) || steps(ps) == 0)) &&
		!(o == annualPair && f.c.months == 12):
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

// renewalMax is the largest step between an annual pair's prices.
const renewalMax = 0.5

// oneCurrency says whether all prices are in one currency.
func oneCurrency(ps []payment) bool {
	for _, p := range ps {
		if p.priceCur != ps[0].priceCur {
			return false
		}
	}
	return true
}

// outsideRatio says whether the prices spread wider than a fraction of the lowest.
func outsideRatio(ps []payment, gap float64) bool {
	if !oneCurrency(ps) {
		return true
	}
	lo, hi := ps[0].price, ps[0].price
	for _, p := range ps {
		lo, hi = min(lo, p.price), max(hi, p.price)
	}
	return float64(hi) > float64(lo)*(1+gap)
}

// exactChanges counts consecutive payments of different amounts.
func exactChanges(ps []payment) int {
	n := 0
	for i := 1; i < len(ps); i++ {
		if ps[i].price != ps[i-1].price {
			n++
		}
	}
	return n
}

// steps counts consecutive payments whose prices differ by stepMin or more.
func steps(ps []payment) int {
	n := 0
	for i := 1; i < len(ps); i++ {
		if changed(ps[i-1].price, ps[i].price) {
			n++
		}
	}
	return n
}

func changed(from, to int64) bool {
	return math.Abs(float64(to-from)) >= stepMin*float64(from)
}
