package analysis

import (
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

var synthFrom, synthTo = time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)

// classifiedSynth generates and classifies a synthetic history with realistic rules.
func classifiedSynth(p synth.Profile, seed int64) (synth.Generated, []ledger.Txn) {
	g := synth.Generate(seed, p, synthFrom, synthTo)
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
	var txns []ledger.Txn
	for _, items := range g.Feed {
		txns = append(txns, ledger.Classify(items, ledger.Account{UID: g.Accounts[0].UID, Name: g.Accounts[0].Name}, r)...)
	}
	return g, txns
}

// wantOwnerPay sums the answer key by tax year and kind (a dividend is the
// large quarterly payment; salary is the monthly one).
func wantOwnerPay(g synth.Generated) map[string]*OwnerPayRow {
	want := map[string]*OwnerPayRow{}
	for _, it := range g.Truth.OwnerPay {
		l := TaxYear(it.TransactionTime).Label
		r := want[l]
		if r == nil {
			r = &OwnerPayRow{Label: l}
			want[l] = r
		}
		r.Count++
		r.Total.MinorUnits += it.Amount.MinorUnits
		if it.Amount.MinorUnits >= 500000 {
			r.Dividends.MinorUnits += it.Amount.MinorUnits
		} else {
			r.Salary.MinorUnits += it.Amount.MinorUnits
		}
	}
	return want
}

func checkOwnerPay(t *testing.T, g synth.Generated, txns []ledger.Txn, side string) {
	t.Helper()
	got := SummariseOwnerPay(txns, Period{Label: "all", From: synthFrom, To: synthTo.AddDate(0, 0, 1)}, side, g.HolderName)
	want := wantOwnerPay(g)
	if got.Side != side || len(got.ByTaxYear) != len(want) {
		t.Fatalf("side %q, %d tax years, want %d: %+v", got.Side, len(got.ByTaxYear), len(want), got.ByTaxYear)
	}
	prev := ""
	for _, r := range got.ByTaxYear {
		w := want[r.Label]
		if w == nil {
			t.Fatalf("unexpected tax year %q", r.Label)
		}
		if r.Label < prev {
			t.Errorf("tax years out of order: %q after %q", r.Label, prev)
		}
		prev = r.Label
		if r.Salary.MinorUnits != w.Salary.MinorUnits || r.Dividends.MinorUnits != w.Dividends.MinorUnits ||
			r.Drawings.MinorUnits != 0 || r.Total.MinorUnits != w.Total.MinorUnits || r.Count != w.Count || r.Total.Currency != "GBP" {
			t.Errorf("%s: got %+v, want %+v", r.Label, r, *w)
		}
	}
	var months, n int
	for _, r := range got.ByMonth {
		months++
		n += r.Count
	}
	if n != len(g.Truth.OwnerPay) || months < 20 {
		t.Errorf("by month: %d rows, %d payments, want %d payments", months, n, len(g.Truth.OwnerPay))
	}
}

func TestOwnerPayTaxYears(t *testing.T) {
	for _, seed := range []int64{1, 2, 3} {
		g, txns := classifiedSynth(synth.Business, seed)
		checkOwnerPay(t, g, txns, "business")
	}
}

func TestOwnerPayPersonalSide(t *testing.T) {
	for _, seed := range []int64{1, 2, 3} {
		g, txns := classifiedSynth(synth.Personal, seed)
		checkOwnerPay(t, g, txns, "personal")
	}
}

func TestOwnerPayPeriodAndDirection(t *testing.T) {
	_, txns := classifiedSynth(synth.Business, 1)
	// One tax year's worth, in a narrower period: months stay inside it.
	p := taxYearStarting(2025)
	got := SummariseOwnerPay(txns, p, "business", "J SMITH")
	if len(got.ByTaxYear) != 1 || got.ByTaxYear[0].Label != "2025-26 tax year" || len(got.ByMonth) != 12 {
		t.Fatalf("%+v", got)
	}
	// The same payments seen from the wrong side are not gross pay received.
	w := SummariseOwnerPay(txns, p, "personal", "J SMITH")
	if len(w.ByTaxYear) != 1 || w.ByTaxYear[0].Total.MinorUnits != 0 || w.ByTaxYear[0].Count != 0 || w.ByTaxYear[0].ReturnedCount != 16 {
		t.Errorf("business payments counted as personal receipts: %+v", w.ByTaxYear)
	}
	if got.ByTaxYear[0].Partial || got.ByTaxYear[0].Inferred != 0 {
		t.Errorf("whole tax year flagged partial or inferred: %+v", got.ByTaxYear[0])
	}
	if cut := SummariseOwnerPay(txns, Period{From: day(2025, 6, 1), To: day(2025, 9, 1)}, "business", "J SMITH"); len(cut.ByTaxYear) != 1 || !cut.ByTaxYear[0].Partial {
		t.Errorf("a period inside a tax year should mark it partial: %+v", cut.ByTaxYear)
	}
}

func TestHolidays(t *testing.T) {
	for _, d := range []string{"2020-05-08", "2021-12-27", "2021-12-28", "2022-06-02", "2022-09-19", "2022-12-27", "2023-05-08", "2024-03-29", "2025-04-21", "2026-12-28", "2027-12-28", "2028-01-03", "2030-04-22"} {
		tm, _ := time.Parse("2006-01-02", d)
		if isWorkingDay(tm) {
			t.Errorf("%s should be a bank holiday", d)
		}
	}
	for _, d := range []string{"2020-05-04", "2022-05-30", "2025-12-24", "2026-01-02"} {
		tm, _ := time.Parse("2006-01-02", d)
		if !isWorkingDay(tm) {
			t.Errorf("%s should be a working day", d)
		}
	}
}

