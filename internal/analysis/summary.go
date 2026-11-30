package analysis

import (
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// SummaryOptions say what to summarise. GroupBy is one of category,
// merchant, month, week, weekday, country or space; Compare is "", "previous"
// or "last-year"; Direction is "out" (default), "in" or "both". With
// Direction "both" a group's total is signed: income and refunds positive,
// spending negative.
type SummaryOptions struct {
	Period          Period
	GroupBy         string
	Compare         string
	IncludeInternal bool
	Direction       string
	Top             int
}

// Group is one row of a breakdown. Total for spending is net of refunds at
// the same merchant or category; Count is the number of spending (or income)
// transactions, not refunds.
type Group struct {
	Key, Label string
	Total      starling.Money
	Count      int
	Previous   *starling.Money
	ChangePct  *float64
}

// CurrencySummary holds the totals for one currency; currencies are never mixed.
// Out is gross spending, Refunds money back for earlier spending, In income.
// Net is In + Refunds - Out. Owner pay and internal moves are reported in
// their own fields and left out of Net, unless IncludeInternal was set, in
// which case internal moves are added to In and Out.
type CurrencySummary struct {
	Currency                                            string
	Out, In, Refunds, OwnerPayOut, OwnerPayIn, Internal starling.Money
	Net                                                 starling.Money
	Groups                                              []Group
}

// Exclusion says what was left out of the totals and how much it came to.
type Exclusion struct {
	What  string
	Count int
	Total starling.Money
}

// Summary is the result of Summarise.
type Summary struct {
	Period     Period
	Compared   *Period
	Currencies []CurrencySummary
	Excluded   []Exclusion
	Pending    int // pending transactions included in the totals
}

type acc struct {
	label     string
	total     int64
	count     int
	spellings map[string]int
}

type curAcc struct {
	out, in, refunds, opOut, opIn, internal, internalOut, internalIn int64
	groups                                                           map[string]*acc
}

type exclAcc struct {
	count int
	total int64
}

// Summarise totals txns (and, when comparing, prev) over o.Period. Ignored
// transactions never count; internal moves and owner pay are reported apart.
func Summarise(txns []ledger.Txn, prev []ledger.Txn, o SummaryOptions) Summary {
	if o.Top <= 0 {
		o.Top = 15
	}
	if o.Direction == "" {
		o.Direction = "out"
	}
	s := Summary{Period: o.Period}
	cur, excl, pending := accumulate(txns, o, nil)
	s.Pending = pending

	var prevAcc map[string]*curAcc
	switch o.Compare {
	case "previous":
		p := Previous(o.Period)
		s.Compared = &p
	case "last-year":
		p := SameLastYear(o.Period)
		s.Compared = &p
	}
	if s.Compared != nil {
		po := o
		po.Period = *s.Compared
		prevAcc, _, _ = accumulate(prev, po, alignTo(o, *s.Compared))
	}

	curs := make([]string, 0, len(cur))
	for c := range cur {
		curs = append(curs, c)
	}
	sort.Slice(curs, func(i, j int) bool {
		if (curs[i] == "GBP") != (curs[j] == "GBP") {
			return curs[i] == "GBP"
		}
		return curs[i] < curs[j]
	})
	for _, c := range curs {
		a := cur[c]
		m := func(v int64) starling.Money { return starling.Money{Currency: c, MinorUnits: v} }
		cs := CurrencySummary{
			Currency: c, Out: m(a.out), In: m(a.in), Refunds: m(a.refunds),
			OwnerPayOut: m(a.opOut), OwnerPayIn: m(a.opIn), Internal: m(a.internal),
			Net: m(a.in + a.refunds - a.out),
		}
		var pg map[string]*acc
		if p := prevAcc[c]; p != nil {
			pg = p.groups
		}
		cs.Groups = buildGroups(c, a.groups, pg, s.Compared != nil, o)
		s.Currencies = append(s.Currencies, cs)
	}
	s.Excluded = exclusions(excl)
	return s
}

type exclKey struct {
	what, currency string
}

// alignTo maps a time in the comparison period to the equivalent position in
// the current period, so month and week rows line up by position and carry
// the current period's dates. Other groupings need no alignment.
func alignTo(cur SummaryOptions, prev Period) func(time.Time) time.Time {
	c := cur.Period
	switch cur.GroupBy {
	case "month":
		off := (c.From.Year()-prev.From.Year())*12 + int(c.From.Month()) - int(prev.From.Month())
		return func(t time.Time) time.Time {
			return time.Date(t.Year(), t.Month()+time.Month(off), 1, 12, 0, 0, 0, london)
		}
	case "week":
		return func(t time.Time) time.Time {
			idx := calendarDays(mondayOf(prev.From), mondayOf(t)) / 7
			return mondayOf(c.From).AddDate(0, 0, 7*idx).Add(12 * time.Hour)
		}
	}
	return nil
}

func accumulate(txns []ledger.Txn, o SummaryOptions, shift func(time.Time) time.Time) (map[string]*curAcc, map[exclKey]*exclAcc, int) {
	out := map[string]*curAcc{}
	excl := map[exclKey]*exclAcc{}
	pending := 0
	addExcl := func(what, cur string, v int64) {
		k := exclKey{what, cur}
		e := excl[k]
		if e == nil {
			e = &exclAcc{}
			excl[k] = e
		}
		e.count++
		e.total += v
	}
	for _, t := range txns {
		when := t.Local
		if when.IsZero() {
			when = t.TransactionTime.In(london)
		}
		if when.Before(o.Period.From) || !when.Before(o.Period.To) {
			continue
		}
		cur := t.Amount.Currency
		v := t.Amount.MinorUnits
		kw := when
		if shift != nil {
			kw = shift(when)
		}
		if t.Class == ledger.Ignored {
			addExcl("Ignored (declined, reversed, cancelled or upcoming)", cur, v)
			continue
		}
		a := out[cur]
		if a == nil {
			a = &curAcc{groups: map[string]*acc{}}
			out[cur] = a
		}
		if t.Pending {
			pending++
		}
		in := t.Direction == "IN"
		switch t.Class {
		case ledger.Spending:
			if in {
				a.out -= v
			} else {
				a.out += v
			}
			if o.Direction != "in" {
				a.add(t, kw, o, signedFor(o, in, v), 1)
			}
		case ledger.Refund:
			if in {
				a.refunds += v
			} else {
				a.refunds -= v
			}
			if o.Direction != "in" {
				a.add(t, kw, o, signedFor(o, in, v), 0)
			}
		case ledger.Income:
			if in {
				a.in += v
			} else {
				a.in -= v
			}
			if o.Direction != "out" {
				a.add(t, kw, o, signedFor(o, in, v), 1)
			}
		case ledger.OwnerPay:
			if in {
				a.opIn += v
				addExcl("Owner pay in (salary, dividends, drawings)", cur, v)
			} else {
				a.opOut += v
				addExcl("Owner pay out (salary, dividends, drawings)", cur, v)
			}
		case ledger.Internal:
			if in {
				a.internalIn += v
			} else {
				a.internalOut += v
			}
			a.internal += v
			if o.IncludeInternal {
				if in {
					a.in += v
				} else {
					a.out += v
				}
				if (o.Direction == "out" && !in) || (o.Direction == "in" && in) || o.Direction == "both" {
					a.add(t, kw, o, signedFor(o, in, v), 1)
				}
			} else if in {
				addExcl("Internal transfers in", cur, v)
			} else {
				addExcl("Internal transfers out", cur, v)
			}
		}
	}
	return out, excl, pending
}

// signedFor gives the amount a transaction contributes to its group: positive
// spending for the out view, positive income for the in view, and signed (money
// in positive) for the both view. v is the unsigned amount.
func signedFor(o SummaryOptions, in bool, v int64) int64 {
	if !in {
		v = -v
	}
	// v is now signed by direction: money in positive.
	if o.Direction == "both" {
		return v
	}
	if o.Direction == "out" {
		return -v // spending positive, refunds reduce it
	}
	return v
}

func (a *curAcc) add(t ledger.Txn, when time.Time, o SummaryOptions, amount int64, count int) {
	key, label := groupKey(t, when, o.GroupBy)
	if t.Class == ledger.Internal && o.GroupBy != "month" && o.GroupBy != "week" && o.GroupBy != "weekday" {
		key, label = "internal", "Moved between your accounts and spaces"
	}
	g := a.groups[key]
	if g == nil {
		g = &acc{label: label, spellings: map[string]int{}}
		a.groups[key] = g
	}
	g.total += amount
	g.count += count
	if o.GroupBy == "merchant" && t.CounterPartyName != "" && key != "internal" {
		g.spellings[t.CounterPartyName]++
	}
}

func groupKey(t ledger.Txn, when time.Time, by string) (string, string) {
	switch by {
	case "merchant":
		k := ledger.MerchantKey(t.CounterPartyName)
		if k == "" {
			return "UNKNOWN", "Unknown"
		}
		return k, t.CounterPartyName
	case "month":
		return when.Format("2006-01"), when.Format("January 2006")
	case "week":
		d := mondayOf(when)
		return d.Format("2006-01-02"), "Week of " + d.Format("2 Jan 2006")
	case "weekday":
		wd := (int(when.Weekday()) + 6) % 7 // Monday first
		return strconv.Itoa(wd + 1), when.Weekday().String()
	case "country":
		if t.Country == "" {
			return "UNKNOWN", "Unknown"
		}
		return t.Country, t.Country
	case "space":
		if t.Space == "" {
			return "MAIN", "Main account"
		}
		return t.Space, t.Space
	}
	c := t.SpendingCategory
	if c == "" {
		c = "NONE"
	}
	return c, CategoryLabel(c)
}

func buildGroups(cur string, groups, prev map[string]*acc, compare bool, o SummaryOptions) []Group {
	m := func(v int64) starling.Money { return starling.Money{Currency: cur, MinorUnits: v} }
	keys := map[string]bool{}
	for k := range groups {
		keys[k] = true
	}
	if compare {
		for k := range prev {
			keys[k] = true
		}
	}
	type row struct {
		key, label  string
		total, prev int64
		count       int
	}
	rows := make([]row, 0, len(keys))
	for k := range keys {
		r := row{key: k}
		if g := groups[k]; g != nil {
			r.total, r.count, r.label = g.total, g.count, g.label
			if o.GroupBy == "merchant" {
				r.label = commonSpelling(g.spellings, r.label)
			}
		}
		if g := prev[k]; g != nil {
			r.prev = g.total
			if r.label == "" {
				r.label = g.label
				if o.GroupBy == "merchant" {
					r.label = commonSpelling(g.spellings, r.label)
				}
			}
		}
		rows = append(rows, r)
	}
	chrono := o.GroupBy == "month" || o.GroupBy == "week" || o.GroupBy == "weekday"
	sort.Slice(rows, func(i, j int) bool {
		if chrono {
			return rows[i].key < rows[j].key
		}
		ai, aj := abs(rows[i].total), abs(rows[j].total)
		if ai != aj {
			return ai > aj
		}
		return rows[i].key < rows[j].key
	})
	if !chrono && len(rows) > o.Top {
		rest := row{key: "everything-else", label: "Everything else"}
		for _, r := range rows[o.Top:] {
			rest.total += r.total
			rest.prev += r.prev
			rest.count += r.count
		}
		rows = append(rows[:o.Top], rest)
	}
	out := make([]Group, 0, len(rows))
	for _, r := range rows {
		g := Group{Key: r.key, Label: r.label, Total: m(r.total), Count: r.count}
		if compare {
			p := m(r.prev)
			g.Previous = &p
			if r.prev != 0 {
				pct := round1(float64(r.total-r.prev) / math.Abs(float64(r.prev)) * 100)
				g.ChangePct = &pct
			}
		}
		out = append(out, g)
	}
	return out
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func round1(f float64) float64 { return math.Round(f*10) / 10 }

// commonSpelling picks the most frequent original spelling, ties broken
// alphabetically so output is stable.
func commonSpelling(sp map[string]int, fallback string) string {
	best, n := fallback, 0
	for s, c := range sp {
		if c > n || (c == n && s < best) {
			best, n = s, c
		}
	}
	return best
}

func exclusions(excl map[exclKey]*exclAcc) []Exclusion {
	keys := make([]exclKey, 0, len(excl))
	for k := range excl {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].what != keys[j].what {
			return keys[i].what < keys[j].what
		}
		return keys[i].currency < keys[j].currency
	})
	var out []Exclusion
	for _, k := range keys {
		e := excl[k]
		out = append(out, Exclusion{What: k.what, Count: e.count, Total: starling.Money{Currency: k.currency, MinorUnits: e.total}})
	}
	return out
}

func mondayOf(t time.Time) time.Time {
	for t.Weekday() != time.Monday {
		t = t.AddDate(0, 0, -1)
	}
	return t
}
