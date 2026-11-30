package analysis

import (
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

func mny(cur string, v int64) starling.Money { return starling.Money{Currency: cur, MinorUnits: v} }

func tx(day int, class ledger.Class, dir, cur string, v int64, name, cat string) ledger.Txn {
	local := time.Date(2026, 3, day, 12, 0, 0, 0, london)
	return ledger.Txn{
		FeedItem: starling.FeedItem{
			Amount: mny(cur, v), Direction: dir, CounterPartyName: name,
			SpendingCategory: cat, TransactionTime: local.UTC(), Country: "GB",
		},
		Class: class, Local: local,
	}
}

var march = Period{Label: "March 2026", From: time.Date(2026, 3, 1, 0, 0, 0, 0, london), To: time.Date(2026, 4, 1, 0, 0, 0, 0, london)}

func find(t *testing.T, gs []Group, key string) Group {
	t.Helper()
	for _, g := range gs {
		if g.Key == key {
			return g
		}
	}
	t.Fatalf("no group %q in %+v", key, gs)
	return Group{}
}

func TestSummariseByCategory(t *testing.T) {
	txns := []ledger.Txn{
		tx(1, ledger.Spending, "OUT", "GBP", 1000, "TESCO", "GROCERIES"),
		tx(2, ledger.Spending, "OUT", "GBP", 2550, "ASDA", "GROCERIES"),
		tx(3, ledger.Spending, "OUT", "GBP", 1200, "PRET", "EATING_OUT"),
		tx(4, ledger.Spending, "OUT", "GBP", 99, "MYSTERY", ""),
		tx(5, ledger.Income, "IN", "GBP", 300000, "ACME LTD", "INCOME"),
		tx(6, ledger.Ignored, "OUT", "GBP", 7777, "DECLINED CO", "SHOPPING"),
		tx(31, ledger.Spending, "OUT", "GBP", 500, "TESCO", "GROCERIES"),
		// outside the period
		{FeedItem: starling.FeedItem{Amount: mny("GBP", 4242), Direction: "OUT", SpendingCategory: "CAR"}, Class: ledger.Spending, Local: time.Date(2026, 4, 1, 0, 0, 0, 0, london)},
	}
	txns[3].Pending = true
	s := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: "category"})
	if len(s.Currencies) != 1 {
		t.Fatalf("currencies: %+v", s.Currencies)
	}
	c := s.Currencies[0]
	if c.Out.MinorUnits != 5349 || c.In.MinorUnits != 300000 || c.Net.MinorUnits != 294651 {
		t.Errorf("out %v in %v net %v", c.Out, c.In, c.Net)
	}
	g := find(t, c.Groups, "GROCERIES")
	if g.Total.MinorUnits != 4050 || g.Count != 3 || g.Label != "Groceries" {
		t.Errorf("groceries: %+v", g)
	}
	if g := find(t, c.Groups, "NONE"); g.Total.MinorUnits != 99 || g.Label != "Uncategorised" {
		t.Errorf("none: %+v", g)
	}
	if c.Groups[0].Key != "GROCERIES" || c.Groups[1].Key != "EATING_OUT" {
		t.Errorf("order: %+v", c.Groups)
	}
	if s.Pending != 1 {
		t.Errorf("pending %d", s.Pending)
	}
	var ign *Exclusion
	for i := range s.Excluded {
		if s.Excluded[i].Count == 1 && s.Excluded[i].Total.MinorUnits == 7777 {
			ign = &s.Excluded[i]
		}
	}
	if ign == nil {
		t.Errorf("ignored not reported: %+v", s.Excluded)
	}
}

func TestRefundNetsAgainstMerchant(t *testing.T) {
	txns := []ledger.Txn{
		tx(2, ledger.Spending, "OUT", "GBP", 5000, "SHOPCO", "SHOPPING"),
		tx(9, ledger.Refund, "IN", "GBP", 2000, "SHOPCO", "SHOPPING"),
	}
	for _, by := range []string{"merchant", "category"} {
		c := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: by}).Currencies[0]
		if len(c.Groups) != 1 || c.Groups[0].Total.MinorUnits != 3000 || c.Groups[0].Count != 1 {
			t.Errorf("%s: %+v", by, c.Groups)
		}
		if c.Refunds.MinorUnits != 2000 || c.Out.MinorUnits != 5000 || c.Net.MinorUnits != -3000 {
			t.Errorf("%s: out %v refunds %v net %v", by, c.Out, c.Refunds, c.Net)
		}
	}
}

