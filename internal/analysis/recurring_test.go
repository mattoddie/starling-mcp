package analysis

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

// The synthetic histories are 18 months long and end on recurEnd, which is
// also "now".
var (
	recurEnd   = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	recurStart = recurEnd.AddDate(0, -18, 0)
)

// synthHistory classifies the main feed of a synthetic history the way the
// server would, with rules a user would configure: their own account
// elsewhere and their company's account.
func synthHistory(seed int64, p synth.Profile) (synth.Generated, []ledger.Txn) {
	g := synth.Generate(seed, p, recurStart, recurEnd)
	r := ledger.Rules{HolderType: "INDIVIDUAL", HolderName: g.HolderName, Spaces: map[string]string{}, OwnAccountUIDs: map[string]bool{},
		OwnAccounts:     []config.AccountMatch{{SortCode: "090909", AccountNumber: "12121212"}},
		CompanyAccounts: []config.AccountMatch{{SortCode: "010203", AccountNumber: "04050607"}}}
	if p == synth.Business {
		r.HolderType = "BUSINESS"
	}
	for _, sp := range g.Spaces {
		r.Spaces[sp.UID] = sp.Name
	}
	for _, a := range g.Accounts {
		r.OwnAccountUIDs[a.UID] = true
	}
	main := g.Accounts[0]
	return g, ledger.Classify(g.Feed[main.DefaultCategory], ledger.Account{UID: main.UID, Name: main.Name}, r)
}

// streamKey is the matching rule for scoring: a reported stream matches a
// Truth stream when their counterparties agree after normalisation
// (ledger.MerchantKey, which drops processor decoration and store numbers,
// plus dropping a trailing legal suffix "LTD") and their intervals are equal.
func streamKey(counterparty, interval string) string {
	return strings.TrimSuffix(ledger.MerchantKey(counterparty), " LTD") + "|" + interval
}

func TestSynthRecall(t *testing.T) {
	var truths, found, reported, falsePos, stopOK, stopN int
	for _, p := range []synth.Profile{synth.Personal, synth.Business} {
		for seed := int64(1); seed <= 5; seed++ {
			g, txns := synthHistory(seed, p)
			for _, dir := range []string{"out", "in"} {
				want := map[string]synth.TruthRecurring{}
				for _, tr := range g.Truth.Recurring {
					if strings.EqualFold(tr.Direction, dir) {
						want[streamKey(tr.Counterparty, tr.Interval)] = tr
					}
				}
				truths += len(want)
				got := FindRecurring(txns, recurEnd, dir)
				reported += len(got)
				matched := map[string]bool{}
				for _, r := range got {
					k := streamKey(r.Counterparty, r.Interval)
					tr, ok := want[k]
					if !ok || matched[k] {
						falsePos++
						t.Logf("%s/%d %s: false positive %q %s (%d payments, %s)", p, seed, dir, r.Counterparty, r.Interval, r.Count, r.Evidence)
						continue
					}
					matched[k] = true
					found++
					stopN++
					if tr.Ended == (r.Status == "stopped") {
						stopOK++
					} else {
						t.Errorf("%s/%d %s: %q status %s, ended %v", p, seed, dir, r.Counterparty, r.Status, tr.Ended)
					}
					// The stream is the right payments, not just the right name.
					if d := r.Count - len(tr.UIDs); d < -2 || d > 2 {
						t.Errorf("%s/%d %s: %q has %d payments, truth %d", p, seed, dir, r.Counterparty, r.Count, len(tr.UIDs))
					}
				}
				for k, tr := range want {
					if !matched[k] {
						t.Logf("%s/%d %s: missed %q %s (%d payments)", p, seed, dir, tr.Counterparty, tr.Interval, len(tr.UIDs))
					}
				}
			}
		}
	}
	recall := float64(found) / float64(truths)
	precision := float64(found) / float64(reported)
	t.Logf("recall %.3f (%d/%d), precision %.3f (%d false positives in %d reported), stopped agrees with Ended for %d/%d",
		recall, found, truths, precision, falsePos, reported, stopOK, stopN)
	if recall < 0.95 {
		t.Errorf("recall %.3f < 0.95", recall)
	}
	if !(precision >= 0.95) {
		t.Errorf("precision %.3f < 0.95", precision)
	}
}