// ownerTxn is an owner pay payment on the 10th of month m (2025), kind as the ledger would label it.
func ownerTxn(uid string, m int, dir, kind string, pence int64) ledger.Txn {
	d := time.Date(2025, time.Month(m), 10, 8, 0, 0, 0, london)
	src := "FASTER_PAYMENTS_IN"
	if dir == "OUT" {
		src = "FASTER_PAYMENTS_OUT"
	}
	return ledger.Txn{FeedItem: starling.FeedItem{UID: uid, Direction: dir, Source: src, CounterPartyName: "SMITH CONSULTING LTD",
		CounterPartySortCode: "010203", CounterPartyAccountNumber: "04050607", Amount: mny("GBP", pence), TransactionTime: d.UTC(), Status: "SETTLED"},
		Class: ledger.OwnerPay, OwnerPayKind: kind, Local: d}
}

func ownerStream(kinds []string) []ledger.Txn {
	var out []ledger.Txn
	for i, k := range kinds {
		out = append(out, ownerTxn(string(rune('a'+i)), i+1, "IN", k, 100000))
	}
	return out
}

func yearRow(t *testing.T, txns []ledger.Txn, side string) OwnerPayRow {
	t.Helper()
	s := SummariseOwnerPay(txns, Period{From: day(2025, 1, 1), To: day(2026, 1, 1)}, side, "J SMITH")
	if len(s.ByTaxYear) < 1 {
		t.Fatal("no rows")
	}
	// All the payments are in one tax year when they fall in April to December; sum otherwise.
	var r OwnerPayRow
	r.Salary, r.Dividends, r.Drawings, r.Unlabelled, r.Total = mny("GBP", 0), mny("GBP", 0), mny("GBP", 0), mny("GBP", 0), mny("GBP", 0)
	for _, y := range s.ByTaxYear {
		r.Salary.MinorUnits += y.Salary.MinorUnits
		r.Dividends.MinorUnits += y.Dividends.MinorUnits
		r.Drawings.MinorUnits += y.Drawings.MinorUnits
		r.Unlabelled.MinorUnits += y.Unlabelled.MinorUnits
		r.Total.MinorUnits += y.Total.MinorUnits
		r.Count += y.Count
		r.Inferred += y.Inferred
	}
	return r
}

func TestOwnerPayKindResolution(t *testing.T) {
	// Explicit drawings stay drawings in a stream that is half salary; the unlabelled ones are not guessed.
	r := yearRow(t, ownerStream([]string{"salary", "drawings", "salary", "drawings", "", "salary", "drawings", ""}), "personal")
	if r.Salary.MinorUnits != 300000 || r.Drawings.MinorUnits != 300000 || r.Unlabelled.MinorUnits != 200000 || r.Inferred != 0 || r.Total.MinorUnits != 800000 {
		t.Errorf("mixed: %+v", r)
	}
	// A stream with no labels at all is entirely unlabelled.
	r = yearRow(t, ownerStream([]string{"", "", "", "", ""}), "personal")
	if r.Unlabelled.MinorUnits != 500000 || r.Salary.MinorUnits+r.Drawings.MinorUnits+r.Dividends.MinorUnits != 0 || r.Inferred != 0 {
		t.Errorf("none: %+v", r)
	}
	// Exactly two thirds of the labelled payments agree: the unlabelled take that kind.
	r = yearRow(t, ownerStream([]string{"salary", "salary", "drawings", "salary", "", "salary", "drawings", ""}), "personal")
	if r.Salary.MinorUnits != 600000 || r.Drawings.MinorUnits != 200000 || r.Unlabelled.MinorUnits != 0 || r.Inferred != 2 {
		t.Errorf("two thirds: %+v", r)
	}
	// Just under two thirds: not inferred.
	r = yearRow(t, ownerStream([]string{"salary", "salary", "drawings", "drawings", "salary", "", "", "dividend"}), "personal")
	if r.Unlabelled.MinorUnits != 200000 || r.Inferred != 0 {
		t.Errorf("under two thirds: %+v", r)
	}
}

func TestOwnerPayReturnedAndPending(t *testing.T) {
	for _, side := range []string{"business", "personal"} {
		gross, back := "OUT", "IN"
		if side == "personal" {
			gross, back = "IN", "OUT"
		}
		txns := []ledger.Txn{ownerTxn("g1", 5, gross, "salary", 200000), ownerTxn("g2", 5, gross, "dividend", 300000),
			ownerTxn("r1", 5, back, "", 70000), ownerTxn("r2", 6, back, "", 5000)}
		txns[1].Pending = true
		s := SummariseOwnerPay(txns, Period{From: day(2025, 4, 6), To: day(2026, 4, 6)}, side, "J SMITH")
		if len(s.ByTaxYear) != 1 || len(s.ByMonth) != 2 {
			t.Fatalf("%s: %+v", side, s)
		}
		y := s.ByTaxYear[0]
		if y.Total.MinorUnits != 500000 || y.Count != 2 || y.Pending != 1 || y.Returned.MinorUnits != 75000 || y.ReturnedCount != 2 || y.Partial {
			t.Errorf("%s year: %+v", side, y)
		}
		if m := s.ByMonth[1]; m.Count != 0 || m.Total.MinorUnits != 0 || m.Returned.MinorUnits != 5000 || m.ReturnedCount != 1 {
			t.Errorf("%s June: %+v", side, m)
		}
	}
}
