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
						t.Logf("%s/%d %s: %q status %s, ended %v", p, seed, dir, r.Counterparty, r.Status, tr.Ended)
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
