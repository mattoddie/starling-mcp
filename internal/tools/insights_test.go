package tools

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/analysis"
	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/starling/starlingtest"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

// insightHolders serves one personal holder; mutate may change the generated history and the fixture.
func insightHolders(t *testing.T, profile synth.Profile, holderType string, mutate func(*synth.Generated, *starlingtest.Fixture)) *Holders {
	t.Helper()
	g := synth.Generate(1, profile, synthFrom, synthTo)
	f := fixtureFrom(g, holderType, "010203", "04050607", "account:read")
	if mutate != nil {
		mutate(&g, &f)
	}
	s := starlingtest.New(t, f)
	cfg := config.Starling{APIURL: s.URL, Timeout: 5 * time.Second, CacheTTL: time.Minute,
		Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}}}
	return newTestHolders(cfg)
}

func callJSON(t *testing.T, h *Holders, name string, args map[string]any, out any) string {
	t.Helper()
	text, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), name, args)
	if isErr {
		t.Fatalf("%s: %s", name, text)
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		t.Fatal(err, text)
	}
	return text
}

func TestSpendingSummaryMatchesAnalysis(t *testing.T) {
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", nil)
	ctx := context.Background()
	p, err := analysis.ParsePeriod("2026-06", testNow, config.MonthDay{})
	if err != nil {
		t.Fatal(err)
	}
	hold, _ := h.Get("")
	txns, _, err := hold.Txns(ctx, "", p.From, p.To)
	if err != nil {
		t.Fatal(err)
	}
	want := analysis.Summarise(txns, nil, analysis.SummaryOptions{Period: p, GroupBy: "category"})
	var out struct {
		Currencies []struct {
			Currency, Spending, Net string
			Groups                  []struct{ Key, Total string }
		}
		Excluded []struct{ What string }
		Note     string
	}
	callJSON(t, h, "starling_spending_summary", map[string]any{"period": "2026-06"}, &out)
	if len(out.Currencies) != len(want.Currencies) || len(out.Currencies) == 0 {
		t.Fatalf("currencies %+v", out.Currencies)
	}
	c, w := out.Currencies[0], want.Currencies[0]
	if c.Spending != money(w.Out) || c.Net != money(w.Net) || len(c.Groups) != len(w.Groups) || c.Groups[0].Total != money(w.Groups[0].Total) {
		t.Errorf("got %+v want %+v", c, w)
	}
	if len(out.Excluded) != len(want.Excluded) || out.Note != "" {
		t.Errorf("excluded %+v note %q", out.Excluded, out.Note)
	}
	var cmp struct {
		ComparedWith struct{ Label string }
		Currencies   []struct{ Groups []struct{ Previous string } }
	}
	callJSON(t, h, "starling_spending_summary", map[string]any{"period": "2026-06", "compare": "previous", "group_by": "merchant", "top": 3}, &cmp)
	if cmp.ComparedWith.Label == "" || cmp.Currencies[0].Groups[0].Previous == "" || len(cmp.Currencies[0].Groups) > 4 {
		t.Errorf("%+v", cmp)
	}
	if _, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_spending_summary", map[string]any{"group_by": "bogus"}); !isErr {
		t.Error("bad group_by accepted")
	}
}

