package analysis

import (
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
		{Counterparty: "J SMITH", Interval: "monthly", Typical: gbp(80000), Last: gbp(80000), NextExpected: ukd(2026, 12, 2), Kind: "standing-order", Status: "active", Class: ledger.Spending},
		{Counterparty: "Old Gym", Interval: "monthly", Typical: gbp(3000), Last: gbp(3000), NextExpected: ukd(2026, 12, 15), Kind: "direct-debit", Status: "active", Class: ledger.Spending},
		{Counterparty: "Netflix", Interval: "monthly", Typical: gbp(1000), Last: gbp(1000), NextExpected: ukd(2026, 12, 20), Kind: "card", Status: "stopped", Class: ledger.Spending},
		{Counterparty: "SMITH CONSULTING LTD", Interval: "monthly", Typical: gbp(250000), Last: gbp(250000), NextExpected: ukd(2026, 12, 25), Kind: "transfer", Status: "active", Class: ledger.OwnerPay},
	}
	res := UpcomingPayments(known, rec, nil, gbp(500000), from, to)
	if len(res.Items) != 2 {
		t.Fatalf("items = %+v, want the standing order and British Gas once each", res.Items)
	}
	so, dd := res.Items[0], res.Items[1]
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
	if len(res.Items) != 6 {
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
	rec := []Recurring{{Counterparty: "J SMITH", Interval: "monthly", Typical: gbp(45000), Last: gbp(45000), NextExpected: ukd(2026, 12, 5), Kind: "transfer", Status: "active"}}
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
