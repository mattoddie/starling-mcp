package analysis

import (
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

func gbp(p int64) starling.Money { return starling.Money{Currency: "GBP", MinorUnits: p} }

func ukd(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, london) }

func TestUpcomingNoDoubleCount(t *testing.T) {
	from, to := ukd(2026, 12, 1), ukd(2026, 12, 31)
	known := KnownPayments{
		Mandates: []starling.Mandate{
			{UID: "m1", Originator: "BRITISH GAS SERVICES LTD", Status: "LIVE"},
			{UID: "m2", Originator: "OLD GYM", Status: "CANCELLED", Cancelled: ukd(2026, 10, 1)},
		},
		StandingOrders: []starling.StandingOrder{{UID: "so1", Reference: "RENT", Amount: gbp(80000), Frequency: "MONTHLY", NextDate: ukd(2026, 12, 3)}},
		Upcoming:       map[string][]time.Time{"so1": {ukd(2026, 12, 3)}},
	}
	rec := []Recurring{
		{Counterparty: "British Gas", Interval: "monthly", Typical: gbp(6000), Last: gbp(6000), NextExpected: ukd(2026, 12, 10), Kind: "direct-debit", Status: "active", Class: ledger.Spending},
		{Counterparty: "J SMITH", Interval: "monthly", Typical: gbp(80000), Last: gbp(80000), NextExpected: ukd(2026, 12, 2), LastDate: ukd(2026, 11, 3), Kind: "standing-order", Status: "active", Class: ledger.Spending},
		{Counterparty: "Old Gym", Interval: "monthly", Typical: gbp(3000), Last: gbp(3000), NextExpected: ukd(2026, 12, 15), Kind: "direct-debit", Status: "active", Class: ledger.Spending},
		{Counterparty: "Netflix", Interval: "monthly", Typical: gbp(1000), Last: gbp(1000), NextExpected: ukd(2026, 12, 20), Kind: "card", Status: "stopped", Class: ledger.Spending},
		{Counterparty: "SMITH CONSULTING LTD", Interval: "monthly", Typical: gbp(250000), Last: gbp(250000), NextExpected: ukd(2026, 12, 25), Kind: "transfer", Status: "active", Class: ledger.OwnerPay},
	}
	res := UpcomingPayments(known, rec, nil, gbp(500000), from, to)
	// The owner pay stream is the company paying the director: a real outgoing.
	if len(res.Items) != 3 {
		t.Fatalf("items = %+v, want the standing order, British Gas and owner pay once each", res.Items)
	}
	so, dd, op := res.Items[0], res.Items[1], res.Items[2]
	if op.Counterparty != "SMITH CONSULTING LTD" || !strings.Contains(op.Basis, "owner pay") {
		t.Errorf("owner pay item = %+v", op)
	}
	if so.Kind != "standing-order" || so.Estimate || so.Amount != gbp(80000) || !so.Date.Equal(ukd(2026, 12, 3)) {
		t.Errorf("standing order item = %+v", so)
	}
	if dd.Kind != "direct-debit" || !dd.Estimate || dd.Counterparty != "British Gas" || dd.Amount != gbp(6000) {
		t.Errorf("direct debit item = %+v", dd)
	}
}

func TestUpcomingTotals(t *testing.T) {
	from, to := ukd(2026, 12, 1), ukd(2026, 12, 31)
	known := KnownPayments{
		StandingOrders: []starling.StandingOrder{{UID: "so1", PayeeName: "LANDLORD", Amount: gbp(100000), Frequency: "MONTHLY", NextDate: ukd(2026, 11, 28)}},
		Scheduled:      []starling.ScheduledPayment{{PayeeName: "WINDOW CLEANER", Amount: gbp(2000), NextDate: ukd(2026, 12, 12)}, {PayeeName: "LATER", Amount: gbp(999), NextDate: ukd(2027, 1, 2)}},
	}
	rec := []Recurring{
		{Counterparty: "Gym", Interval: "weekly", Typical: gbp(500), Last: gbp(500), NextExpected: ukd(2026, 12, 4), Kind: "card", Status: "active"},
	}
	inc := []IncomeStream{
		{Source: "A", Typical: gbp(100), NextExpected: ukd(2026, 12, 30)},
		{Source: "SMITH CONSULTING LTD", Typical: gbp(300000), NextExpected: ukd(2026, 12, 24), Kind: "owner-pay"},
		{Source: "Past", Typical: gbp(5), NextExpected: ukd(2026, 11, 1)},
	}
	res := UpcomingPayments(known, rec, inc, gbp(300000), from, to)
	// Monthly SO projected to 28 Dec; weekly gym on 4, 11, 18, 25 Dec.
	if len(res.Items) != 6 || len(res.Excluded) != 0 {
		t.Fatalf("items = %+v", res.Items)
	}
	want := int64(100000 + 2000 + 4*500)
	if res.Total != gbp(want) || res.BalanceAfter != gbp(300000-want) || res.BalanceNow != gbp(300000) {
		t.Errorf("total %v after %v", res.Total, res.BalanceAfter)
	}
	if res.NextIncome == nil || res.NextIncome.Source != "SMITH CONSULTING LTD" {
		t.Errorf("next income = %+v", res.NextIncome)
	}
	for i := 1; i < len(res.Items); i++ {
		if res.Items[i].Date.Before(res.Items[i-1].Date) {
			t.Errorf("items not in date order: %+v", res.Items)
		}
	}
}