func TestFindRecurringMatchesAnalysis(t *testing.T) {
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", nil)
	hold, _ := h.Get("")
	now := testNow
	today := ukToday(now)
	txns, _, err := hold.Txns(context.Background(), "", today.AddDate(0, 0, -548), today.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	want := analysis.FindRecurring(txns, now, "out")
	var out struct {
		Streams []struct {
			Counterparty, Interval, Typical, Status string
		}
		YearlyTotalActive map[string]string
	}
	callJSON(t, h, "starling_find_recurring", nil, &out)
	if len(out.Streams) != len(want) || len(want) < 5 {
		t.Fatalf("%d streams, want %d", len(out.Streams), len(want))
	}
	for i, r := range want {
		if out.Streams[i].Counterparty != r.Counterparty || out.Streams[i].Typical != money(r.Typical) {
			t.Errorf("stream %d: %+v vs %+v", i, out.Streams[i], r)
		}
	}
	if out.YearlyTotalActive["GBP"] == "" {
		t.Error("no yearly total")
	}
	var filtered struct {
		Streams  []struct{ Status string }
		Excluded []struct{ Count int }
	}
	callJSON(t, h, "starling_find_recurring", map[string]any{"status": "stopped"}, &filtered)
	for _, s := range filtered.Streams {
		if s.Status != "stopped" {
			t.Errorf("status %q", s.Status)
		}
	}
	if len(filtered.Streams) >= len(want) || len(filtered.Excluded) != 1 {
		t.Errorf("filter: %d streams, excluded %+v", len(filtered.Streams), filtered.Excluded)
	}
}

func TestIncomeAndOwnerPay(t *testing.T) {
	h, _ := testHolders(t, false)
	var inc struct {
		Streams    []struct{ Source, Kind, Typical string }
		NextPayday string
	}
	callJSON(t, h, "starling_income", nil, &inc)
	if len(inc.Streams) == 0 || inc.NextPayday == "" {
		t.Fatalf("%+v", inc)
	}
	var op struct {
		Side      string
		ByTaxYear []struct{ Label, Total string }
		ByMonth   []struct{ Label, Total string }
	}
	callJSON(t, h, "starling_owner_pay", map[string]any{"period": "2026-01-01..2026-06-30"}, &op)
	if op.Side != "personal" || len(op.ByMonth) < 5 || len(op.ByTaxYear) == 0 {
		t.Errorf("%+v", op)
	}
	callJSON(t, h, "starling_owner_pay", map[string]any{"holder": "ltd", "period": "2026-01-01..2026-06-30"}, &op)
	if op.Side != "business" {
		t.Errorf("side %q", op.Side)
	}
}

func TestBalanceHistory(t *testing.T) {
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", nil)
	var out struct {
		Accounts []struct {
			ClearedBalanceNow, Average string
			Days                       int
			Lowest, Highest            struct{ Date, Balance string }
			Points                     []struct{ Date, Balance string }
		}
	}
	callJSON(t, h, "starling_balance_history", map[string]any{"period": "last-90-days"}, &out)
	if len(out.Accounts) == 0 {
		t.Fatal("no accounts")
	}
	a := out.Accounts[0]
	if a.Days != 90 || len(a.Points) != 90 || a.ClearedBalanceNow != "£1,234.56" || a.Points[89].Balance != a.ClearedBalanceNow || a.Lowest.Date == "" {
		t.Errorf("%+v", a)
	}
	callJSON(t, h, "starling_balance_history", map[string]any{"period": "2026-01-01..2026-10-31"}, &out)
	if len(out.Accounts[0].Points) > 101 || out.Accounts[0].Days != 304 {
		t.Errorf("thinning: %d points of %d", len(out.Accounts[0].Points), out.Accounts[0].Days)
	}
}

func TestFindUnusualLimit(t *testing.T) {
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", nil)
	var all struct {
		Found    int
		More     int
		Findings []struct{ Kind, UID string }
	}
	callJSON(t, h, "starling_find_unusual", map[string]any{"period": "2026-06", "limit": 50}, &all)
	if all.Found < 3 || all.Found > 50 || len(all.Findings) != all.Found {
		t.Fatalf("%+v", all)
	}
	var some struct {
		Found, More int
		Findings    []struct{ UID string }
	}
	callJSON(t, h, "starling_find_unusual", map[string]any{"period": "2026-06", "limit": 2}, &some)
	if len(some.Findings) != 2 || some.More != all.Found-2 || some.Findings[0].UID != all.Findings[0].UID {
		t.Errorf("%+v", some)
	}
}

// pence reads a shown amount such as "£1,234.56" or "-£5.00" back as minor units.
func pence(t *testing.T, s string) int64 {
	t.Helper()
	neg := strings.HasPrefix(s, "-")
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		t.Fatalf("amount %q: %v", s, err)
	}
	if neg {
		n = -n
	}
	return n
}

