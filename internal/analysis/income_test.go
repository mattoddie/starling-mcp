package analysis

import (
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

func TestFindIncomeSynth(t *testing.T) {
	for _, seed := range []int64{1, 2, 3} {
		_, txns := classifiedSynth(synth.Personal, seed)
		var salary, dividend *IncomeStream
		inc := FindIncome(txns, synthTo)
		for i, s := range inc {
			switch s.Interval {
			case "monthly":
				if s.Kind == "owner-pay" {
					salary = &inc[i]
				}
			case "quarterly":
				if s.Kind == "owner-pay" {
					dividend = &inc[i]
				}
			}
		}
		if salary == nil || dividend == nil {
			t.Fatalf("seed %d: salary %v, dividend %v in %+v", seed, salary, dividend, inc)
		}
		if salary.PaydayRule != "25th, or the working day before" {
			t.Errorf("seed %d: payday rule %q", seed, salary.PaydayRule)
		}
		if salary.Typical.MinorUnits != 112500 || dividend.Typical.MinorUnits != 840000 {
			t.Errorf("seed %d: typical %v and %v", seed, salary.Typical, dividend.Typical)
		}
		if salary.Source == "" || salary.Confidence == "" || salary.Evidence == "" || salary.NextExpected.IsZero() || salary.LastDate.IsZero() {
			t.Errorf("seed %d: incomplete %+v", seed, salary)
		}
	}
}

func TestFindIncomeIgnoresSpendingAndInternal(t *testing.T) {
	var txns []ledger.Txn
	for m := 0; m < 6; m++ {
		d := time.Date(2026, time.Month(1+m), 28, 7, 0, 0, 0, london)
		in := ledger.Txn{FeedItem: starling.FeedItem{Direction: "IN", Source: "FASTER_PAYMENTS_IN", CounterPartyName: "ACME PAYROLL", Reference: "SALARY",
			Amount: mny("GBP", 250000), TransactionTime: d.UTC(), Status: "SETTLED"}, Class: ledger.Income, Local: d}
		txns = append(txns, in)
		mv := in
		mv.CounterPartyName, mv.Class = "MY SAVINGS", ledger.Internal
		txns = append(txns, mv)
	}
	got := FindIncome(txns, time.Date(2026, 7, 1, 0, 0, 0, 0, london))
	if len(got) != 1 || got[0].Source != "ACME PAYROLL" || got[0].Kind != "salary" {
		t.Fatalf("%+v", got)
	}
}

func TestPaydayRule(t *testing.T) {
	dates := func(f func(y int, m time.Month) time.Time, from time.Month, n int) []time.Time {
		var out []time.Time
		for i := 0; i < n; i++ {
			out = append(out, f(2025, from+time.Month(i)))
		}
		return out
	}
	d := func(day int) func(int, time.Month) time.Time {
		return func(y int, m time.Month) time.Time { return time.Date(y, m, day, 0, 0, 0, 0, london) }
	}
	lastWD := func(y int, m time.Month) time.Time {
		return onOrBeforeWorkingDay(time.Date(y, m+1, 0, 0, 0, 0, 0, london))
	}
	before25 := func(y int, m time.Month) time.Time {
		return onOrBeforeWorkingDay(time.Date(y, m, 25, 0, 0, 0, 0, london))
	}
	for _, tc := range []struct {
		name string
		ds   []time.Time
		want string
	}{
		{"fixed day", dates(d(10), 1, 6), "10th"},
		{"last working day", dates(lastWD, 1, 12), "last working day"},
		{"25th or before", dates(before25, 1, 12), "25th, or the working day before"},
		{"irregular", []time.Time{time.Date(2025, 1, 3, 0, 0, 0, 0, london), time.Date(2025, 2, 11, 0, 0, 0, 0, london), time.Date(2025, 3, 20, 0, 0, 0, 0, london)}, ""},
	} {
		if got := paydayRule(tc.ds); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