func TestMerchantGroupingNormalises(t *testing.T) {
	txns := []ledger.Txn{
		tx(1, ledger.Spending, "OUT", "GBP", 999, "SQ *STREAMFLIX", ""),
		tx(2, ledger.Spending, "OUT", "GBP", 999, "StreamFlix*1A2B3", ""),
		tx(3, ledger.Spending, "OUT", "GBP", 999, "StreamFlix", ""),
		tx(4, ledger.Spending, "OUT", "GBP", 999, "StreamFlix", ""),
	}
	c := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: "merchant"}).Currencies[0]
	if len(c.Groups) != 1 || c.Groups[0].Total.MinorUnits != 3996 || c.Groups[0].Label != "StreamFlix" {
		t.Errorf("%+v", c.Groups)
	}
}

func TestCurrenciesSeparate(t *testing.T) {
	txns := []ledger.Txn{
		tx(1, ledger.Spending, "OUT", "GBP", 1000, "A", "GROCERIES"),
		tx(2, ledger.Spending, "OUT", "EUR", 700, "B", "GROCERIES"),
		tx(3, ledger.Spending, "OUT", "EUR", 300, "C", "GROCERIES"),
	}
	s := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: "category"})
	if len(s.Currencies) != 2 || s.Currencies[0].Currency != "GBP" || s.Currencies[1].Currency != "EUR" {
		t.Fatalf("%+v", s.Currencies)
	}
	if s.Currencies[0].Out.MinorUnits != 1000 || s.Currencies[1].Out.MinorUnits != 1000 || s.Currencies[1].Out.Currency != "EUR" {
		t.Errorf("%+v", s.Currencies)
	}
	if g := s.Currencies[1].Groups[0]; g.Total != mny("EUR", 1000) {
		t.Errorf("%+v", g)
	}
}

func TestSynthMultiCurrency(t *testing.T) {
	p := Period{From: march.From.AddDate(0, -6, 0), To: march.To}
	g := synth.Generate(1, synth.Personal, p.From, p.To)
	var txns []ledger.Txn
	want := map[string]int64{}
	for _, items := range g.Feed {
		for _, it := range items {
			if it.Direction != "OUT" {
				continue
			}
			l := it.TransactionTime.In(london)
			txns = append(txns, ledger.Txn{FeedItem: it, Class: ledger.Spending, Local: l})
			if !l.Before(p.From) && l.Before(p.To) {
				want[it.Amount.Currency] += it.Amount.MinorUnits
			}
		}
	}
	txns = append(txns, tx(3, ledger.Spending, "OUT", "EUR", 500, "X", "TRAVEL"))
	want["EUR"] += 500
	s := Summarise(txns, nil, SummaryOptions{Period: p, GroupBy: "category", Top: 1000})
	if len(s.Currencies) < 2 {
		t.Fatalf("want GBP and EUR, got %+v", s.Currencies)
	}
	for _, c := range s.Currencies {
		var sum int64
		for _, g := range c.Groups {
			if g.Total.Currency != c.Currency {
				t.Fatalf("mixed currency in %s: %+v", c.Currency, g)
			}
			sum += g.Total.MinorUnits
		}
		if c.Out.MinorUnits != want[c.Currency] || sum != want[c.Currency] {
			t.Errorf("%s: out %d groups %d, input %d", c.Currency, c.Out.MinorUnits, sum, want[c.Currency])
		}
	}
}

func TestRefundedOriginalNetsToZero(t *testing.T) {
	orig := tx(2, ledger.Spending, "OUT", "GBP", 5000, "SHOPCO", "SHOPPING")
	orig.Status = "REFUNDED"
	c := Summarise([]ledger.Txn{orig, tx(9, ledger.Refund, "IN", "GBP", 5000, "SHOPCO", "SHOPPING")}, nil,
		SummaryOptions{Period: march, GroupBy: "merchant"}).Currencies[0]
	if len(c.Groups) != 1 || c.Groups[0].Total.MinorUnits != 0 || c.Net.MinorUnits != 0 {
		t.Errorf("%+v net %v", c.Groups, c.Net)
	}
}

func TestUnknownMerchantLabel(t *testing.T) {
	c := Summarise([]ledger.Txn{tx(2, ledger.Spending, "OUT", "GBP", 100, "", "")}, nil,
		SummaryOptions{Period: march, GroupBy: "merchant"}).Currencies[0]
	if c.Groups[0].Label != "Unknown" {
		t.Errorf("%+v", c.Groups)
	}
}

