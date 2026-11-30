package analysis

import (
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/ledger"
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
	// The same payments seen from the wrong side are not owner pay received.
	if w := SummariseOwnerPay(txns, p, "personal", "J SMITH"); len(w.ByTaxYear) != 0 {
		t.Errorf("business payments counted as personal receipts: %+v", w.ByTaxYear)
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
