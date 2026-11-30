package synth

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/starling"
)

var (
	testFrom = time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC)
	testTo   = time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	profiles = []Profile{Personal, Business}
)

func allItems(g Generated) map[string]starling.FeedItem {
	m := map[string]starling.FeedItem{}
	for _, items := range g.Feed {
		for _, it := range items {
			m[it.UID] = it
		}
	}
	return m
}

func TestDeterministic(t *testing.T) {
	for _, p := range profiles {
		a := Generate(42, p, testFrom, testTo)
		b := Generate(42, p, testFrom, testTo)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%s: same seed produced different output", p)
		}
		c := Generate(43, p, testFrom, testTo)
		if reflect.DeepEqual(a, c) {
			t.Fatalf("%s: different seeds produced identical output", p)
		}
	}
}

func TestTruthMatchesFeed(t *testing.T) {
	for _, p := range profiles {
		g := Generate(1, p, testFrom, testTo)
		items := allItems(g)
		check := func(what, uid string) {
			if _, ok := items[uid]; !ok {
				t.Errorf("%s: %s uid %q not in feed", p, what, uid)
			}
		}
		for _, r := range g.Truth.Recurring {
			if len(r.UIDs) == 0 || len(r.UIDs) != len(r.Amounts) {
				t.Errorf("%s: %s has %d uids and %d amounts", p, r.Counterparty, len(r.UIDs), len(r.Amounts))
			}
			for i, u := range r.UIDs {
				check("recurring "+r.Counterparty, u)
				if it := items[u]; i < len(r.Amounts) && it.Amount.MinorUnits != r.Amounts[i] {
					t.Errorf("%s: %s amount %d != truth %d", p, r.Counterparty, it.Amount.MinorUnits, r.Amounts[i])
				}
			}
		}
		for _, in := range g.Truth.Income {
			if len(in.UIDs) == 0 {
				t.Errorf("%s: income %s has no uids", p, in.Source)
			}
			for _, u := range in.UIDs {
				check("income", u)
			}
		}
		for _, it := range g.Truth.OwnerPay {
			got, ok := items[it.UID]
			if !ok || !reflect.DeepEqual(got, it) {
				t.Errorf("%s: owner pay %q missing or different in feed", p, it.UID)
			}
		}
		for name, uids := range map[string][]string{"internal": g.Truth.Internal, "refund": g.Truth.Refunds,
			"unusual": g.Truth.Unusual, "fx": g.Truth.FX, "ignored": g.Truth.Ignored} {
			for _, u := range uids {
				check(name, u)
			}
		}
		for _, ps := range g.Truth.PendingSettled {
			it, ok := items[ps.UID]
			if !ok || it.Status != "SETTLED" || it.Amount.MinorUnits != ps.SettledAmount || ps.AuthorisedAmount <= ps.SettledAmount {
				t.Errorf("%s: bad pending-settled entry %+v", p, ps)
			}
		}
		if len(g.Truth.Recurring) == 0 || len(g.Truth.Income) == 0 || len(g.Truth.OwnerPay) == 0 ||
			len(g.Truth.Internal) == 0 || len(g.Truth.Refunds) == 0 || len(g.Truth.Unusual) < 3 || len(g.Truth.FX) == 0 {
			t.Errorf("%s: truth is missing a section: %+v", p, g.Truth)
		}
	}
}

func TestShapes(t *testing.T) {
	for _, p := range profiles {
		g := Generate(7, p, testFrom, testTo)
		seen := map[string]bool{}
		n := 0
		for cat, items := range g.Feed {
			for _, it := range items {
				n++
				if seen[it.UID] {
					t.Fatalf("%s: duplicate uid %s", p, it.UID)
				}
				seen[it.UID] = true
				if it.CategoryUID != cat {
					t.Errorf("%s: item category %q in feed %q", p, it.CategoryUID, cat)
				}
				if !statuses[it.Status] || !directions[it.Direction] || !cpTypes[it.CounterPartyType] ||
					!sources[it.Source] || !subTypes[it.SourceSubType] || !categories[it.SpendingCategory] {
					t.Errorf("%s: value outside API enums: %+v", p, it)
				}
				if it.Source == "STANDING_ORDER" {
					t.Errorf("STANDING_ORDER is not a source")
				}
				if it.Amount.MinorUnits <= 0 || it.Amount.Currency == "" || it.SourceAmount.MinorUnits <= 0 || it.SourceAmount.Currency == "" {
					t.Errorf("%s: bad amounts: %+v", p, it)
				}
				future := it.Status == "UPCOMING" || it.Status == "UPCOMING_CANCELLED"
				if it.TransactionTime.Before(testFrom) || (future && (it.TransactionTime.Before(testTo) || it.TransactionTime.After(testTo.AddDate(0, 0, 14)))) ||
					(!future && !it.TransactionTime.Before(testTo)) {
					t.Errorf("%s: transaction time %v outside range", p, it.TransactionTime)
				}
				switch it.Status {
				case "SETTLED", "REFUNDED":
					if it.SettlementTime.IsZero() || it.SettlementTime.Before(it.TransactionTime) {
						t.Errorf("%s: settlement %v before transaction %v", p, it.SettlementTime, it.TransactionTime)
					}
					if !it.SettlementTime.Before(testTo) {
						t.Errorf("%s: settled item settles after the end of history", p)
					}
				default:
					if !it.SettlementTime.IsZero() {
						t.Errorf("%s: %s item has a settlement time", p, it.Status)
					}
				}
			}
		}
		if p == Personal && n < 60*24 {
			t.Errorf("personal history has only %d items", n)
		}
	}
}