// findStream returns the reported stream for a counterparty.
func findStream(t *testing.T, rs []Recurring, counterparty string) Recurring {
	t.Helper()
	for _, r := range rs {
		if ledger.MerchantKey(r.Counterparty) == ledger.MerchantKey(counterparty) {
			return r
		}
	}
	t.Fatalf("no stream for %q", counterparty)
	return Recurring{}
}

func truthStream(t *testing.T, g synth.Generated, counterparty string) synth.TruthRecurring {
	t.Helper()
	for _, tr := range g.Truth.Recurring {
		if tr.Counterparty == counterparty {
			return tr
		}
	}
	t.Fatalf("no truth stream %q", counterparty)
	return synth.TruthRecurring{}
}

func sameDay(a, b time.Time) bool {
	a, b = a.In(london), b.In(london)
	return a.Year() == b.Year() && a.YearDay() == b.YearDay()
}

func TestPriceRise(t *testing.T) {
	cases := []struct {
		p            synth.Profile
		counterparty string
	}{
		{synth.Personal, "StreamFlix"},        // card subscription
		{synth.Personal, "Brightvale Energy"}, // direct debit
		{synth.Business, "Ledgerly Accounting Software"},
	}
	for _, c := range cases {
		g, txns := synthHistory(1, c.p)
		tr := truthStream(t, g, c.counterparty)
		r := findStream(t, FindRecurring(txns, recurEnd, "out"), c.counterparty)
		if len(r.PriceChanges) != 1 {
			t.Errorf("%s: price changes %+v, want one", c.counterparty, r.PriceChanges)
			continue
		}
		pc := r.PriceChanges[0]
		from, to := tr.Amounts[0], tr.Amounts[len(tr.Amounts)-1]
		wantPct := float64(to-from) / float64(from) * 100
		if !sameDay(pc.Date, tr.PriceChangedAt) || pc.From.MinorUnits != from || pc.To.MinorUnits != to || math.Abs(pc.ChangePct-wantPct) > 0.05 {
			t.Errorf("%s: %+v, want %s %d->%d (%.1f%%)", c.counterparty, pc, tr.PriceChangedAt.In(london).Format("2006-01-02"), from, to, wantPct)
		}
		if r.Typical.MinorUnits != to || r.YearlyCost.MinorUnits != to*12 {
			t.Errorf("%s: typical %v yearly %v, want the new price", c.counterparty, r.Typical, r.YearlyCost)
		}
	}
	// A skipped payment collected double the next time is not a price change.
	g, txns := synthHistory(1, synth.Personal)
	gym := findStream(t, FindRecurring(txns, recurEnd, "out"), "Peakfit Gyms")
	if len(gym.PriceChanges) != 0 || gym.Typical.MinorUnits != truthStream(t, g, "Peakfit Gyms").Amounts[0] {
		t.Errorf("catch-up payment: %+v", gym)
	}
}

func TestStoppedAndNew(t *testing.T) {
	for _, c := range []struct {
		p                     synth.Profile
		stopped, new, ongoing string
	}{
		{synth.Personal, "Brightlearn Languages", "CloudVault Storage", "Hollin Building Society"},
		{synth.Business, "MailPilot", "TimeLedger Tracker", "Tillbrook Accountants"},
	} {
		_, txns := synthHistory(2, c.p)
		rs := FindRecurring(txns, recurEnd, "out")
		if r := findStream(t, rs, c.stopped); r.Status != "stopped" || r.Kind != "card" {
			t.Errorf("%s: %s %s, want stopped card", c.stopped, r.Status, r.Kind)
		}
		if r := findStream(t, rs, c.new); r.Status != "new" {
			t.Errorf("%s: %s, want new", c.new, r.Status)
		}
		if r := findStream(t, rs, c.ongoing); r.Status != "active" || r.Kind != "direct-debit" || r.Confidence != "high" {
			t.Errorf("%s: %s %s %s, want active high-confidence direct debit", c.ongoing, r.Status, r.Kind, r.Confidence)
		}
	}
}

func dd(name string, d time.Time, amt int64) ledger.Txn {
	local := time.Date(d.Year(), d.Month(), d.Day(), 3, 0, 0, 0, london)
	return ledger.Txn{FeedItem: starling.FeedItem{Direction: "OUT", Source: "DIRECT_DEBIT", CounterPartyType: "MERCHANT", CounterPartyName: name,
		Amount: mny("GBP", amt), SpendingCategory: "BILLS_AND_SERVICES", TransactionTime: local.UTC(), Status: "SETTLED"}, Class: ledger.Spending, Local: local}
}