func TestUpcomingPayments(t *testing.T) {
	var cat string
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", func(g *synth.Generated, f *starlingtest.Fixture) {
		a := g.Accounts[0]
		cat = a.DefaultCategory
		f.Payees = []starling.Payee{{UID: "payee-1", Name: "Orchard Lettings", Type: "BUSINESS",
			Accounts: []starling.PayeeAccount{{UID: "pa-1", Description: "Main"}}}}
		f.StandingOrders = map[string][]starling.StandingOrder{a.UID + "/" + cat: {{UID: "so-1", PayeeUID: "payee-1", Reference: "Rent", CategoryUID: cat,
			Amount: starling.Money{Currency: "GBP", MinorUnits: 80000}, Frequency: "MONTHLY", NextDate: testNow.AddDate(0, 0, 3)}}}
		f.Scheduled = map[string][]starling.ScheduledPayment{"payee-1": {{PayeeUID: "payee-1", PayeeName: "Orchard Lettings", Reference: "Deposit", CategoryUID: cat,
			Amount: starling.Money{Currency: "GBP", MinorUnits: 5000}, NextDate: testNow.AddDate(0, 0, 5)}}}
		// £34.56 of card payments still pending: the effective balance is £1,200.00.
		bal := f.Balances[a.UID]
		bal.Effective = starling.Money{Currency: "GBP", MinorUnits: 120000}
		bal.PendingTransactions = starling.Money{Currency: "GBP", MinorUnits: 3456}
		f.Balances[a.UID] = bal
	})
	var out struct {
		Accounts []struct {
			BalanceNow, TotalOut, BalanceAfter string
			Payments                           []struct{ Counterparty, Kind, Amount string }
		}
		Note string
	}
	callJSON(t, h, "starling_upcoming_payments", map[string]any{"until": "40-days"}, &out)
	if len(out.Accounts) == 0 {
		t.Fatal("no accounts")
	}
	a := out.Accounts[0]
	var rent, sched, est int
	for _, p := range a.Payments {
		switch {
		case p.Kind == "standing-order" && p.Counterparty == "Orchard Lettings" && p.Amount == "£800.00":
			rent++
		case p.Kind == "scheduled" && p.Amount == "£50.00":
			sched++
		case p.Kind != "standing-order" && p.Kind != "scheduled":
			est++
		}
	}
	if rent == 0 || sched != 1 || est == 0 || a.BalanceNow != "£1,200.00" || !strings.Contains(out.Note, "effective balance") {
		t.Errorf("rent %d sched %d est %d: %+v", rent, sched, est, out)
	}
	if pence(t, a.BalanceAfter) != 120000-pence(t, a.TotalOut) {
		t.Errorf("balanceAfter %s is not the effective balance less %s", a.BalanceAfter, a.TotalOut)
	}
	for _, until := range []string{"payday", "", "2026-12-20"} {
		callJSON(t, h, "starling_upcoming_payments", map[string]any{"until": until}, &out)
	}
	if _, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_upcoming_payments", map[string]any{"until": "soon"}); !isErr {
		t.Error("bad until accepted")
	}
}

func TestUntilDate(t *testing.T) {
	today := time.Date(2026, 11, 30, 0, 0, 0, 0, london)
	next := time.Date(2026, 12, 24, 0, 0, 0, 0, london)
	if d, n, err := untilDate("payday", today, &next); err != nil || !d.Equal(next) || n != "" {
		t.Error(d, n, err)
	}
	if d, n, err := untilDate("", today, nil); err != nil || !d.Equal(today.AddDate(0, 0, 31)) || n == "" {
		t.Error(d, n, err)
	}
	if d, _, err := untilDate("14-days", today, nil); err != nil || !d.Equal(today.AddDate(0, 0, 14)) {
		t.Error(d, err)
	}
	for _, bad := range []string{"2026-11-29", "2028-01-01", "0-days", "x"} {
		if _, _, err := untilDate(bad, today, nil); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSuspectedOwnAccountsAndWarnings(t *testing.T) {
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", func(g *synth.Generated, f *starlingtest.Fixture) {
		a := g.Accounts[0]
		key := a.UID + "/" + a.DefaultCategory
		for i := 0; i < 3; i++ {
			at := time.Date(2026, 6, 3+i*7, 10, 0, 0, 0, time.UTC)
			f.Feed[key] = append(f.Feed[key], starling.FeedItem{UID: "sus-" + string(rune('a'+i)), CategoryUID: a.DefaultCategory,
				Amount: starling.Money{Currency: "GBP", MinorUnits: 15000}, Direction: "OUT", Status: "SETTLED", Source: "FASTER_PAYMENTS_OUT",
				CounterPartyName: "SMITH J", CounterPartySortCode: "404040", CounterPartyAccountNumber: "11112222", Reference: "ISA", TransactionTime: at, SettlementTime: at})
		}
	})
	var out struct {
		Holder                   string
		Warnings                 []string
		SuspectedOwnAccounts     []struct{ Counterparty, Total string } `json:"suspected_own_accounts"`
		SuspectedOwnAccountsHint string                                 `json:"suspected_own_accounts_hint"`
	}
	text := callJSON(t, h, "starling_spending_summary", map[string]any{"period": "2026-06"}, &out)
	if out.Holder != "default" || len(out.SuspectedOwnAccounts) != 1 || out.SuspectedOwnAccounts[0].Counterparty != "SMITH J" ||
		out.SuspectedOwnAccounts[0].Total != "£450.00" || out.SuspectedOwnAccountsHint != "add it to STARLING_OWN_ACCOUNTS or STARLING_COMPANY_ACCOUNTS" {
		t.Errorf("%+v", out)
	}
	if strings.Contains(text, `"warnings"`) {
		t.Error("warnings should be omitted when empty")
	}
	// The payments are in June: July compared with June has none to suspect, nor has July's unusual check.
	for tool, args := range map[string]map[string]any{
		"starling_spending_summary": {"period": "2026-07", "compare": "previous"},
		"starling_find_unusual":     {"period": "2026-07"},
	} {
		if text := callJSON(t, h, tool, args, &struct{}{}); strings.Contains(text, "SMITH J") {
			t.Errorf("%s: suspected own account from outside the period: %s", tool, text)
		}
	}
}