func TestPersonalNoiseVolume(t *testing.T) {
	g := Generate(3, Personal, testFrom, testTo)
	cards := 0
	for _, it := range g.Feed[g.Accounts[0].DefaultCategory] {
		if it.Source == "MASTER_CARD" && it.Direction == "OUT" && it.TransactionTime.Month() == time.March && it.TransactionTime.Year() == 2025 {
			cards++
		}
	}
	if cards < 50 || cards > 90 {
		t.Errorf("March 2025 card payments = %d, want about 60 (plus recurring card charges)", cards)
	}
}

func TestPersonalRecurringTruth(t *testing.T) {
	g := Generate(5, Personal, testFrom, testTo)
	items := allItems(g)
	by := map[string]TruthRecurring{}
	for _, r := range g.Truth.Recurring {
		by[r.Counterparty+"/"+r.Interval] = r
	}
	need := func(k string) TruthRecurring {
		r, ok := by[k]
		if !ok {
			t.Fatalf("no recurring stream %s; have %v", k, keys(by))
		}
		return r
	}
	sf := need("StreamFlix/monthly")
	if sf.PriceChangedAt.IsZero() || sf.Amounts[0] >= sf.Amounts[len(sf.Amounts)-1] || sf.Ended {
		t.Errorf("StreamFlix price rise not recorded: %+v", sf)
	}
	if need("Brightlearn Languages/monthly").Ended != true {
		t.Error("ended subscription not marked ended")
	}
	if cl := need("CloudVault Storage/monthly"); len(cl.UIDs) < 6 || items[cl.UIDs[0]].TransactionTime.Before(testFrom.AddDate(0, 6, 0)) {
		t.Errorf("mid-history subscription starts too early or is too short")
	}
	need("TuneBox/monthly")
	need("Peakfit Gyms/monthly")
	need("Hollin Building Society/monthly")
	need("Corvane Home Insurance/annual")
	need("Greenfield Veg Box/weekly")
	need("J SMITH/monthly")
	ct := need("Wexbury Borough Council/monthly")
	if len(ct.UIDs) != 20 {
		t.Errorf("council tax has %d payments in 24 months, want 20", len(ct.UIDs))
	}
	for _, u := range ct.UIDs {
		if m := items[u].TransactionTime.In(london).Month(); m == time.February || m == time.March {
			t.Errorf("council tax paid in %s", m)
		}
	}
	// Salary lands on the 25th or the previous working day; dividends quarterly.
	if len(g.Truth.OwnerPay) == 0 {
		t.Fatal("no owner pay")
	}
	sal, div := 0, 0
	for _, it := range g.Truth.OwnerPay {
		if !strings.HasPrefix(it.CounterPartyName, "SMITH CONSULTING") || it.Source != "FASTER_PAYMENTS_IN" || it.Direction != "IN" {
			t.Errorf("owner pay shape: %+v", it)
		}
		d := it.TransactionTime.In(london)
		if it.Amount.MinorUnits >= 500000 {
			div++
			continue
		}
		sal++
		if d.Day() > 25 || d.Day() < 22 || !isWorkingDay(d) {
			t.Errorf("salary on %s", d.Format("Mon 2006-01-02"))
		}
	}
	if sal != 24 || div != 8 {
		t.Errorf("salary payments %d (want 24), dividends %d (want 8)", sal, div)
	}
	// Direct debits never land on weekends or bank holidays.
	for _, it := range items {
		if it.Source == "DIRECT_DEBIT" && !isWorkingDay(it.TransactionTime.In(london)) {
			t.Errorf("direct debit %s on non-working day %s", it.CounterPartyName, it.TransactionTime.In(london).Format("2006-01-02"))
		}
	}
	if len(g.Truth.Ignored) == 0 || len(g.Truth.PendingSettled) == 0 {
		t.Error("expected declined and pending-settled items")
	}
}

func TestBusinessTruth(t *testing.T) {
	g := Generate(5, Business, testFrom, testTo)
	var vat, ownerSal, ownerDiv int
	for _, r := range g.Truth.Recurring {
		if r.Counterparty == "HMRC VAT" {
			vat = len(r.UIDs)
			if r.Interval != "quarterly" {
				t.Errorf("VAT interval %s", r.Interval)
			}
		}
	}
	for _, it := range g.Truth.OwnerPay {
		if it.CounterPartyName != "J SMITH" || it.Direction != "OUT" {
			t.Errorf("owner pay shape: %+v", it)
		}
		switch it.SpendingCategory {
		case "DIRECTORS_WAGES":
			ownerSal++
		case "DIVIDENDS":
			ownerDiv++
		}
	}
	if vat < 7 || ownerSal != 24 || ownerDiv != 8 {
		t.Errorf("vat %d (want >=7), salary %d, dividends %d", vat, ownerSal, ownerDiv)
	}
	if len(g.SpaceCategories) != 1 || g.HolderName != "SMITH CONSULTING LTD" {
		t.Errorf("business spaces/holder: %v %q", g.SpaceCategories, g.HolderName)
	}
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
