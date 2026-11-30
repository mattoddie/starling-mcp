package tools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/starling/starlingtest"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

func gbpMoney(minor int64) starling.Money { return starling.Money{Currency: "GBP", MinorUnits: minor} }

// billsHolders serves a personal holder with a mandate, standing orders in the main
// category and a spending space, and a payee with payments and a scheduled payment.
func billsHolders(t *testing.T, show bool, mutate func(*starlingtest.Fixture)) *Holders {
	t.Helper()
	g := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	f := fixtureFrom(g, "INDIVIDUAL", "010203", "04050607", "account:read")
	a := g.Accounts[0]
	var space starling.Space
	for _, sp := range g.Spaces {
		if sp.Kind == "spending" {
			space = sp
			break
		}
	}
	now := testNow
	f.Mandates = []starling.Mandate{{UID: "m1", Reference: "REF-1", Originator: "SMITH CONSULTING LTD", Status: "LIVE", AccountUID: a.UID,
		CategoryUID: a.DefaultCategory, Created: now.AddDate(-1, 0, 0), LastPayment: &starling.MandatePayment{Date: now.AddDate(0, 0, -5), Amount: gbpMoney(1500)}}}
	var pays []starling.MandatePayment
	for i := 0; i < 8; i++ {
		pays = append(pays, starling.MandatePayment{Date: now.AddDate(0, -i, -5), Amount: gbpMoney(int64(1000 + i*10))})
	}
	f.MandatePayments = map[string][]starling.MandatePayment{"m1": pays}
	next := now.AddDate(0, 0, 10)
	f.StandingOrders = map[string][]starling.StandingOrder{
		a.UID + "/" + a.DefaultCategory: {{UID: "so1", PayeeUID: "p1", Reference: "RENT", Amount: gbpMoney(90000), Frequency: "MONTHLY", NextDate: next, CategoryUID: a.DefaultCategory}},
		a.UID + "/" + space.Category:    {{UID: "so2", PayeeUID: "p1", Reference: "POT", Amount: gbpMoney(2000), Frequency: "WEEKLY", NextDate: next, CategoryUID: space.Category}},
	}
	f.Upcoming = map[string][]time.Time{"so1": {next, next.AddDate(0, 1, 0), next.AddDate(0, 2, 0), next.AddDate(0, 3, 0)}}
	f.Payees = []starling.Payee{{UID: "p1", Name: "J SMITH", Type: "INDIVIDUAL", Accounts: []starling.PayeeAccount{{UID: "pa1", Description: "Current", SortCode: "112233", AccountNumber: "99887766"}}}}
	f.PayeePayments = map[string][]starling.FeedItem{"p1/pa1": {{UID: "x1", Amount: gbpMoney(90000), Reference: "RENT", TransactionTime: now.AddDate(0, 0, -20)}}}
	f.Scheduled = map[string][]starling.ScheduledPayment{"p1": {{PayeeUID: "p1", Reference: "RENT", Amount: gbpMoney(90000), NextDate: next, Recurring: true, CategoryUID: a.DefaultCategory}}}
	if mutate != nil {
		mutate(&f)
	}
	s := starlingtest.New(t, f)
	return newTestHolders(config.Starling{APIURL: s.URL, Timeout: 5 * time.Second, CacheTTL: time.Minute, ShowIdentifiers: show,
		Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}}})
}

func TestDirectDebitsShowLastPaymentAndSixAmounts(t *testing.T) {
	var out struct {
		DirectDebits []struct {
			Originator, Reference, Status string
			LastPayment                   struct{ Amount string }
			RecentPayments                []struct{ Date, Amount string }
		}
		Warnings []string
	}
	callJSON(t, billsHolders(t, false, nil), "starling_list_direct_debits", nil, &out)
	if len(out.DirectDebits) != 1 {
		t.Fatalf("%+v", out)
	}
	d := out.DirectDebits[0]
	if d.Originator != "SMITH CONSULTING LTD" || d.LastPayment.Amount != "£15.00" || len(d.RecentPayments) != 6 || d.RecentPayments[0].Amount != "£10.00" {
		t.Errorf("%+v", d)
	}
}

