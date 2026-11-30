package analysis

import (
	"sort"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// OwnerPayRow is what an owner was paid in one month or tax year, in one
// currency. Total is the gross pay: Salary + Dividends + Drawings + Unlabelled.
// Returned is money that moved the other way (an owner's loan to the company,
// or pay paid back), kept apart so a director's loan account can be reconciled;
// it is not netted off Total.
type OwnerPayRow struct {
	Label                                          string
	Salary, Dividends, Drawings, Unlabelled, Total starling.Money
	Count                                          int // gross payments
	Returned                                       starling.Money
	ReturnedCount                                  int
	Inferred                                       int  // payments that took their kind from their recurring stream
	Pending                                        int  // gross payments not yet settled
	Partial                                        bool // a tax-year row whose year the period cuts
}

// OwnerPaySummary is owner pay seen from one side: what the company paid out
// (business) or what the owner received (personal).
type OwnerPaySummary struct {
	Side string // business|personal
	// ByMonth and ByTaxYear are in date order. A tax year only partly inside
	// the period totals just the part inside it (and is marked Partial).
	ByMonth, ByTaxYear []OwnerPayRow
	// Unclassified are counterparties that look like the holder's own account
	// but were not recognised, so their money is missing from the totals.
	Unclassified []ledger.Suspect
}

// SummariseOwnerPay totals owner pay (salary, dividends and drawings) inside p
// by month and by UK tax year. From the business side the gross figure is
// money out to the owner; from the personal side, money in from the company.
// Money moving the other way is reported separately as Returned. holder is the
// account holder's name, used to find unclassified accounts of theirs.
//
// A payment's kind is the ledger's, which reads it from the spending category
// or reference. A payment with no signal is unlabelled; it takes the kind of
// its recurring stream when at least two thirds (by count) of the stream's labelled
// payments agree (counted in Inferred), and otherwise stays in Unlabelled.
// Labelled payments are never changed. Because streams are found in txns, the
// split depends on the history passed: give it at least 12 months before p so
// that streams are recognised.
func SummariseOwnerPay(txns []ledger.Txn, p Period, side string, holder string) OwnerPaySummary {
	dir := "IN"
	if side == "business" {
		dir = "OUT"
	}
	var gross, returned []ledger.Txn
	for _, t := range txns {
		if t.Class != ledger.OwnerPay || t.Amount.MinorUnits <= 0 {
			continue
		}
		if t.Direction == dir {
			gross = append(gross, t)
		} else {
			returned = append(returned, t)
		}
	}
	kinds := streamKinds(gross, dir, p.To)

	months, years := map[rowKey]*rowAcc{}, map[rowKey]*rowAcc{}
	acc := func(m map[rowKey]*rowAcc, label string, start time.Time, cur string) *OwnerPayRow {
		k := rowKey{label, cur}
		a := m[k]
		if a == nil {
			z := starling.Money{Currency: cur}
			a = &rowAcc{start: start, row: OwnerPayRow{Label: label, Salary: z, Dividends: z, Drawings: z, Unlabelled: z, Total: z, Returned: z}}
			m[k] = a
		}
		return &a.row
	}
	inPeriod := func(t ledger.Txn) (time.Time, bool) {
		l := localOf(t)
		return l, !l.Before(p.From) && l.Before(p.To)
	}
	for _, t := range gross {
		l, ok := inPeriod(t)
		if !ok {
			continue
		}
		k := kinds[t.UID]
		m, ty := month(l.Year(), l.Month()), TaxYear(l)
		for _, r := range []*OwnerPayRow{acc(months, m.Label, m.From, t.Amount.Currency), acc(years, ty.Label, ty.From, t.Amount.Currency)} {
			v := t.Amount.MinorUnits
			switch k.kind {
			case "salary":
				r.Salary.MinorUnits += v
			case "dividend":
				r.Dividends.MinorUnits += v
			case "drawings":
				r.Drawings.MinorUnits += v
			default:
				r.Unlabelled.MinorUnits += v
			}
			r.Total.MinorUnits += v
			r.Count++
			if k.inferred {
				r.Inferred++
			}
			if t.Pending {
				r.Pending++
			}
			r.Partial = r.Partial || (r.Label == ty.Label && (ty.From.Before(p.From) || ty.To.After(p.To)))
		}
	}
	for _, t := range returned {
		l, ok := inPeriod(t)
		if !ok {
			continue
		}
		m, ty := month(l.Year(), l.Month()), TaxYear(l)
		for _, r := range []*OwnerPayRow{acc(months, m.Label, m.From, t.Amount.Currency), acc(years, ty.Label, ty.From, t.Amount.Currency)} {
			r.Returned.MinorUnits += t.Amount.MinorUnits
			r.ReturnedCount++
			r.Partial = r.Partial || (r.Label == ty.Label && (ty.From.Before(p.From) || ty.To.After(p.To)))
		}
	}
	out := OwnerPaySummary{Side: side, ByMonth: rows(months), ByTaxYear: rows(years)}
	var inP []ledger.Txn
	for _, t := range txns {
		if _, ok := inPeriod(t); ok {
			inP = append(inP, t)
		}
	}
	out.Unclassified = ledger.SuspectOwn(inP, holder)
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

type kindOf struct {
	kind     string // salary|dividend|drawings, or "" for unlabelled
	inferred bool
}

// streamKinds gives each gross owner pay payment (in direction dir, "IN" or
// "OUT") its kind. Labelled payments keep theirs; an unlabelled one in a
// recurring stream takes the stream's kind when enough labelled payments agree.
func streamKinds(gross []ledger.Txn, dir string, now time.Time) map[string]kindOf {
	kinds := make(map[string]kindOf, len(gross))
	for _, t := range gross {
		kinds[t.UID] = kindOf{kind: t.OwnerPayKind}
	}
	for _, f := range findRecurring(gross, now, dir) {
		count, labelled := map[string]int{}, 0
		for _, p := range f.ps {
			if k := p.tx.OwnerPayKind; k != "" {
				count[k]++
				labelled++
			}
		}
		best := ""
		for k, c := range count {
			if c > count[best] || (c == count[best] && k < best) {
				best = k
			}
		}
		if labelled == 0 || count[best]*3 < 2*labelled {
			continue
		}
		for _, p := range f.ps {
			if p.tx.OwnerPayKind == "" {
				kinds[p.tx.UID] = kindOf{kind: best, inferred: true}
			}
		}
	}
	return kinds
}
