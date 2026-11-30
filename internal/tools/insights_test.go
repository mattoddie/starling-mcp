package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/analysis"
	"github.com/mattoddie/starling-mcp/internal/config"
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
	return NewHolders(cfg)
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
	p, err := analysis.ParsePeriod("2026-06", time.Now(), config.MonthDay{})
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
	now := time.Now()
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

func TestUpcomingPayments(t *testing.T) {
	var cat string
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", func(g *synth.Generated, f *starlingtest.Fixture) {
		a := g.Accounts[0]
		cat = a.DefaultCategory
		f.Payees = []starling.Payee{{UID: "payee-1", Name: "Orchard Lettings", Type: "BUSINESS",
			Accounts: []starling.PayeeAccount{{UID: "pa-1", Description: "Main"}}}}
		f.StandingOrders = map[string][]starling.StandingOrder{a.UID + "/" + cat: {{UID: "so-1", PayeeUID: "payee-1", Reference: "Rent", CategoryUID: cat,
			Amount: starling.Money{Currency: "GBP", MinorUnits: 80000}, Frequency: "MONTHLY", NextDate: time.Now().AddDate(0, 0, 3)}}}
		f.Scheduled = map[string][]starling.ScheduledPayment{"payee-1": {{PayeeUID: "payee-1", PayeeName: "Orchard Lettings", Reference: "Deposit",
			Amount: starling.Money{Currency: "GBP", MinorUnits: 5000}, NextDate: time.Now().AddDate(0, 0, 5)}}}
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
	if rent == 0 || sched != 1 || est == 0 || a.BalanceNow != "£1,234.56" || !strings.Contains(out.Note, "Pending card payments are not included") {
		t.Errorf("rent %d sched %d est %d: %+v", rent, sched, est, out)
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
	h := insightHolders(t, synth.Personal, "INDIVIDUAL", nil)
	hold, _ := h.Get("")
	txns, _, err := hold.Txns(context.Background(), "", synthFrom, synthTo)
	if err != nil {
		t.Fatal(err)
	}
	_ = txns
	var out map[string]any
	callJSON(t, h, "starling_spending_summary", map[string]any{"period": "2026"}, &out)
	if out["holder"] != "default" {
		t.Errorf("%v", out)
	}
	if _, ok := out["warnings"]; ok {
		t.Errorf("warnings should be omitted when empty: %v", out["warnings"])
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
			acc := out["accounts"].([]any)[0].(map[string]any)
			note, _ = acc["note"].(string)
		}
		if note == "" {
			t.Errorf("%s: no note: %s", name, text)
		}
	}
}