func TestStandingOrdersNamePayeeSpaceAndDates(t *testing.T) {
	var out struct {
		StandingOrders []struct {
			Payee, Amount, Space, Reference string
			NextDates                       []string
		}
	}
	callJSON(t, billsHolders(t, false, nil), "starling_list_standing_orders", nil, &out)
	if len(out.StandingOrders) != 2 {
		t.Fatalf("%+v", out)
	}
	main, space := out.StandingOrders[0], out.StandingOrders[1]
	if main.Payee != "J SMITH" || main.Amount != "£900.00" || main.Space != "" || len(main.NextDates) != 3 {
		t.Errorf("main %+v", main)
	}
	if space.Space == "" || space.Reference != "POT" {
		t.Errorf("space %+v", space)
	}
}

func TestPartialFailuresBecomeWarnings(t *testing.T) {
	h := billsHolders(t, false, func(f *starlingtest.Fixture) { f.Payees = nil })
	var out struct {
		StandingOrders []struct{ Payee string }
		Warnings       []string
	}
	callJSON(t, h, "starling_list_standing_orders", nil, &out)
	if len(out.StandingOrders) != 2 || out.StandingOrders[0].Payee != "" {
		t.Errorf("%+v", out)
	}
	// An account whose spaces cannot be read doesn't stop the others' standing orders.
	h = billsHolders(t, false, func(f *starlingtest.Fixture) {
		f.Accounts = append(f.Accounts, starling.Account{UID: "bad uid", Name: "Broken", Currency: "GBP", DefaultCategory: "cat"})
	})
	out.StandingOrders, out.Warnings = nil, nil
	text := callJSON(t, h, "starling_list_standing_orders", nil, &out)
	if len(out.StandingOrders) != 2 || !strings.Contains(text, "spending spaces of Broken could not be read") {
		t.Errorf("one account's spaces failing: %s", text)
	}
	// A mandate whose payments cannot be read is still listed, with a warning.
	h = billsHolders(t, false, func(f *starlingtest.Fixture) { f.Mandates[0].UID = "bad uid" })
	var dd struct {
		DirectDebits []struct{ Originator string }
		Warnings     []string
	}
	callJSON(t, h, "starling_list_direct_debits", nil, &dd)
	if len(dd.DirectDebits) != 1 || len(dd.Warnings) != 1 {
		t.Errorf("%+v", dd)
	}
}

func TestPayeesMaskIdentifiersAndOptionalSections(t *testing.T) {
	type payeeOut struct {
		Payees []struct {
			Name                              string
			Accounts                          []map[string]string
			RecentPayments, ScheduledPayments []map[string]any
		}
	}
	var out payeeOut
	text := callJSON(t, billsHolders(t, false, nil), "starling_list_payees", nil, &out)
	if strings.Contains(text, "99887766") || strings.Contains(text, "112233") || len(out.Payees) != 1 ||
		out.Payees[0].Accounts[0]["accountNumber"] != "••••7766" || out.Payees[0].RecentPayments != nil || out.Payees[0].ScheduledPayments != nil {
		t.Errorf("masked: %s", text)
	}
	out = payeeOut{}
	callJSON(t, billsHolders(t, false, nil), "starling_list_payees", map[string]any{"include_payments": true, "include_scheduled": true}, &out)
	if len(out.Payees[0].RecentPayments) != 1 || len(out.Payees[0].ScheduledPayments) != 1 {
		t.Errorf("%+v", out)
	}
	out = payeeOut{}
	text = callJSON(t, billsHolders(t, true, nil), "starling_list_payees", nil, &out)
	if !strings.Contains(text, "99887766") || !strings.Contains(text, "112233") {
		t.Errorf("shown: %s", text)
	}
}

func TestPayeeEndpointsUsePayeeAccounts(t *testing.T) {
	// The mock, like Starling, refuses any account in a payee path that is not one of the payee's.
	h := billsHolders(t, false, func(f *starlingtest.Fixture) {
		f.Payees[0].Accounts = append(f.Payees[0].Accounts, starling.PayeeAccount{UID: "pa2", Description: "Savings"})
		f.PayeePayments["p1/pa2"] = []starling.FeedItem{{UID: "x2", Amount: gbpMoney(5000), Reference: "SAVE", TransactionTime: testNow.AddDate(0, 0, -3)}}
	})
	var out struct {
		Payees []struct {
			RecentPayments    []struct{ Reference string }
			ScheduledPayments []struct{ Reference string }
		}
		Warnings []string
	}
	callJSON(t, h, "starling_list_payees", map[string]any{"include_payments": true, "include_scheduled": true}, &out)
	if len(out.Warnings) > 0 || len(out.Payees) != 1 || len(out.Payees[0].RecentPayments) != 2 || len(out.Payees[0].ScheduledPayments) != 1 {
		t.Errorf("%+v", out)
	}
	var up struct {
		Accounts []struct {
			Payments []struct{ Kind, Amount string }
		}
		Warnings []string
	}
	text := callJSON(t, h, "starling_upcoming_payments", map[string]any{"until": "30-days"}, &up)
	sched := 0
	for _, p := range up.Accounts[0].Payments {
		if p.Kind == "scheduled" && p.Amount == "£900.00" {
			sched++
		}
	}
	if sched != 1 || strings.Contains(text, "scheduled payments could not be read") {
		t.Errorf("scheduled %d: %s", sched, text)
	}
}