func TestUpcomingStandingOrderMatchedByAmountAndDate(t *testing.T) {
	known := KnownPayments{
		StandingOrders: []starling.StandingOrder{{UID: "so1", Amount: gbp(45000), Frequency: "MONTHLY", NextDate: ukd(2026, 12, 6)}},
	}
	rec := []Recurring{{Counterparty: "J SMITH", Interval: "monthly", Typical: gbp(45000), Last: gbp(45000), NextExpected: ukd(2026, 12, 6), LastDate: ukd(2026, 11, 6), Kind: "transfer", Status: "active"}}
	res := UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	if len(res.Items) != 1 || res.Items[0].Estimate {
		t.Fatalf("items = %+v, want the exact standing order only", res.Items)
	}
	// A different amount is a different payment.
	rec[0].Typical, rec[0].Last = gbp(5000), gbp(5000)
	if res = UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31)); len(res.Items) != 2 {
		t.Fatalf("items = %+v, want both", res.Items)
	}
}

func rentStream(name string, pence int64, last, next time.Time) Recurring {
	return Recurring{Counterparty: name, Interval: "monthly", Typical: gbp(pence), Last: gbp(pence), LastDate: last, NextExpected: next, Kind: "transfer", Status: "active", Class: ledger.Spending}
}

func TestUpcomingDifferentPaymentNotMerged(t *testing.T) {
	// A 450.00 standing order and a different 450.00 stream a few days apart:
	// the stream pays on another day of the month, so it is a real second payment.
	known := KnownPayments{StandingOrders: []starling.StandingOrder{{UID: "so1", Amount: gbp(45000), Frequency: "MONTHLY", NextDate: ukd(2026, 12, 6)}}}
	rec := []Recurring{rentStream("J SMITH", 45000, ukd(2026, 11, 9), ukd(2026, 12, 9))}
	res := UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	if len(res.Items) != 2 || res.Total != gbp(90000) {
		t.Fatalf("items = %+v total %v, want both payments", res.Items, res.Total)
	}
}

func TestUpcomingChangedAmountMergedByName(t *testing.T) {
	// Rent rose from 450.00 to 480.00: the exact entry wins and the old stream is not also projected.
	known := KnownPayments{Scheduled: []starling.ScheduledPayment{{PayeeName: "J Smith", Amount: gbp(48000), NextDate: ukd(2026, 12, 6)}}}
	rec := []Recurring{rentStream("J SMITH", 45000, ukd(2026, 11, 6), ukd(2026, 12, 6))}
	res := UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	if len(res.Items) != 1 || res.Items[0].Amount != gbp(48000) || res.Items[0].Estimate {
		t.Fatalf("items = %+v", res.Items)
	}
	// By reference, for a standing order without a payee name.
	known = KnownPayments{StandingOrders: []starling.StandingOrder{{UID: "so1", Reference: "J SMITH", Amount: gbp(48000), Frequency: "MONTHLY", NextDate: ukd(2026, 12, 6)}}}
	res = UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	if len(res.Items) != 1 || res.Items[0].Amount != gbp(48000) {
		t.Fatalf("items = %+v", res.Items)
	}
}

func TestUpcomingOneToOneMerge(t *testing.T) {
	// Two identical standing orders and one matching stream: one stream cannot cover both.
	known := KnownPayments{StandingOrders: []starling.StandingOrder{
		{UID: "a", Amount: gbp(10000), Frequency: "MONTHLY", NextDate: ukd(2026, 12, 6)},
		{UID: "b", Amount: gbp(10000), Frequency: "MONTHLY", NextDate: ukd(2026, 12, 6)}}}
	rec := []Recurring{rentStream("X", 10000, ukd(2026, 11, 6), ukd(2026, 12, 6))}
	if res := UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31)); len(res.Items) != 2 {
		t.Fatalf("items = %+v", res.Items)
	}
	// Two identical streams and one standing order: only one stream is that order.
	known = KnownPayments{StandingOrders: known.StandingOrders[:1]}
	rec = append(rec, rentStream("Y", 10000, ukd(2026, 11, 6), ukd(2026, 12, 6)))
	if res := UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31)); len(res.Items) != 2 {
		t.Fatalf("items = %+v", res.Items)
	}
}