func TestIncludeInternalReconciles(t *testing.T) {
	txns := []ledger.Txn{
		tx(1, ledger.Spending, "OUT", "GBP", 1000, "A", "GROCERIES"),
		tx(2, ledger.Internal, "OUT", "GBP", 5000, "SAVINGS", ""),
	}
	c := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: "category", IncludeInternal: true}).Currencies[0]
	var sum int64
	for _, g := range c.Groups {
		sum += g.Total.MinorUnits
	}
	if sum != c.Out.MinorUnits || c.Out.MinorUnits != 6000 || len(c.Groups) != 2 {
		t.Errorf("groups %+v out %v", c.Groups, c.Out)
	}
}

func TestCompareMonthAndWeekAlign(t *testing.T) {
	d := func(y int, m time.Month, day int, v int64) ledger.Txn {
		l := time.Date(y, m, day, 12, 0, 0, 0, london)
		return ledger.Txn{FeedItem: starling.FeedItem{Amount: mny("GBP", v), Direction: "OUT"}, Class: ledger.Spending, Local: l}
	}
	q1 := Period{From: time.Date(2026, 1, 1, 0, 0, 0, 0, london), To: time.Date(2026, 4, 1, 0, 0, 0, 0, london)}
	cur := []ledger.Txn{d(2026, 1, 10, 200), d(2026, 2, 10, 300), d(2026, 3, 10, 150)}
	prev := []ledger.Txn{d(2025, 1, 12, 100), d(2025, 2, 12, 300), d(2025, 3, 12, 300)}
	c := Summarise(cur, prev, SummaryOptions{Period: q1, GroupBy: "month", Compare: "last-year"}).Currencies[0]
	if len(c.Groups) != 3 {
		t.Fatalf("month rows: %+v", c.Groups)
	}
	wantPrev := []int64{100, 300, 300}
	for i, g := range c.Groups {
		if g.Previous == nil || g.Previous.MinorUnits != wantPrev[i] {
			t.Errorf("month %d: %+v", i, g)
		}
	}
	if *c.Groups[0].ChangePct != 100 || *c.Groups[2].ChangePct != -50 {
		t.Errorf("change %v %v", *c.Groups[0].ChangePct, *c.Groups[2].ChangePct)
	}

	// Weeks: 2 weeks of March 2026 vs the previous 14 days.
	two := Period{From: time.Date(2026, 3, 2, 0, 0, 0, 0, london), To: time.Date(2026, 3, 16, 0, 0, 0, 0, london)}
	wcur := []ledger.Txn{d(2026, 3, 3, 400), d(2026, 3, 11, 200)}
	wprev := []ledger.Txn{d(2026, 2, 17, 100), d(2026, 2, 25, 200)}
	w := Summarise(wcur, wprev, SummaryOptions{Period: two, GroupBy: "week", Compare: "previous"}).Currencies[0]
	if len(w.Groups) != 2 || w.Groups[0].Key != "2026-03-02" || w.Groups[0].Previous.MinorUnits != 100 ||
		w.Groups[1].Previous.MinorUnits != 200 || *w.Groups[0].ChangePct != 300 {
		t.Errorf("week rows: %+v", w.Groups)
	}
}

func TestExcludedReported(t *testing.T) {
	txns := []ledger.Txn{
		tx(1, ledger.Spending, "OUT", "GBP", 1000, "A", "GROCERIES"),
		tx(2, ledger.Internal, "OUT", "GBP", 5000, "SAVINGS", ""),
		tx(3, ledger.Internal, "IN", "GBP", 1500, "SAVINGS", ""),
		tx(4, ledger.OwnerPay, "OUT", "GBP", 80000, "J SMITH", "DIRECTORS_WAGES"),
		tx(5, ledger.OwnerPay, "OUT", "GBP", 20000, "J SMITH", "DIVIDENDS"),
	}
	s := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: "category"})
	c := s.Currencies[0]
	if c.Out.MinorUnits != 1000 || c.Net.MinorUnits != -1000 {
		t.Errorf("totals include excluded items: %+v", c)
	}
	if c.Internal.MinorUnits != 6500 || c.OwnerPayOut.MinorUnits != 100000 || c.OwnerPayIn.MinorUnits != 0 {
		t.Errorf("fields: %+v", c)
	}
	got := map[string]Exclusion{}
	for _, e := range s.Excluded {
		got[e.What] = e
	}
	if e := got["Internal transfers out"]; e.Count != 1 || e.Total.MinorUnits != 5000 {
		t.Errorf("%+v", s.Excluded)
	}
	if e := got["Internal transfers in"]; e.Count != 1 || e.Total.MinorUnits != 1500 {
		t.Errorf("%+v", s.Excluded)
	}
	if e := got["Owner pay out (salary, dividends, drawings)"]; e.Count != 2 || e.Total.MinorUnits != 100000 {
		t.Errorf("%+v", s.Excluded)
	}
	with := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: "category", IncludeInternal: true})
	if wc := with.Currencies[0]; wc.Out.MinorUnits != 6000 || wc.In.MinorUnits != 1500 {
		t.Errorf("include internal: %+v", wc)
	}
	for _, e := range with.Excluded {
		if e.What == "Internal transfers out" {
			t.Errorf("internal still excluded: %+v", e)
		}
	}
}

