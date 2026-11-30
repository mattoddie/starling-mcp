package analysis

import (
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

// DayBalance is the cleared balance at the end of a UK day.
type DayBalance struct {
	Date    time.Time
	Balance starling.Money
}

// BalanceHistory is the end-of-day balance for each day of a range.
type BalanceHistory struct {
	Days             []DayBalance
	Min, Max         DayBalance // the earliest day on a tie
	Average          starling.Money
	LowestDayOfMonth int // the day of the month with the lowest average balance
}

// notCleared are statuses that never moved money.
var notCleared = map[string]bool{
	"PENDING": true, "UPCOMING": true, "UPCOMING_CANCELLED": true, "DECLINED": true,
	"REVERSED": true, "ACCOUNT_CHECK": true, "RETRYING": true,
}

// ReconstructBalance rebuilds the end-of-day cleared balance for each UK day
// from from to to by walking back from current, today's cleared balance. Only
// settled transactions in the balance's currency count, on the day they
// settled. Transactions in a space's feed are left out because space money is
// not in the cleared balance; the main account's legs of moves to and from
// spaces are in the feed and do change it. Pass the main account's items and
// those of its spaces together if convenient: the spaces are filtered here.
func ReconstructBalance(current starling.Money, settled []ledger.Txn, from, to time.Time) BalanceHistory {
	fromD, toD := ukDay(from), ukDay(to)
	var h BalanceHistory
	if toD.Before(fromD) {
		return h
	}
	n := dayNum(toD) - dayNum(fromD) + 1
	delta := make([]int64, n) // net movement on each day of the range
	var after int64           // net movement after the range
	for _, t := range settled {
		if t.Pending || notCleared[t.Status] || t.Space != "" || t.Amount.Currency != current.Currency {
			continue
		}
		when := t.SettlementTime
		if when.IsZero() {
			when = t.TransactionTime
		}
		if when.IsZero() {
			when = t.Local
		}
		i := dayNum(ukDay(when)) - dayNum(fromD)
		amt := t.Amount.MinorUnits
		if t.Direction == "OUT" {
			amt = -amt
		}
		switch {
		case i >= n:
			after += amt
		case i >= 0:
			delta[i] += amt
		}
	}

	h.Days = make([]DayBalance, n)
	bal := current.MinorUnits - after
	for i := n - 1; i >= 0; i-- {
		h.Days[i] = DayBalance{Date: fromDayNum(dayNum(fromD) + i), Balance: starling.Money{Currency: current.Currency, MinorUnits: bal}}
		bal -= delta[i]
	}

	var sum int64
	domSum, domN := map[int]int64{}, map[int]int64{}
	for i, d := range h.Days {
		b := d.Balance.MinorUnits
		sum += b
		if i == 0 || b < h.Min.Balance.MinorUnits {
			h.Min = d
		}
		if i == 0 || b > h.Max.Balance.MinorUnits {
			h.Max = d
		}
		dom := d.Date.Day()
		domSum[dom] += b
		domN[dom]++
	}
	h.Average = starling.Money{Currency: current.Currency, MinorUnits: divRound(sum, int64(n))}
	for dom := 1; dom <= 31; dom++ {
		if domN[dom] == 0 {
			continue
		}
		if h.LowestDayOfMonth == 0 || domSum[dom]*domN[h.LowestDayOfMonth] < domSum[h.LowestDayOfMonth]*domN[dom] {
			h.LowestDayOfMonth = dom
		}
	}
	return h
}

// divRound divides rounding half away from zero.
func divRound(a, b int64) int64 {
	if a < 0 {
		return -((-a + b/2) / b)
	}
	return (a + b/2) / b
}