func TestIncomeOwnerPayBalanceUnusualMatchAnalysis(t *testing.T) {
	h, _ := testHolders(t, false)
	ctx := context.Background()
	hold, _ := h.Get("")
	now := testNow
	today := ukToday(now)

	// Income.
	txns, _, err := hold.Txns(ctx, "", today.AddDate(0, 0, -548), today.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	wantInc := analysis.FindIncome(txns, now)
	var inc struct {
		Streams    []struct{ Source, Typical, Kind string }
		NextPayday string
	}
	callJSON(t, h, "starling_income", nil, &inc)
	if len(inc.Streams) != len(wantInc) || len(wantInc) == 0 {
		t.Fatalf("income %d vs %d", len(inc.Streams), len(wantInc))
	}
	for i, w := range wantInc {
		if inc.Streams[i].Source != w.Source || inc.Streams[i].Typical != money(w.Typical) || inc.Streams[i].Kind != w.Kind {
			t.Errorf("income %d: %+v vs %+v", i, inc.Streams[i], w)
		}
	}
	if np := analysis.NextPayday(wantInc, today); np == nil || inc.NextPayday != ukDate(np.NextExpected) {
		t.Errorf("next payday %q vs %+v", inc.NextPayday, np)
	}

	// Owner pay, for both sides.
	for holder, side := range map[string]string{"default": "personal", "ltd": "business"} {
		x, _ := h.Get(holder)
		p, _ := analysis.ParsePeriod("2026-01-01..2026-06-30", now, config.MonthDay{})
		all, _, err := x.Txns(ctx, "", p.From.AddDate(0, -12, 0), p.To)
		if err != nil {
			t.Fatal(err)
		}
		_, name, _ := x.Details(ctx)
		want := analysis.SummariseOwnerPay(all, p, side, name)
		var out struct {
			Side      string
			ByTaxYear []struct {
				Label, Total string
				Payments     int
			}
			ByMonth []struct{ Label, Total string }
		}
		callJSON(t, h, "starling_owner_pay", map[string]any{"holder": holder, "period": "2026-01-01..2026-06-30"}, &out)
		if out.Side != side || len(out.ByTaxYear) != len(want.ByTaxYear) || len(out.ByMonth) != len(want.ByMonth) || len(want.ByTaxYear) == 0 {
			t.Fatalf("%s: %+v vs %+v", holder, out, want)
		}
		for i, w := range want.ByTaxYear {
			if out.ByTaxYear[i].Label != w.Label || out.ByTaxYear[i].Total != money(w.Total) || out.ByTaxYear[i].Payments != w.Count {
				t.Errorf("%s tax year %d: %+v vs %+v", holder, i, out.ByTaxYear[i], w)
			}
		}
	}

	// Balance history: min, max and days.
	p, _ := analysis.ParsePeriod("last-90-days", now, config.MonthDay{})
	settled, _, err := hold.Txns(ctx, "", p.From.AddDate(0, 0, -7), today.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	cleared := starling.Money{Currency: "GBP", MinorUnits: 123456}
	wantBal := analysis.ReconstructBalance(cleared, settled, p.From, today)
	var bal struct {
		Accounts []struct {
			Days            int
			Lowest, Highest struct{ Date, Balance string }
			Average         string
		}
	}
	callJSON(t, h, "starling_balance_history", nil, &bal)
	b := bal.Accounts[0]
	if b.Days != len(wantBal.Days) || b.Lowest.Balance != money(wantBal.Min.Balance) || b.Lowest.Date != ukDate(wantBal.Min.Date) ||
		b.Highest.Balance != money(wantBal.Max.Balance) || b.Average != money(wantBal.Average) {
		t.Errorf("balance %+v vs min %+v max %+v", b, wantBal.Min, wantBal.Max)
	}

	// Unusual: the top findings, in order.
	up, _ := analysis.ParsePeriod("2026-06", now, config.MonthDay{})
	all, _, err := hold.Txns(ctx, "", up.From.AddDate(0, 0, -365), up.To)
	if err != nil {
		t.Fatal(err)
	}
	var hist, cur []ledger.Txn
	for _, x := range all {
		if localOf(x).Before(up.From) {
			hist = append(hist, x)
		} else {
			cur = append(cur, x)
		}
	}
	want := analysis.FindUnusual(cur, hist, up, analysis.FindRecurring(all, now, "out"))
	var un struct{ Findings []struct{ UID string } }
	callJSON(t, h, "starling_find_unusual", map[string]any{"period": "2026-06", "limit": 5}, &un)
	if len(want) < 5 || len(un.Findings) != 5 {
		t.Fatalf("%d findings, want %d", len(un.Findings), len(want))
	}
	for i := range un.Findings {
		if un.Findings[i].UID != want[i].Txn.UID {
			t.Errorf("finding %d: %s vs %s", i, un.Findings[i].UID, want[i].Txn.UID)
		}
	}
}

func TestFindRecurringTotalsSpendingOnly(t *testing.T) {
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", nil)
	hold, _ := h.Get("")
	// The synthetic £500 a month ISA transfer goes to J SMITH at 09-09-09 12121212.
	hold.cfg.OwnAccounts = []config.AccountMatch{{SortCode: "090909", AccountNumber: "12121212"}}
	today := ukToday(testNow)
	txns, _, err := hold.Txns(context.Background(), "", today.AddDate(0, 0, -548), today.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	var spend, internal []starling.Money
	for _, r := range analysis.FindRecurring(txns, testNow, "out") {
		switch {
		case r.Status == "stopped":
		case r.Class == ledger.Internal:
			internal = append(internal, r.YearlyCost)
		case r.Class != ledger.OwnerPay:
			spend = append(spend, r.YearlyCost)
		}
	}
	var out struct {
		Streams []struct {
			Counterparty, Kind, Class, Status, YearlyCost string
		}
		YearlyTotalActive    map[string]string
		YearlyInternalActive map[string]string
		Excluded             []struct {
			What  string
			Count int
		}
	}
	callJSON(t, h, "starling_find_recurring", nil, &out)
	isa := false
	for _, s := range out.Streams {
		if s.Counterparty == "J SMITH" && s.Class == "internal" && s.YearlyCost == "£6,000.00" {
			isa = true
		}
		if s.Class == "" {
			t.Errorf("stream without a class: %+v", s)
		}
	}
	if !isa {
		t.Fatalf("no internal ISA stream: %+v", out.Streams)
	}
	if len(internal) == 0 || out.YearlyInternalActive["GBP"] != totalsByCurrency(internal)["GBP"] {
		t.Errorf("yearlyInternalActive %v, want %v", out.YearlyInternalActive, totalsByCurrency(internal))
	}
	if out.YearlyTotalActive["GBP"] != totalsByCurrency(spend)["GBP"] {
		t.Errorf("yearlyTotalActive %v, want %v (spending streams only)", out.YearlyTotalActive, totalsByCurrency(spend))
	}
	if len(out.Excluded) != 1 || !strings.Contains(out.Excluded[0].What, "own accounts") {
		t.Errorf("excluded %+v", out.Excluded)
	}
}

func TestUpcomingForecastsMainBalanceOnly(t *testing.T) {
	var billsCat string
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", func(g *synth.Generated, f *starlingtest.Fixture) {
		a := g.Accounts[0]
		for _, sp := range g.Spaces {
			if sp.Kind == "spending" {
				billsCat = sp.Category
			}
		}
		key := a.UID + "/" + billsCat
		for i := 0; i < 6; i++ {
			at := testNow.AddDate(0, -i, -2).UTC()
			f.Feed[key] = append(f.Feed[key], starling.FeedItem{UID: "space-dd-" + string(rune('a'+i)), CategoryUID: billsCat,
				Amount: starling.Money{Currency: "GBP", MinorUnits: 4000}, Direction: "OUT", Status: "SETTLED", Source: "DIRECT_DEBIT",
				CounterPartyName: "Spaceco Utilities", Reference: "SP-1", SpendingCategory: "UTILITIES", TransactionTime: at, SettlementTime: at})
		}
		f.Mandates = []starling.Mandate{{UID: "m-space", Originator: "Spaceco Utilities", Status: "LIVE", AccountUID: a.UID, CategoryUID: billsCat,
			LastPayment: &starling.MandatePayment{Date: testNow.AddDate(0, 0, -20), Amount: starling.Money{Currency: "GBP", MinorUnits: 4000}}}}
		f.Payees = []starling.Payee{{UID: "payee-9", Name: "Spaceco Lettings", Accounts: []starling.PayeeAccount{{UID: "pa-9"}}}}
		f.Scheduled = map[string][]starling.ScheduledPayment{"payee-9": {{PayeeUID: "payee-9", PayeeName: "Spaceco Lettings", CategoryUID: billsCat,
			Amount: starling.Money{Currency: "GBP", MinorUnits: 7700}, NextDate: testNow.AddDate(0, 0, 4)}}}
	})
	// Without the filter the space's payments would be a detected stream.
	hold, _ := h.Get("")
	today := ukToday(testNow)
	txns, _, _ := hold.Txns(context.Background(), "", today.AddDate(0, 0, -548), today.AddDate(0, 0, 1))
	found := false
	for _, r := range analysis.FindRecurring(txns, testNow, "out") {
		found = found || r.Counterparty == "Spaceco Utilities"
	}
	if !found {
		t.Fatal("test data: the space's direct debit is not a recurring stream")
	}
	var out struct {
		Accounts []struct {
			Payments []struct{ Counterparty, Amount string }
		}
		Note string
	}
	text := callJSON(t, h, "starling_upcoming_payments", map[string]any{"until": "45-days"}, &out)
	if strings.Contains(text, "Spaceco") || len(out.Accounts[0].Payments) == 0 {
		t.Errorf("space bills forecast against the main balance: %s", text)
	}
	if !strings.Contains(out.Note, "spending spaces' own bills are not included") {
		t.Errorf("note %q", out.Note)
	}
}

func TestMultiCurrencyHolder(t *testing.T) {
	var eurCat string
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", func(g *synth.Generated, f *starlingtest.Fixture) {
		gbp := g.Accounts[0]
		eurCat = "eur-category-uid"
		eur := starling.Account{UID: "eur-account-uid", Name: "Euro account", Type: "ADDITIONAL", Currency: "EUR", DefaultCategory: eurCat}
		f.Accounts = append(f.Accounts, eur)
		m := starling.Money{Currency: "EUR", MinorUnits: 50000}
		f.Balances[eur.UID] = starling.Balance{Cleared: m, Effective: m, TotalCleared: m, TotalEffective: m, PendingTransactions: starling.Money{Currency: "EUR"}}
		f.Identifiers[eur.UID] = starling.Identifiers{AccountNumber: "99999999", SortCode: "010203"}
		f.Spaces[eur.UID] = nil
		f.Payees = []starling.Payee{{UID: "payee-eu", Name: "Berlin Landlord", Accounts: []starling.PayeeAccount{{UID: "pa-eu"}}}}
		f.Scheduled = map[string][]starling.ScheduledPayment{"payee-eu": {
			{PayeeUID: "payee-eu", PayeeName: "Berlin Landlord", CategoryUID: gbp.DefaultCategory, Amount: starling.Money{Currency: "EUR", MinorUnits: 3000}, NextDate: testNow.AddDate(0, 0, 3)},
			{PayeeUID: "payee-eu", PayeeName: "Berlin Landlord", Reference: "eur", CategoryUID: eurCat, Amount: starling.Money{Currency: "EUR", MinorUnits: 9000}, NextDate: testNow.AddDate(0, 0, 5)},
		}}
	})
	var up struct {
		Accounts []struct {
			Account, BalanceNow, TotalOut, From, To string
			Payments                                []struct{ Counterparty, Amount string }
			Excluded                                []struct{ Total string }
		}
	}
	callJSON(t, h, "starling_upcoming_payments", map[string]any{"until": "30-days"}, &up)
	if len(up.Accounts) != 2 {
		t.Fatalf("%+v", up)
	}
	var gbp, eur = up.Accounts[0], up.Accounts[1]
	if gbp.BalanceNow != "£1,234.56" || len(gbp.Excluded) != 1 || gbp.Excluded[0].Total != "€30.00" {
		t.Errorf("gbp view %+v", gbp)
	}
	if strings.Contains(gbp.TotalOut, "€") || eur.BalanceNow != "€500.00" || eur.TotalOut != "€90.00" || len(eur.Payments) != 1 || eur.Payments[0].Amount != "€90.00" {
		t.Errorf("eur view %+v", eur)
	}
	if gbp.To != eur.To || gbp.From != eur.From {
		t.Errorf("windows differ: %s-%s and %s-%s", gbp.From, gbp.To, eur.From, eur.To)
	}
	// Naming the euro account alone attaches only its own payment.
	callJSON(t, h, "starling_upcoming_payments", map[string]any{"account": "Euro account", "until": "30-days"}, &up)
	if len(up.Accounts) != 1 || up.Accounts[0].TotalOut != "€90.00" {
		t.Errorf("%+v", up)
	}
	var bal struct {
		Accounts []struct {
			Account, ClearedBalanceNow, Average string
			Lowest                              struct{ Balance string }
		}
	}
	callJSON(t, h, "starling_balance_history", map[string]any{"period": "last-30-days"}, &bal)
	if len(bal.Accounts) != 2 || bal.Accounts[1].ClearedBalanceNow != "€500.00" || bal.Accounts[1].Average != "€500.00" || bal.Accounts[1].Lowest.Balance != "€500.00" ||
		!strings.HasPrefix(bal.Accounts[0].ClearedBalanceNow, "£") {
		t.Errorf("%+v", bal)
	}
}