func TestUpcomingOverdueStream(t *testing.T) {
	rec := []Recurring{rentStream("Gym", 3000, ukd(2026, 11, 1), ukd(2026, 11, 29))}
	res := UpcomingPayments(KnownPayments{}, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	if len(res.Items) < 1 || !res.Items[0].Date.Equal(ukd(2026, 12, 1)) || !res.Items[0].Estimate || !strings.Contains(res.Items[0].Basis, "overdue (expected 2026-11-29)") {
		t.Fatalf("items = %+v", res.Items)
	}
	// Long overdue (more than an interval and tolerance): the stream has lapsed.
	rec[0].NextExpected = ukd(2026, 9, 1)
	rec[0].Interval = "monthly"
	res = UpcomingPayments(KnownPayments{}, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	for _, it := range res.Items {
		if strings.Contains(it.Basis, "overdue") {
			t.Errorf("lapsed stream reported overdue: %+v", it)
		}
	}
}

func TestUpcomingMandateWithoutStream(t *testing.T) {
	known := KnownPayments{Mandates: []starling.Mandate{
		{UID: "m1", Originator: "WATER CO", Status: "LIVE", LastPayment: &starling.MandatePayment{Date: ukd(2026, 11, 14), Amount: gbp(2500)}},
		{UID: "m2", Originator: "OLD GYM", Status: "CANCELLED", Cancelled: ukd(2026, 11, 20), LastPayment: &starling.MandatePayment{Date: ukd(2026, 11, 14), Amount: gbp(900)}},
		{UID: "m3", Originator: "BRITISH GAS", Status: "LIVE", LastPayment: &starling.MandatePayment{Date: ukd(2026, 11, 10), Amount: gbp(6000)}},
		{UID: "m4", Originator: "ANNUAL CLUB", Status: "LIVE", LastPayment: &starling.MandatePayment{Date: ukd(2026, 3, 10), Amount: gbp(7000)}},
	}}
	rec := []Recurring{{Counterparty: "British Gas", Interval: "monthly", Typical: gbp(6000), Last: gbp(6000), LastDate: ukd(2026, 11, 10), NextExpected: ukd(2026, 12, 10), Kind: "direct-debit", Status: "active"}}
	res := UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	if len(res.Items) != 2 {
		t.Fatalf("items = %+v", res.Items)
	}
	w := res.Items[0]
	res.Items = []Upcoming{res.Items[1], res.Items[0]}
	if res.Items[0].Counterparty != "WATER CO" || !res.Items[0].Date.Equal(ukd(2026, 12, 14)) || !res.Items[0].Estimate || res.Items[0].Basis == "" ||
		!strings.Contains(res.Items[0].Basis, "last direct debit payment") || res.Items[0].Kind != "direct-debit" || w.Counterparty != "British Gas" {
		t.Errorf("items = %+v", res.Items)
	}
}

func TestUpcomingInternalStreamAndExcludedCurrency(t *testing.T) {
	rec := []Recurring{
		{Counterparty: "Holiday space", Interval: "monthly", Typical: gbp(5000), Last: gbp(5000), LastDate: ukd(2026, 11, 5), NextExpected: ukd(2026, 12, 5), Kind: "transfer", Status: "active", Class: ledger.Internal},
		{Counterparty: "Refund Co", Interval: "monthly", Typical: gbp(700), Last: gbp(700), LastDate: ukd(2026, 11, 5), NextExpected: ukd(2026, 12, 5), Kind: "transfer", Status: "active", Class: ledger.Refund},
		{Counterparty: "Paris Gym", Interval: "monthly", Typical: starling.Money{Currency: "EUR", MinorUnits: 3000}, Last: starling.Money{Currency: "EUR", MinorUnits: 3000}, LastDate: ukd(2026, 11, 8), NextExpected: ukd(2026, 12, 8), Kind: "card", Status: "active"},
	}
	res := UpcomingPayments(KnownPayments{}, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	if len(res.Items) != 2 || res.Total != gbp(5000) || res.BalanceAfter != gbp(95000) {
		t.Fatalf("items = %+v total %v", res.Items, res.Total)
	}
	if len(res.Excluded) != 1 || res.Excluded[0] != (starling.Money{Currency: "EUR", MinorUnits: 3000}) {
		t.Errorf("excluded = %+v", res.Excluded)
	}
	if !strings.Contains(res.Items[0].Basis, "your space") {
		t.Errorf("basis = %q", res.Items[0].Basis)
	}
}

func TestUpcomingStandingOrderFrequencies(t *testing.T) {
	known := KnownPayments{StandingOrders: []starling.StandingOrder{
		{UID: "w", Reference: "W", Amount: gbp(100), Frequency: "WEEKLY", NextDate: ukd(2026, 11, 27)},
		{UID: "f", Reference: "F", Amount: gbp(1000), Frequency: "EVERY_TWO_WEEKS", NextDate: ukd(2026, 12, 4)},
	}}
	res := UpcomingPayments(known, nil, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	// Weekly: 4, 11, 18, 25 Dec; fortnightly: 4, 18 Dec.
	if len(res.Items) != 6 || res.Total != gbp(4*100+2*1000) {
		t.Fatalf("items = %+v total %v", res.Items, res.Total)
	}
}

func TestUpcomingLateVersusSkipped(t *testing.T) {
	from, to := ukd(2026, 12, 1), ukd(2026, 12, 31)
	// 3 days late: the overdue payment and the next one.
	rec := []Recurring{rentStream("Gym", 3000, ukd(2026, 10, 28), ukd(2026, 11, 28))}
	res := UpcomingPayments(KnownPayments{}, rec, nil, gbp(100000), from, to)
	if len(res.Items) != 2 || !res.Items[0].Date.Equal(from) || !strings.Contains(res.Items[0].Basis, "overdue (expected 2026-11-28)") || !res.Items[1].Date.Equal(ukd(2026, 12, 28)) {
		t.Fatalf("3 days late: items = %+v", res.Items)
	}
	// 20 days late: possibly skipped, so only the next occurrence, with a note.
	rec = []Recurring{rentStream("Gym", 3000, ukd(2026, 10, 11), ukd(2026, 11, 11))}
	res = UpcomingPayments(KnownPayments{}, rec, nil, gbp(100000), from, to)
	if len(res.Items) != 1 || !res.Items[0].Date.Equal(ukd(2026, 12, 11)) || !strings.Contains(res.Items[0].Basis, "last expected 2026-11-11 not seen") {
		t.Fatalf("20 days late: items = %+v", res.Items)
	}
	// The same for a mandate with no stream.
	for _, tc := range []struct {
		last    time.Time
		items   int
		overdue bool
	}{{ukd(2026, 10, 28), 2, true}, {ukd(2026, 10, 11), 1, false}} {
		known := KnownPayments{Mandates: []starling.Mandate{{Originator: "WATER CO", Status: "LIVE", LastPayment: &starling.MandatePayment{Date: tc.last, Amount: gbp(2500)}}}}
		res = UpcomingPayments(known, nil, nil, gbp(100000), from, to)
		if len(res.Items) != tc.items || strings.Contains(res.Items[0].Basis, "overdue") != tc.overdue ||
			(!tc.overdue && !strings.Contains(res.Items[0].Basis, "not seen")) {
			t.Errorf("mandate last %v: items = %+v", tc.last, res.Items)
		}
	}
}

func TestUpcomingScheduledPaymentReplacesOneOccurrence(t *testing.T) {
	known := KnownPayments{Scheduled: []starling.ScheduledPayment{{PayeeName: "J SMITH", Amount: gbp(8000), NextDate: ukd(2026, 12, 6)}}}
	rec := []Recurring{rentStream("J SMITH", 5000, ukd(2026, 11, 6), ukd(2026, 12, 6))}
	res := UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2027, 2, 28))
	if len(res.Items) != 3 {
		t.Fatalf("items = %+v", res.Items)
	}
	if res.Items[0].Amount != gbp(8000) || res.Items[0].Estimate || res.Items[1].Amount != gbp(5000) || !res.Items[1].Date.Equal(ukd(2027, 1, 6)) || res.Items[2].Amount != gbp(5000) {
		t.Errorf("items = %+v", res.Items)
	}
}

func TestUpcomingMonthEndClipped(t *testing.T) {
	// A standing order on the 31st pays on the 30th in November; the stream last paid on the 30th.
	known := KnownPayments{StandingOrders: []starling.StandingOrder{{UID: "so1", Amount: gbp(30000), Frequency: "MONTHLY", NextDate: ukd(2026, 12, 31)}}}
	rec := []Recurring{rentStream("LANDLORD", 30000, ukd(2026, 11, 30), ukd(2026, 12, 31))}
	res := UpcomingPayments(known, rec, nil, gbp(100000), ukd(2026, 12, 1), ukd(2026, 12, 31))
	if len(res.Items) != 1 || res.Items[0].Estimate {
		t.Fatalf("31st order vs 30th payment: items = %+v", res.Items)
	}
	// And the 28th of February against a 31st order.
	rec[0].LastDate = ukd(2027, 2, 28)
	known.StandingOrders[0].NextDate = ukd(2027, 3, 31)
	rec[0].NextExpected = ukd(2027, 3, 31)
	res = UpcomingPayments(known, rec, nil, gbp(100000), ukd(2027, 3, 1), ukd(2027, 3, 31))
	if len(res.Items) != 1 || res.Items[0].Estimate {
		t.Fatalf("31st order vs 28 Feb payment: items = %+v", res.Items)
	}
	// A payment on the 15th is not that order.
	rec[0].LastDate = ukd(2027, 2, 15)
	if res = UpcomingPayments(known, rec, nil, gbp(100000), ukd(2027, 3, 1), ukd(2027, 3, 31)); len(res.Items) != 2 {
		t.Fatalf("15th payment: items = %+v", res.Items)
	}
}

func TestNextPayday(t *testing.T) {
	from := ukd(2026, 12, 1)
	inc := []IncomeStream{
		{Source: "Retainer", Typical: gbp(900000), NextExpected: ukd(2026, 12, 5), Kind: "other", Confidence: "high"},
		{Source: "Salary late", Typical: gbp(300000), NextExpected: ukd(2026, 12, 28), Kind: "salary", Confidence: "high"},
		{Source: "Salary early", Typical: gbp(250000), NextExpected: ukd(2026, 12, 24), Kind: "salary", Confidence: "medium"},
		{Source: "Guess", Typical: gbp(100), NextExpected: ukd(2026, 12, 2), Kind: "owner-pay", Confidence: "low"},
		{Source: "Past", Typical: gbp(100), NextExpected: ukd(2026, 11, 20), Kind: "salary", Confidence: "high"},
	}
	if p := NextPayday(inc, from); p == nil || p.Source != "Salary late" {
		t.Errorf("largest pay-kind stream wins (3,000 on the 28th over 2,500 on the 24th): %+v", p)
	}
	side := []IncomeStream{
		{Source: "Side", Typical: gbp(40000), NextExpected: ukd(2026, 12, 5), Kind: "salary", Confidence: "high"},
		{Source: "Main", Typical: gbp(300000), NextExpected: ukd(2026, 12, 25), Kind: "salary", Confidence: "high"},
	}
	if p := NextPayday(side, from); p == nil || p.Source != "Main" {
		t.Errorf("a small side stream must not set payday: %+v", p)
	}
	if p := NextPayday(inc[:1], from); p == nil || p.Source != "Retainer" {
		t.Errorf("fallback to other kinds: %+v", p)
	}
	div := []IncomeStream{
		{Source: "Salary", Interval: "monthly", Typical: gbp(104800), NextExpected: ukd(2026, 12, 25), Kind: "owner-pay", Confidence: "high"},
		{Source: "Dividend", Interval: "quarterly", Typical: gbp(840000), NextExpected: ukd(2026, 12, 12), Kind: "owner-pay", Confidence: "high"},
	}
	if p := NextPayday(div, from); p == nil || p.Source != "Salary" {
		t.Errorf("monthly salary must beat a larger quarterly dividend: %+v", p)
	}
	if p := NextPayday(div[1:], from); p == nil || p.Source != "Dividend" {
		t.Errorf("a quarterly dividend alone is payday: %+v", p)
	}
	other := append([]IncomeStream{{Source: "Retainer", Interval: "monthly", Typical: gbp(900000), NextExpected: ukd(2026, 12, 3), Kind: "other", Confidence: "high"}}, div[1])
	if p := NextPayday(other, from); p == nil || p.Source != "Dividend" {
		t.Errorf("pay kinds come before other kinds even when infrequent: %+v", p)
	}
	tie := []IncomeStream{
		{Source: "Later", Typical: gbp(500), NextExpected: ukd(2026, 12, 26), Kind: "salary"},
		{Source: "Earlier", Typical: gbp(500), NextExpected: ukd(2026, 12, 24), Kind: "owner-pay"},
	}
	if p := NextPayday(tie, from); p == nil || p.Source != "Earlier" {
		t.Errorf("tie: %+v", p)
	}
	if p := NextPayday(inc[3:], from); p != nil {
		t.Errorf("low confidence and past streams must be ignored: %+v", p)
	}
}
