package analysis

import (
	"fmt"
	"sort"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// Finding is one unusual payment. Kind is large-for-merchant,
// large-for-category, first-time-merchant, possible-duplicate, fx-fee or
// price-rise. Related lists the UIDs of the payments that explain it (the
// first of a duplicate pair).
type Finding struct {
	Kind    string
	Txn     ledger.Txn
	Detail  string
	Related []string
}

const (
	duplicateWindow  = 10 * time.Minute
	firstTimeMinimum = 5000 // minor units: smaller one-off merchants are noise
	merchantMinPrior = 4
	categoryMinPrior = 10
	// A payment must be at least this big to count as large: a weekly shop that
	// runs three times its median is ordinary.
	largeMinimum     = 50000
	overallMinPrior  = 30   // a category with little history is judged against all spending
	duplicateMinimum = 1000 // two coffees in a row are not worth a warning
	// First-time merchants are only meaningful once there is this much history.
	firstTimeHistory = 30 * 24 * time.Hour
)

// FindUnusual finds payments in p that look wrong: much larger than usual for
// the merchant or category, a first sizeable payment to a merchant, a
// possible duplicate charge, a foreign currency fee, or a recurring price
// rise. txns are the transactions examined; history is what came before, and
// both are used to judge what is usual. Findings are ordered by time.
//
// A payment gets one finding. A duplicate wins over a large payment, which
// wins over a first-time merchant, which wins over an fx fee. Recurring
// streams are not judged as large or first-time (their price rises are
// reported from recurring). A duplicate whose money came back (a refund of the
// same amount from the same merchant afterwards) is not flagged.
func FindUnusual(txns []ledger.Txn, history []ledger.Txn, p Period, recurring []Recurring) []Finding {
	all := make([]ledger.Txn, 0, len(txns)+len(history))
	seen := map[string]bool{}
	for _, t := range append(append([]ledger.Txn{}, history...), txns...) {
		if seen[t.UID] || t.Class == ledger.Ignored {
			continue
		}
		seen[t.UID] = true
		all = append(all, t)
	}
	sort.SliceStable(all, func(i, j int) bool { return localOf(all[i]).Before(localOf(all[j])) })

	stream := map[string]bool{}
	for _, r := range recurring {
		stream[ledger.MerchantKey(r.Counterparty)] = true
	}

	merchants := map[string][]int{}  // merchant key -> indexes into all, in time order
	categories := map[string][]int{} // category -> indexes
	var every []int
	refunds := map[string][]int{} // merchant key -> refund indexes
	for i, t := range all {
		k := ledger.MerchantKey(t.CounterPartyName)
		switch {
		case isOutSpend(t):
			every = append(every, i)
			merchants[k] = append(merchants[k], i)
			categories[t.SpendingCategory] = append(categories[t.SpendingCategory], i)
		case t.Class == ledger.Refund && t.Direction == "IN":
			refunds[k] = append(refunds[k], i)
		}
	}
	earliest := time.Time{}
	if len(all) > 0 {
		earliest = localOf(all[0])
	}

	var out []Finding
	for i, t := range all {
		when := localOf(t)
		if !isOutSpend(t) || when.Before(p.From) || !when.Before(p.To) {
			continue
		}
		k := ledger.MerchantKey(t.CounterPartyName)
		if f, ok := duplicate(all, merchants[k], refunds[k], i); ok {
			out = append(out, f)
			continue
		}
		if !stream[k] && t.Status != "REFUNDED" { // money already back is not worth a look
			if f, ok := large(all, merchants[k], categories[t.SpendingCategory], every, i); ok {
				out = append(out, f)
				continue
			}
			if f, ok := firstTime(all, merchants[k], i, earliest); ok {
				out = append(out, f)
				continue
			}
		}
		if t.TotalFees.MinorUnits > 0 {
			out = append(out, Finding{Kind: "fx-fee", Txn: t, Detail: fmt.Sprintf("%s paid in %s with a %s card fee (%s charged)",
				t.CounterPartyName, t.SourceAmount.Currency, t.TotalFees, t.Amount)})
		}
	}
	for _, r := range recurring {
		for _, c := range r.PriceChanges {
			if c.Date.Before(p.From) || !c.Date.Before(p.To) {
				continue
			}
			f := Finding{Kind: "price-rise", Detail: fmt.Sprintf("%s went from %s to %s (%+.1f%%)", r.Counterparty, c.From, c.To, c.ChangePct)}
			f.Txn = changeTxn(all, r.Counterparty, c.Date)
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return localOf(out[i].Txn).Before(localOf(out[j].Txn)) })
	return out
}

func isOutSpend(t ledger.Txn) bool {
	return t.Class == ledger.Spending && t.Direction == "OUT"
}

// changeTxn finds the payment that carried a price change, or a stand-in
// holding just the counterparty and date.
func changeTxn(all []ledger.Txn, name string, date time.Time) ledger.Txn {
	k := ledger.MerchantKey(name)
	for _, t := range all {
		if t.Direction == "OUT" && ledger.MerchantKey(t.CounterPartyName) == k && localOf(t).Equal(date.In(london)) {
			return t
		}
	}
	t := ledger.Txn{Class: ledger.Spending, Local: date.In(london)}
	t.CounterPartyName, t.TransactionTime = name, date
	return t
}

func duplicate(all []ledger.Txn, same, refunds []int, i int) (Finding, bool) {
	t := all[i]
	if t.Pending || t.Status != "SETTLED" || t.Amount.MinorUnits < duplicateMinimum {
		return Finding{}, false
	}
	for _, j := range same {
		o := all[j]
		if j >= i || o.UID == t.UID || o.Pending || o.Status != "SETTLED" || o.Amount != t.Amount {
			continue
		}
		gap := t.TransactionTime.Sub(o.TransactionTime)
		if gap < 0 || gap > duplicateWindow {
			continue
		}
		for _, r := range refunds {
			if all[r].Amount == t.Amount && all[r].TransactionTime.After(t.TransactionTime) {
				return Finding{}, false
			}
		}
		return Finding{Kind: "possible-duplicate", Txn: t, Related: []string{o.UID},
			Detail: fmt.Sprintf("%s charged %s twice within %d minutes", t.CounterPartyName, t.Amount, int(gap.Minutes()))}, true
	}
	return Finding{}, false
}

// priorAmounts are the amounts in idx (time-ordered, GBP-comparable by
// currency) before position i, in the currency of all[i].
func priorAmounts(all []ledger.Txn, idx []int, i int) []int64 {
	var a []int64
	for _, j := range idx {
		if j < i && all[j].Amount.Currency == all[i].Amount.Currency {
			a = append(a, all[j].Amount.MinorUnits)
		}
	}
	return a
}

// threshold is max(3 x median, median + 4 x MAD).
func threshold(a []int64) int64 {
	med := median(a)
	dev := make([]int64, len(a))
	for i, v := range a {
		dev[i] = v - med
		if dev[i] < 0 {
			dev[i] = -dev[i]
		}
	}
	return max(3*med, med+4*median(dev))
}

func large(all []ledger.Txn, merchant, category, every []int, i int) (Finding, bool) {
	t := all[i]
	amt := t.Amount.MinorUnits
	if a := priorAmounts(all, merchant, i); len(a) >= merchantMinPrior {
		if th := threshold(a); amt > th && amt >= largeMinimum {
			return Finding{Kind: "large-for-merchant", Txn: t,
				Detail: fmt.Sprintf("%s paid %s; usually about %s", t.CounterPartyName, t.Amount, starling.Money{Currency: t.Amount.Currency, MinorUnits: median(a)})}, true
		}
	}
	label := t.SpendingCategory + " payment"
	a := priorAmounts(all, category, i)
	if len(a) < categoryMinPrior {
		a, label = priorAmounts(all, every, i), "payment"
		if len(a) < overallMinPrior {
			return Finding{}, false
		}
	}
	{
		if th := threshold(a); amt > th && amt >= largeMinimum {
			return Finding{Kind: "large-for-category", Txn: t,
				Detail: fmt.Sprintf("%s paid %s; the usual %s is about %s", t.CounterPartyName, t.Amount, label, starling.Money{Currency: t.Amount.Currency, MinorUnits: median(a)})}, true
		}
	}
	return Finding{}, false
}

func firstTime(all []ledger.Txn, merchant []int, i int, earliest time.Time) (Finding, bool) {
	t := all[i]
	if t.Amount.MinorUnits < firstTimeMinimum || t.Amount.Currency != "GBP" {
		return Finding{}, false
	}
	if localOf(t).Sub(earliest) < firstTimeHistory {
		return Finding{}, false // too little history to say it is new
	}
	for _, j := range merchant {
		if j != i {
			return Finding{}, false // seen before, or since: not a one-off
		}
	}
	return Finding{Kind: "first-time-merchant", Txn: t,
		Detail: fmt.Sprintf("first payment to %s, %s", t.CounterPartyName, t.Amount)}, true
}