func TestEmptyAccount(t *testing.T) {
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", func(g *synth.Generated, f *starlingtest.Fixture) {
		for k := range f.Feed {
			f.Feed[k] = nil
		}
	})
	session := connect(t, NewServer(h, config.AllTools(), nil))
	for _, name := range []string{"starling_spending_summary", "starling_find_recurring", "starling_upcoming_payments", "starling_income",
		"starling_owner_pay", "starling_balance_history", "starling_find_unusual"} {
		text, isErr := callTool(t, session, name, nil)
		if isErr {
			t.Errorf("%s: error %s", name, text)
			continue
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		note, _ := out["note"].(string)
		if name == "starling_upcoming_payments" {
			if out["empty"] != true {
				t.Errorf("upcoming: empty flag missing: %s", text)
			}
			acc := out["accounts"].([]any)[0].(map[string]any)
			note, _ = acc["note"].(string)
		}
		if note == "" {
			t.Errorf("%s: no note: %s", name, text)
		}
	}
}

func TestHistoryPaddingStaysWithinTheWindow(t *testing.T) {
	h := insightHolders(t, synth.Business, "BUSINESS", nil)
	// Exactly six years, the most one request may cover: the extra history
	// the tools fetch before the period must not push it over.
	six := "2020-12-01..2026-11-30"
	for _, tool := range []string{"starling_owner_pay", "starling_balance_history", "starling_find_unusual"} {
		if text, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), tool, map[string]any{"period": six}); isErr {
			t.Errorf("%s over six years: %s", tool, text)
		}
	}
	if text, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_owner_pay", map[string]any{"period": "2020-11-30..2026-11-30"}); !isErr || !strings.Contains(text, "at most 6 years") {
		t.Errorf("longer than six years: %v %s", isErr, text)
	}
	if text, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_balance_history", map[string]any{"period": "2020-11-01..2020-12-31"}); !isErr || !strings.Contains(text, "at most 6 years") {
		t.Errorf("balance before the window: %v %s", isErr, text)
	}
}