// nextWorkingDay moves a weekend or England and Wales bank holiday forward.
func nextWorkingDay(d time.Time) time.Time {
	holidays := map[string]bool{"2025-12-25": true, "2025-12-26": true, "2026-01-01": true, "2026-04-03": true, "2026-04-06": true,
		"2026-05-04": true, "2026-05-25": true, "2026-08-31": true}
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday || holidays[d.Format("2006-01-02")] {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

func TestMonthEndAndHolidays(t *testing.T) {
	var txns []ledger.Txn
	for m := 0; m < 12; m++ {
		first := time.Date(2025, time.December+time.Month(m), 1, 0, 0, 0, 0, london)
		last := first.AddDate(0, 1, -1) // the 31st, or the 30th/28th in short months
		txns = append(txns, dd("ENDMONTH RENT", last, 95000))
		txns = append(txns, dd("HOLIDAY WATER", nextWorkingDay(first.AddDate(0, 0, 24)), 4210)) // the 25th, moved by Christmas and weekends
		txns = append(txns, dd("NEWYEAR GYM", nextWorkingDay(first), 3000))                     // the 1st, moved by New Year and weekends
	}
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, london)
	rs := FindRecurring(txns, now, "out")
	if len(rs) != 3 {
		t.Fatalf("got %d streams, want 3: %+v", len(rs), rs)
	}
	for _, r := range rs {
		if r.Interval != "monthly" || r.Confidence != "high" || r.Count != 12 || r.Status != "active" || len(r.PriceChanges) != 0 {
			t.Errorf("%s: %s %s, %d payments, %s, %v (%s)", r.Counterparty, r.Interval, r.Confidence, r.Count, r.Status, r.PriceChanges, r.Evidence)
		}
	}
	if r := findStream(t, rs, "ENDMONTH RENT"); !strings.Contains(r.Evidence, "monthly on the 31st") || !sameDay(r.NextExpected, time.Date(2026, 12, 31, 0, 0, 0, 0, london)) {
		t.Errorf("month end: %q next %v", r.Evidence, r.NextExpected)
	}
	if r := findStream(t, rs, "HOLIDAY WATER"); r.Typical != mny("GBP", 4210) || r.YearlyCost != mny("GBP", 4210*12) || r.Kind != "direct-debit" {
		t.Errorf("holiday-shifted: %+v", r)
	}
}

func TestTooLittleHistory(t *testing.T) {
	two := []ledger.Txn{dd("WEEKLY CO", time.Date(2026, 3, 2, 0, 0, 0, 0, london), 500), dd("WEEKLY CO", time.Date(2026, 3, 9, 0, 0, 0, 0, london), 500)}
	if rs := FindRecurring(two, time.Date(2026, 3, 12, 0, 0, 0, 0, london), "out"); len(rs) != 0 {
		t.Errorf("two weekly payments: %+v", rs)
	}
	for _, in := range [][]ledger.Txn{nil, {}} {
		if rs := FindRecurring(in, time.Now(), "out"); rs == nil || len(rs) != 0 {
			t.Errorf("empty input: %#v", rs)
		}
	}
}

func TestDecoysAndIgnored(t *testing.T) {
	// Three hits at roughly monthly spacing with varying amounts are a shop
	// visited three times, not a subscription; declined attempts never count.
	var txns []ledger.Txn
	for i, amt := range []int64{8200, 7400, 9100} {
		c := dd("ORRIN TYRES", time.Date(2026, 1, 10, 0, 0, 0, 0, london).AddDate(0, 0, 31*i), amt)
		c.Source = "MASTER_CARD"
		txns = append(txns, c)
	}
	for i := 0; i < 6; i++ {
		x := dd("DECLINED CO", time.Date(2026, 1, 5, 0, 0, 0, 0, london).AddDate(0, i, 0), 1000)
		x.Class = ledger.Ignored
		txns = append(txns, x)
	}
	if rs := FindRecurring(txns, time.Date(2026, 4, 1, 0, 0, 0, 0, london), "out"); len(rs) != 0 {
		t.Errorf("decoys reported: %+v", rs)
	}
}

func card(name string, d time.Time, amt int64) ledger.Txn {
	c := dd(name, d, amt)
	c.Source = "MASTER_CARD"
	return c
}

// monthly returns n dates on day of the month, starting in the given month.
func monthly(y int, m time.Month, day, n int) []time.Time {
	var out []time.Time
	for i := 0; i < n; i++ {
		out = append(out, time.Date(y, m+time.Month(i), day, 0, 0, 0, 0, london))
	}
	return out
}

func TestWeeklyStopsAfterTwoMisses(t *testing.T) {
	var txns []ledger.Txn
	d := time.Date(2026, 1, 1, 0, 0, 0, 0, london) // a Thursday
	for i := 0; i < 20; i++ {
		txns = append(txns, card("VEG BOX", d.AddDate(0, 0, 7*i), 1850))
	}
	// The last payment is on 14 May; 21 May and 28 May are the next two.
	for _, c := range []struct {
		now  time.Time
		want string
	}{
		{time.Date(2026, 5, 24, 12, 0, 0, 0, london), "active"},  // one missed week
		{time.Date(2026, 5, 31, 12, 0, 0, 0, london), "stopped"}, // two missed weeks
	} {
		rs := FindRecurring(txns, c.now, "out")
		if len(rs) != 1 || rs[0].Interval != "weekly" || rs[0].Status != c.want {
			t.Errorf("now %s: %+v, want one weekly stream %s", c.now.Format("2006-01-02"), rs, c.want)
		}
	}
}

// fx is a card payment priced in a foreign currency.
func fx(name string, d time.Time, gbp int64, cur string, price int64) ledger.Txn {
	c := card(name, d, gbp)
	c.SourceAmount = mny(cur, price)
	return c
}

// TestRealWorldCases covers situations the synthetic histories do not have.
func TestRealWorldCases(t *testing.T) {
	type want struct {
		counterparty, interval string
		count                  int
		typical                starling.Money
		changes                []PriceChange // compared on From, To and the date
	}
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, london) }
	now := day(2026, 12, 1)
	cases := []struct {
		name string
		txns func() []ledger.Txn
		now  time.Time
		want []want
	}{
		{"subscription plus ad-hoc purchases at the same merchant", func() (ts []ledger.Txn) {
			for _, d := range monthly(2025, 12, 5, 12) {
				ts = append(ts, card("SHOPMART", d, 899))
			}
			for i, a := range []int64{2350, 949, 4500, 1230, 799, 6720, 1899, 3150} {
				ts = append(ts, card("SHOPMART", day(2025, 12, 9).AddDate(0, 0, 41*i), a))
			}
			return ts
		}, now, []want{{"SHOPMART", "monthly", 12, mny("GBP", 899), nil}}},

		{"two subscriptions at one merchant at different prices", func() (ts []ledger.Txn) {
			for _, d := range monthly(2025, 12, 3, 12) {
				ts = append(ts, card("APPSTORE", d, 299), card("APPSTORE", d.AddDate(0, 0, 14), 1099))
			}
			return ts
		}, now, []want{{"APPSTORE", "monthly", 12, mny("GBP", 1099), nil}, {"APPSTORE", "monthly", 12, mny("GBP", 299), nil}}},

		{"annual charge at a busy merchant", func() []ledger.Txn {
			ts := []ledger.Txn{card("BOOKSHOP", day(2025, 3, 10), 9500), card("BOOKSHOP", day(2026, 3, 12), 9500)}
			for i, a := range []int64{1299, 2350, 799, 4500, 1650, 2999, 650, 3400} {
				ts = append(ts, card("BOOKSHOP", day(2025, 2, 3).AddDate(0, 0, 53*i), a))
			}
			return ts
		}, day(2026, 6, 1), []want{{"BOOKSHOP", "annual", 2, mny("GBP", 9500), nil}}},

		{"annual renewal 25% dearer", func() []ledger.Txn {
			return []ledger.Txn{dd("HOMESHIELD INSURANCE", day(2025, 4, 1), 40000), dd("HOMESHIELD INSURANCE", day(2026, 4, 1), 50000)}
		}, day(2026, 6, 1), []want{{"HOMESHIELD INSURANCE", "annual", 2, mny("GBP", 50000),
			[]PriceChange{{Date: day(2026, 4, 1), From: mny("GBP", 40000), To: mny("GBP", 50000)}}}}},

		{"foreign currency subscription with exchange rate drift", func() (ts []ledger.Txn) {
			for i, d := range monthly(2025, 12, 8, 12) {
				gbp := int64(math.Round(1600 * math.Pow(0.988, float64(i)))) // the pound strengthens 1.2% a month
				price := int64(1000)
				if i >= 6 {
					price = 1200
				}
				ts = append(ts, fx("CODETOOLS INC", d, gbp, "USD", 2000), fx("DESIGNAPP INC", d.AddDate(0, 0, 10), gbp*price/2000, "USD", price))
			}
			return ts
		}, now, []want{{"CODETOOLS INC", "monthly", 12, mny("GBP", 1497), nil}, // the median sterling amount
			{"DESIGNAPP INC", "monthly", 12, mny("GBP", 866),
				[]PriceChange{{Date: day(2026, 6, 18), From: mny("USD", 1000), To: mny("USD", 1200)}}}}},

		{"foreign currency subscription plus a sterling purchase at the same merchant", func() (ts []ledger.Txn) {
			for i, d := range monthly(2025, 12, 8, 12) {
				ts = append(ts, fx("CODETOOLS INC", d, int64(math.Round(1600*math.Pow(0.988, float64(i)))), "USD", 2000))
			}
			return append(ts, card("CODETOOLS INC", day(2026, 4, 20), 2500))
		}, now, []want{{"CODETOOLS INC", "monthly", 12, mny("GBP", 1497), nil}}},

		{"foreign currency subscription with one payment missing its source amount", func() (ts []ledger.Txn) {
			for i, d := range monthly(2025, 12, 8, 12) {
				x := fx("CODETOOLS INC", d, int64(math.Round(1600*math.Pow(0.988, float64(i)))), "USD", 2000)
				if i == 5 {
					x.SourceAmount = starling.Money{} // its price is unknown, so it is left out of the stream
				}
				ts = append(ts, x)
			}
			return ts
		}, now, []want{{"CODETOOLS INC", "monthly", 11, mny("GBP", 1488), nil}}},

		{"introductory price for three months", func() (ts []ledger.Txn) {
			for i, d := range monthly(2025, 12, 20, 12) {
				ts = append(ts, card("STREAMCO", d, map[bool]int64{true: 100, false: 999}[i < 3]))
			}
			return ts
		}, now, []want{{"STREAMCO", "monthly", 12, mny("GBP", 999),
			[]PriceChange{{Date: day(2026, 3, 20), From: mny("GBP", 100), To: mny("GBP", 999)}}}}},

		{"part-month first payment", func() []ledger.Txn {
			ts := []ledger.Txn{card("CORNER CAFE", day(2025, 3, 1), 350), card("GYMCO", day(2025, 6, 18), 1270)}
			for _, d := range monthly(2025, 7, 18, 11) {
				ts = append(ts, card("GYMCO", d, 3200))
			}
			return ts
		}, day(2026, 6, 1), []want{{"GYMCO", "monthly", 12, mny("GBP", 3200), nil}}},

		{"stream moving from one account to another", func() (ts []ledger.Txn) {
			for i, d := range monthly(2025, 12, 14, 12) {
				x := dd("WATERCO", d, 4210)
				x.Account = map[bool]string{true: "account-a", false: "account-b"}[i < 6]
				ts = append(ts, x)
			}
			return ts
		}, now, []want{{"WATERCO", "monthly", 12, mny("GBP", 4210), nil}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rs := FindRecurring(c.txns(), c.now, "out")
			if len(rs) != len(c.want) {
				t.Fatalf("got %d streams, want %d: %+v", len(rs), len(c.want), rs)
			}
			for i, w := range c.want {
				r := rs[i]
				if r.Counterparty != w.counterparty || r.Interval != w.interval || r.Count != w.count || r.Typical != w.typical || len(r.PriceChanges) != len(w.changes) {
					t.Errorf("stream %d: %s %s, %d payments, typical %v, changes %+v (%s); want %s %s, %d, %v, %d changes",
						i, r.Counterparty, r.Interval, r.Count, r.Typical, r.PriceChanges, r.Evidence, w.counterparty, w.interval, w.count, w.typical, len(w.changes))
					continue
				}
				for j, pc := range w.changes {
					got := r.PriceChanges[j]
					if !sameDay(got.Date, pc.Date) || got.From != pc.From || got.To != pc.To {
						t.Errorf("stream %d change %d: %+v, want %+v", i, j, got, pc)
					}
				}
				if w.interval == "annual" && r.Confidence != "low" {
					t.Errorf("annual pair confidence %s, want low", r.Confidence)
				}
			}
		})
	}
}
