package analysis

import (
	"fmt"
	"math"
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
	// Severity ranks findings on one scale: log10(pounds at stake + 1) times
	// how unusual it is. Unusualness is the ratio of the amount to the
	// threshold it crossed (at most 10) for a large payment, and fixed for the
	// rest: duplicate 10, first-time-merchant 8 (or its large-for-category
	// ratio when higher), price-rise 5, fx-fee 1. A £10,000 new merchant
	// outranks a £1,899 one, which outranks a £120 spike at a café.
	Severity float64
}

const (
	maxUnusualness                                              = 10
	duplicateWeight, firstTimeWeight, priceRiseWeight, fxWeight = 10, 8, 5, 1
	duplicateWindow                                             = 10 * time.Minute
	duplicateMinimum                                            = 100 // minor units: only pennies-apart repeats of tiny amounts are ignored
	refundWindow                                                = 60 * 24 * time.Hour
	firstTimeMinimum                                            = 5000 // minor units of the account currency: smaller one-off merchants are noise
	merchantMinPrior                                            = 4
	categoryMinPrior                                            = 10
	// A payment must be at least this big to count as large: a coffee that runs
	// three times its median is ordinary.
	largeMinimum = 5000
	// A stream's own payments vary within this fraction of its typical amount.
	streamBand = 0.15
	// First-time merchants are only meaningful once there is this much history.
	firstTimeHistory = 30 * 24 * time.Hour
)

// FindUnusual finds payments in p that look wrong: much larger than usual for
// the merchant or category, a first sizeable payment to a merchant, a
// possible duplicate charge, a foreign currency fee, or a recurring price
// rise. txns are the transactions examined; history is what came before. Each
// payment is judged only against payments before it, so a finding never
// depends on the future. Findings are ordered by Severity, highest first (then
// by time); callers should cap how many they show.
//
// A payment gets one finding. A duplicate wins over a first-time merchant,
// which wins over a large payment (a big first payment to a new merchant is
// reported as the new merchant), which wins over an fx fee. Duplicates need
// both payments settled and at least one pound (minor units 100); a
// duplicate is not flagged when a refund of the same amount from the same
// merchant follows within 60 days (each refund covers one pair). A large
// payment must also be at least 5000 minor units and is not flagged when it
// lies within a recurring stream's own amount band (its typical amount +-15%).
// First-time merchants need 5000 minor units, no earlier payment to the
// merchant (other than small ones in the previous day, as in card testing) and at least 30 days of history. Amounts are in the account's
// currency. Large and first-time findings skip REFUNDED purchases. The refund
// check on duplicates is the one place later data (a refund after the
// payment) is used; everything else looks only at earlier payments.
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

	streams := map[string][]int64{} // merchant key -> typical amounts of its streams
	for _, r := range recurring {
		k := ledger.MerchantKey(r.Counterparty)
		streams[k] = append(streams[k], r.Typical.MinorUnits)
	}

	merchants := map[string][]int{}  // merchant key -> indexes into all, in time order
	categories := map[string][]int{} // category -> indexes
	refunds := map[string][]int{}    // merchant key -> refund indexes
	for i, t := range all {
		k := ledger.MerchantKey(t.CounterPartyName)
		switch {
		case isOutSpend(t):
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
	usedRefund := map[int]bool{}

	var out []Finding
	for i, t := range all {
		when := localOf(t)
		if !isOutSpend(t) || when.Before(p.From) || !when.Before(p.To) {
			continue
		}
		k := ledger.MerchantKey(t.CounterPartyName)
		if f, ok := duplicate(all, merchants[k], refunds[k], usedRefund, i); ok {
			out = append(out, f)
			continue
		}
		if t.Status != "REFUNDED" { // money already back is not worth a look
			if f, ok := firstTime(all, merchants[k], categories[t.SpendingCategory], i, earliest); ok {
				out = append(out, f)
				continue
			}
			if !inBand(streams[k], t.Amount.MinorUnits) {
				if f, ok := large(all, merchants[k], categories[t.SpendingCategory], i); ok {
					out = append(out, f)
					continue
				}
			}
		}
		if t.TotalFees.MinorUnits > 0 && t.SourceAmount.Currency != "" && t.SourceAmount.Currency != t.Amount.Currency {
			out = append(out, Finding{Kind: "fx-fee", Txn: t, Severity: severity(t.Amount.MinorUnits, fxWeight), Detail: fmt.Sprintf("%s paid in %s with a %s card fee (%s charged)",
				t.CounterPartyName, t.SourceAmount.Currency, t.TotalFees, t.Amount)})
		}
	}
	for _, r := range recurring {
		for _, c := range r.PriceChanges {
			if c.Date.Before(p.From) || !c.Date.Before(p.To) {
				continue
			}
			f := Finding{Kind: "price-rise", Severity: severity(c.To.MinorUnits, priceRiseWeight), Detail: fmt.Sprintf("%s went from %s to %s (%+.1f%%)", r.Counterparty, c.From, c.To, c.ChangePct)}
			f.Txn = changeTxn(all, r.Counterparty, c.Date)
			out = append(out, f)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity > out[j].Severity
		}
		return localOf(out[i].Txn).Before(localOf(out[j].Txn))
	})
	return out
}

