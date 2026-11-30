package analysis

import (
	"sort"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// OwnerPayRow is what an owner was paid in one month or tax year, in one
// currency. Total is Salary + Dividends + Drawings.
type OwnerPayRow struct {
	Label                              string
	Salary, Dividends, Drawings, Total starling.Money
	Count                              int
}

// OwnerPaySummary is owner pay seen from one side: what the company paid out
// (business) or what the owner received (personal).
type OwnerPaySummary struct {
	Side string // business|personal
	// ByMonth and ByTaxYear are in date order. A tax year only partly inside
	// the period totals just the part inside it.
	ByMonth, ByTaxYear []OwnerPayRow
	// Unclassified are counterparties that look like the holder's own account
	// but were not recognised, so their money is missing from the totals.
	Unclassified []ledger.Suspect
}

// SummariseOwnerPay totals owner pay (salary, dividends and drawings) inside p
// by month and by UK tax year. From the business side it counts money out to
// the owner; from the personal side, money in from the company; money moving
// the other way (a repayment) is not pay and is left out. holder, if given, is
// the account holder's name, used to find unclassified accounts of theirs.
//
// The kind of a payment is the ledger's, resolved per recurring stream: the
// ledger can only read a kind from the category or reference, and a personal
// account often has neither, so one payment of a salary stream labelled
// "SALARY" settles the kind of the stream's blank-reference payments, which
// the ledger would otherwise call drawings. A stream with no salary or
// dividend label stays drawings.
func SummariseOwnerPay(txns []ledger.Txn, p Period, side string, holder ...string) OwnerPaySummary {
	dir := "IN"
	if side == "business" {
		dir = "OUT"
	}
	var owner []ledger.Txn
	for _, t := range txns {
		if t.Class == ledger.OwnerPay && t.Direction == dir && t.Amount.MinorUnits > 0 {
			owner = append(owner, t)
		}
	}
	kinds := streamKinds(owner, p.To)

	months, years := map[rowKey]*rowAcc{}, map[rowKey]*rowAcc{}
	bump := func(m map[rowKey]*rowAcc, label string, start time.Time, t ledger.Txn, kind string) {
		k := rowKey{label, t.Amount.Currency}
		a := m[k]
		if a == nil {
			z := starling.Money{Currency: k.cur}
			a = &rowAcc{start: start, row: OwnerPayRow{Label: label, Salary: z, Dividends: z, Drawings: z, Total: z}}
			m[k] = a
		}
		v := t.Amount.MinorUnits
		switch kind {
		case "salary":
			a.row.Salary.MinorUnits += v
		case "dividend":
			a.row.Dividends.MinorUnits += v
		default:
			a.row.Drawings.MinorUnits += v
		}
		a.row.Total.MinorUnits += v
		a.row.Count++
	}
	var inPeriod []ledger.Txn
	for _, t := range txns {
		if l := localOf(t); !l.Before(p.From) && l.Before(p.To) {
			inPeriod = append(inPeriod, t)
		}
	}
	for _, t := range owner {
		l := localOf(t)
		if l.Before(p.From) || !l.Before(p.To) {
			continue
		}
		kind := kinds[t.UID]
		m := month(l.Year(), l.Month())
		bump(months, m.Label, m.From, t, kind)
		ty := TaxYear(l)
		bump(years, ty.Label, ty.From, t, kind)
	}
	out := OwnerPaySummary{Side: side, ByMonth: rows(months), ByTaxYear: rows(years)}
	if len(holder) > 0 {
		out.Unclassified = ledger.SuspectOwn(inPeriod, holder[0])
	}
	return out
}

type rowKey struct{ label, cur string }

type rowAcc struct {
	start time.Time
	row   OwnerPayRow
}

// rows lists the accumulated rows in date order, then currency.
func rows(m map[rowKey]*rowAcc) []OwnerPayRow {
	accs := make([]*rowAcc, 0, len(m))
	for _, a := range m {
		accs = append(accs, a)
	}
	sort.Slice(accs, func(i, j int) bool {
		if !accs[i].start.Equal(accs[j].start) {
			return accs[i].start.Before(accs[j].start)
		}
		return accs[i].row.Total.Currency < accs[j].row.Total.Currency
	})
	out := make([]OwnerPayRow, len(accs))
	for i, a := range accs {
		out[i] = a.row
	}
	return out
}

// streamKinds gives each owner pay payment its kind, resolved per recurring
// stream (see SummariseOwnerPay); payments outside any stream keep the ledger's.
func streamKinds(owner []ledger.Txn, now time.Time) map[string]string {
	kinds := make(map[string]string, len(owner))
	for _, t := range owner {
		kinds[t.UID] = t.OwnerPayKind
	}
	dir := "in"
	if len(owner) > 0 && owner[0].Direction == "OUT" {
		dir = "out"
	}
	for _, f := range findRecurring(owner, now, dir) {
		count := map[string]int{}
		for _, p := range f.ps {
			if k := p.tx.OwnerPayKind; k != "" && k != "drawings" {
				count[k]++
			}
		}
		best := "drawings"
		for k, c := range count {
			if b := count[best]; c > b || (c == b && best != "drawings" && k < best) {
				best = k
			}
		}
		for _, p := range f.ps {
			kinds[p.tx.UID] = best
		}
	}
	return kinds
}