func TestListSpaces(t *testing.T) {
	var out struct {
		Accounts []struct {
			Account string
			Spaces  []struct{ Name, Kind, Balance string }
		}
	}
	callJSON(t, billsHolders(t, false, nil), "starling_list_spaces", nil, &out)
	if len(out.Accounts) == 0 || len(out.Accounts[0].Spaces) == 0 || out.Accounts[0].Spaces[0].Balance == "" {
		t.Errorf("%+v", out)
	}
}

func rawTool(t *testing.T, h *Holders, args map[string]any) (string, bool) {
	t.Helper()
	return callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_rest_get", args)
}

func TestRawGetOnly(t *testing.T) {
	h := billsHolders(t, false, nil)
	session := connect(t, NewServer(h, config.AllTools(), nil))
	tool := toolNames(t, session)["starling_rest_get"]
	schema, _ := json.Marshal(tool.InputSchema)
	if strings.Contains(strings.ToLower(string(schema)), "method") {
		t.Errorf("schema has a method argument: %s", schema)
	}
	text, isErr := rawTool(t, h, map[string]any{"path": "/api/v2/accounts", "query": map[string]string{"x": "1"}})
	if isErr || !strings.Contains(text, "accounts") {
		t.Errorf("get: %s", text)
	}
	for _, p := range []string{"/api/v2/../x", "/api/v2/%2e%2e/x", "/api/v2/a\x01b", "/api/v2/a?b=1", "/api/v2/a#b", `/api/v2/a\b`, "/api/v2/./x", "/other", "/api/v2/", "api/v2/accounts"} {
		if text, isErr := rawTool(t, h, map[string]any{"path": p}); !isErr {
			t.Errorf("%q accepted: %s", p, text)
		}
	}
}

func TestRawNotInAll(t *testing.T) {
	tools := config.Tools{Toolsets: map[string]bool{}}
	for _, ts := range config.Toolsets {
		on := true
		for _, o := range config.OptInToolsets {
			on = on && o != ts
		}
		tools.Toolsets[ts] = on
	}
	reg := map[string]Info{}
	NewServer(billsHolders(t, false, nil), tools, reg)
	if _, ok := reg["starling_rest_get"]; ok {
		t.Error("raw tool registered by default")
	}
	if _, ok := reg["starling_list_spaces"]; !ok {
		t.Error("spaces missing")
	}
	reg = map[string]Info{}
	NewServer(billsHolders(t, false, nil), config.AllTools(), reg)
	if reg["starling_rest_get"].Toolset != "raw" {
		t.Error("raw tool not registered when enabled")
	}
}

func TestRawCapsOutput(t *testing.T) {
	h := billsHolders(t, false, func(f *starlingtest.Fixture) { f.Export = strings.Repeat("a,b\n", 400000) })
	text, isErr := rawTool(t, h, map[string]any{"path": "/api/v2/accounts/x/feed-export", "query": map[string]string{"start": "2026-01-01"}})
	if isErr || !strings.Contains(text, "was cut at") || len(text) > 1<<21 {
		t.Errorf("%v %d %.200s", isErr, len(text), text)
	}
}

func TestRawRedactsNonTextBodies(t *testing.T) {
	const token = "personal-token-0123456789"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Write([]byte("echo " + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") + " " + `personal-token-0123456789`))
	}))
	defer srv.Close()
	h := newTestHolders(config.Starling{APIURL: srv.URL, Timeout: time.Second, CacheTTL: time.Minute, Holders: []config.Holder{{Name: "default", Token: token}}})
	text, isErr := rawTool(t, h, map[string]any{"path": "/api/v2/anything"})
	if isErr || strings.Contains(text, token) || !strings.Contains(text, "[redacted]") {
		t.Errorf("%v %s", isErr, text)
	}
}