func TestCompareLastYear(t *testing.T) {
	cur := []ledger.Txn{
		tx(1, ledger.Spending, "OUT", "GBP", 14000, "A", "GROCERIES"),
		tx(2, ledger.Spending, "OUT", "GBP", 100, "B", "CAR"),
	}
	lastYear := func(day int, v int64, cat string) ledger.Txn {
		l := time.Date(2025, 3, day, 12, 0, 0, 0, london)
		return ledger.Txn{FeedItem: starling.FeedItem{Amount: mny("GBP", v), Direction: "OUT", SpendingCategory: cat}, Class: ledger.Spending, Local: l}
	}
	prev := []ledger.Txn{lastYear(5, 10000, "GROCERIES"), lastYear(6, 2500, "FUEL")}
	s := Summarise(cur, prev, SummaryOptions{Period: march, GroupBy: "category", Compare: "last-year"})
	if s.Compared == nil || s.Compared.From.Year() != 2025 {
		t.Fatalf("compared %+v", s.Compared)
	}
	gs := s.Currencies[0].Groups
	g := find(t, gs, "GROCERIES")
	if g.Previous == nil || g.Previous.MinorUnits != 10000 || g.ChangePct == nil || *g.ChangePct != 40 {
		t.Errorf("%+v %v", g, g.ChangePct)
	}
	if car := find(t, gs, "CAR"); car.ChangePct != nil || car.Previous.MinorUnits != 0 {
		t.Errorf("zero previous must give nil change: %+v", car)
	}
	if fuel := find(t, gs, "FUEL"); fuel.Total.MinorUnits != 0 || *fuel.ChangePct != -100 {
		t.Errorf("category only in previous: %+v", fuel)
	}
	if none := Summarise(cur, prev, SummaryOptions{Period: march, GroupBy: "category"}); none.Compared != nil || none.Currencies[0].Groups[0].Previous != nil {
		t.Errorf("no compare requested: %+v", none)
	}
}

func TestTopFoldsRest(t *testing.T) {
	var txns []ledger.Txn
	for i, n := range []string{"A", "B", "C", "D"} {
		txns = append(txns, tx(1+i, ledger.Spending, "OUT", "GBP", int64(1000-i*100), n, ""))
	}
	c := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: "merchant", Top: 2}).Currencies[0]
	if len(c.Groups) != 3 || c.Groups[2].Label != "Everything else" || c.Groups[2].Total.MinorUnits != 1500 || c.Groups[2].Count != 2 {
		t.Errorf("%+v", c.Groups)
	}
}

func TestDirectionAndTimeGroups(t *testing.T) {
	txns := []ledger.Txn{
		tx(2, ledger.Spending, "OUT", "GBP", 1000, "A", "GROCERIES"), // Monday
		tx(4, ledger.Income, "IN", "GBP", 5000, "ACME", "INCOME"),    // Wednesday
	}
	in := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: "weekday", Direction: "in"}).Currencies[0]
	if len(in.Groups) != 1 || in.Groups[0].Label != "Wednesday" || in.Groups[0].Total.MinorUnits != 5000 {
		t.Errorf("%+v", in.Groups)
	}
	both := Summarise(txns, nil, SummaryOptions{Period: march, GroupBy: "week", Direction: "both"}).Currencies[0]
	if len(both.Groups) != 1 || both.Groups[0].Key != "2026-03-02" || both.Groups[0].Total.MinorUnits != 4000 {
		t.Errorf("%+v", both.Groups)
	}
}

func TestCategoryLabel(t *testing.T) {
	for in, want := range map[string]string{
		"EATING_OUT": "Eating out", "VAT": "VAT", "DIY": "DIY", "NONE": "Uncategorised",
		"OTHER": "Other", "GENERAL": "General", "PAYE_AND_NI": "PAYE and NI",
		"VAT_RETURN": "VAT return", "MAINTENANCE_AND_REPAIRS": "Maintenance and repairs", "": "Uncategorised",
	} {
		if got := CategoryLabel(in); got != want {
			t.Errorf("CategoryLabel(%q) = %q, want %q", in, got, want)
		}
	}
}