// inBand says whether amt is within a stream's usual amounts.
// severity is log10(pounds + 1) x unusualness.
func severity(minor int64, unusualness float64) float64 {
	return math.Log10(float64(minor)/100+1) * unusualness
}

func ratio(amt, th int64) float64 {
	return math.Min(float64(amt)/float64(max(th, 1)), maxUnusualness)
}

func inBand(typical []int64, amt int64) bool {
	for _, ty := range typical {
		d := float64(ty) * streamBand
		if d < clusterMin {
			d = clusterMin
		}
		if math.Abs(float64(amt-ty)) <= d {
			return true
		}
	}
	return false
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

func duplicate(all []ledger.Txn, same, refunds []int, used map[int]bool, i int) (Finding, bool) {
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
			back := all[r].TransactionTime.Sub(t.TransactionTime)
			if !used[r] && all[r].Amount == t.Amount && back > 0 && back <= refundWindow {
				used[r] = true
				return Finding{}, false
			}
		}
		return Finding{Kind: "possible-duplicate", Txn: t, Severity: severity(t.Amount.MinorUnits, duplicateWeight), Related: []string{o.UID},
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

func large(all []ledger.Txn, merchant, category []int, i int) (Finding, bool) {
	t := all[i]
	amt := t.Amount.MinorUnits
	if amt < largeMinimum {
		return Finding{}, false
	}
	if a := priorAmounts(all, merchant, i); len(a) >= merchantMinPrior {
		if th := threshold(a); amt > th {
			return Finding{Kind: "large-for-merchant", Txn: t, Severity: severity(amt, ratio(amt, th)),
				Detail: fmt.Sprintf("%s paid %s; usually about %s", t.CounterPartyName, t.Amount, starling.Money{Currency: t.Amount.Currency, MinorUnits: median(a)})}, true
		}
	}
	if a := priorAmounts(all, category, i); len(a) >= categoryMinPrior {
		if th := threshold(a); amt > th {
			return Finding{Kind: "large-for-category", Txn: t, Severity: severity(amt, ratio(amt, th)),
				Detail: fmt.Sprintf("%s paid %s; the usual %s payment is about %s", t.CounterPartyName, t.Amount, t.SpendingCategory, starling.Money{Currency: t.Amount.Currency, MinorUnits: median(a)})}, true
		}
	}
	return Finding{}, false
}

func firstTime(all []ledger.Txn, merchant, category []int, i int, earliest time.Time) (Finding, bool) {
	t := all[i]
	if t.Amount.MinorUnits < firstTimeMinimum {
		return Finding{}, false
	}
	if localOf(t).Sub(earliest) < firstTimeHistory {
		return Finding{}, false // too little history to say it is new
	}
	var probes []string
	for _, j := range merchant {
		// An earlier payment to the merchant means it is not new, unless it is
		// card testing: small payments in the day before this one.
		o := all[j]
		if j >= i {
			continue
		}
		if o.Amount.MinorUnits >= firstTimeMinimum || t.TransactionTime.Sub(o.TransactionTime) > 24*time.Hour {
			return Finding{}, false
		}
		probes = append(probes, o.UID)
	}
	weight := float64(firstTimeWeight)
	if a := priorAmounts(all, category, i); len(a) >= categoryMinPrior {
		weight = math.Max(weight, ratio(t.Amount.MinorUnits, threshold(a)))
	}
	detail := fmt.Sprintf("first payment to %s, %s", t.CounterPartyName, t.Amount)
	if len(probes) > 0 {
		detail += fmt.Sprintf(" after %d small test payments", len(probes))
	}
	return Finding{Kind: "first-time-merchant", Txn: t, Related: probes, Severity: severity(t.Amount.MinorUnits, weight), Detail: detail}, true
}
