package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/starling/starlingtest"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

var (
	synthFrom = time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
	synthTo   = time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	// testNow is "now" for the tools under test: midday on the last day of the
	// synthetic data, so the tests do not depend on the day they run.
	testNow = time.Date(2026, 11, 30, 12, 0, 0, 0, london)
)

// newTestHolders is NewHolders with the clock pinned to testNow.
func newTestHolders(cfg config.Starling) *Holders {
	h := NewHolders(cfg)
	h.SetClock(func() time.Time { return testNow })
	return h
}

// fixtureFrom converts a synthetic history into a mock API fixture.
func fixtureFrom(g synth.Generated, holderType, sortCode, acctNo string, scopes ...string) starlingtest.Fixture {
	f := starlingtest.Fixture{
		Holder: starling.AccountHolder{UID: "holder-" + holderType, Type: holderType}, Name: g.HolderName, Scopes: scopes,
		Accounts: g.Accounts, Balances: map[string]starling.Balance{}, Identifiers: map[string]starling.Identifiers{},
		Spaces: map[string][]starling.Space{}, Feed: map[string][]starling.FeedItem{},
	}
	for _, a := range g.Accounts {
		m := starling.Money{Currency: "GBP", MinorUnits: 123456}
		f.Balances[a.UID] = starling.Balance{Cleared: m, Effective: m, TotalCleared: m, TotalEffective: m,
			PendingTransactions: starling.Money{Currency: "GBP"}}
		f.Identifiers[a.UID] = starling.Identifiers{AccountNumber: acctNo, SortCode: sortCode, IBAN: "GB00SRLG" + sortCode + acctNo, BIC: "SRLGGB3L"}
		f.Spaces[a.UID] = g.Spaces
		for cat, items := range g.Feed {
			f.Feed[a.UID+"/"+cat] = items
		}
	}
	return f
}

// testHolders serves a personal and a business holder from mock APIs.
func testHolders(t *testing.T, show bool) (*Holders, map[string]*starlingtest.Server) {
	t.Helper()
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	b := synth.Generate(1, synth.Business, synthFrom, synthTo)
	ps := starlingtest.New(t, fixtureFrom(p, "INDIVIDUAL", "010203", "04050607", "account:read", "balance:read", "pay-local:create"))
	bs := starlingtest.New(t, fixtureFrom(b, "BUSINESS", "112233", "99887766", "account:read"))
	cfg := config.Starling{APIURL: ps.URL, Timeout: 5 * time.Second, CacheTTL: time.Minute, ShowIdentifiers: show,
		Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}, {Name: "ltd", Token: "business-token-0123456789"}}}
	h := newTestHolders(cfg)
	// Point the business holder at its own mock server.
	cfg2 := cfg
	cfg2.APIURL = bs.URL
	h.byName["ltd"].client = starling.New(cfg.Holders[1], cfg2)
	return h, map[string]*starlingtest.Server{"default": ps, "ltd": bs}
}

func callTool(t *testing.T, session *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func TestOverviewListsAccountsBalancesAndSpaces(t *testing.T) {
	h, _ := testHolders(t, false)
	session := connect(t, NewServer(h, config.AllTools(), nil))
	text, isErr := callTool(t, session, "starling_get_overview", nil)
	if isErr {
		t.Fatal(text)
	}
	var out struct {
		Holder      string
		HolderName  string
		Accounts    []accountView
		Total       map[string]string `json:"totalEffectiveBalance"`
		OtherHolder []string          `json:"otherHolders"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out.Holder != "default" || out.HolderName != "J SMITH" || len(out.Accounts) != 1 {
		t.Fatalf("overview: %s", text)
	}
	a := out.Accounts[0]
	if a.Effective != "£1,234.56" || len(a.Spaces) != 2 || out.Total["GBP"] != "£1,234.56" || len(out.OtherHolder) != 1 || out.OtherHolder[0] != "ltd" {
		t.Errorf("account: %+v / %s", a, text)
	}
	names := map[string]bool{}
	for _, s := range a.Spaces {
		names[s.Name] = true
	}
	if !names["Bills Pot"] || !names["Round-ups"] {
		t.Errorf("spaces: %+v", a.Spaces)
	}
	// The other holder is reachable by name.
	text, _ = callTool(t, session, "starling_get_overview", map[string]any{"holder": "ltd"})
	if !strings.Contains(text, "SMITH CONSULTING LTD") {
		t.Errorf("ltd overview: %s", text)
	}
}

func TestIdentifiersMasked(t *testing.T) {
	for _, show := range []bool{false, true} {
		h, _ := testHolders(t, show)
		session := connect(t, NewServer(h, config.AllTools(), nil))
		text, isErr := callTool(t, session, "starling_get_account", map[string]any{"account": "personal"})
		if isErr {
			t.Fatal(text)
		}
		has := strings.Contains(text, "04050607")
		if show != has {
			t.Errorf("show=%v but full account number present=%v: %s", show, has, text)
		}
		if !show && (!strings.Contains(text, "••••0607") || strings.Contains(text, "010203") || !strings.Contains(text, "••-••-••")) {
			t.Errorf("masked output: %s", text)
		}
	}
	if got := mask("12345678", false); got != "••••5678" {
		t.Errorf("mask: %s", got)
	}
	if got := mask("1234", false); got != "••••" {
		t.Errorf("short mask: %s", got)
	}
}

func TestTokenInfoWarnsAboutWriteScopes(t *testing.T) {
	h, _ := testHolders(t, false)
	session := connect(t, NewServer(h, config.AllTools(), nil))
	text, _ := callTool(t, session, "starling_get_token_info", nil)
	if !strings.Contains(text, "pay-local:create") || !strings.Contains(text, "warning") || !strings.Contains(text, "read-only token is safer") {
		t.Errorf("token info: %s", text)
	}
	if strings.Contains(text, "personal-token") {
		t.Error("token leaked")
	}
	text, _ = callTool(t, session, "starling_get_token_info", map[string]any{"holder": "ltd"})
	if strings.Contains(text, "warning") {
		t.Errorf("read-only token warned: %s", text)
	}
	warnings := h.CheckScopes(context.Background())
	if len(warnings) != 1 || !strings.Contains(warnings[0], `holder "default"'s token can pay-local:create`) {
		t.Errorf("CheckScopes: %v", warnings)
	}
}

func TestWriteScopes(t *testing.T) {
	for s, want := range map[string]bool{"account:read": false, "pay-local:create": true, "pay-local": true, "savings-goal-transfer:create": true,
		"payee:create": true, "space:edit": true, "x:write": true, "x:delete": true, "transaction:read": false} {
		if writeScope(s) != want {
			t.Errorf("writeScope(%q) != %v", s, want)
		}
	}
}

func TestUnknownHolderListsNames(t *testing.T) {
	h, _ := testHolders(t, false)
	session := connect(t, NewServer(h, config.AllTools(), nil))
	text, isErr := callTool(t, session, "starling_get_overview", map[string]any{"holder": "nope"})
	if !isErr || !strings.Contains(text, "default") || !strings.Contains(text, "ltd") {
		t.Errorf("error: %v %s", isErr, text)
	}
}

func TestAccountsToolsReadOnly(t *testing.T) {
	h, _ := testHolders(t, false)
	tl := toolNames(t, connect(t, NewServer(h, config.Tools{Toolsets: map[string]bool{"accounts": true}}, nil)))
	if len(tl) != 4 {
		t.Fatalf("tools: %v", tl)
	}
	for n, tool := range tl {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not read-only", n)
		}
	}
}

func TestListCards(t *testing.T) {
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	f := fixtureFrom(p, "INDIVIDUAL", "010203", "04050607")
	f.Cards = []starling.Card{{UID: "c1", Last4: "4321", Enabled: true, Controls: map[string]bool{"online": true}}}
	srv := starlingtest.New(t, f)
	h := newTestHolders(config.Starling{APIURL: srv.URL, Timeout: time.Second, CacheTTL: time.Minute, Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}}})
	text, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_list_cards", nil)
	if isErr || !strings.Contains(text, "4321") {
		t.Errorf("cards: %s", text)
	}
}

func TestRulesIncludeOtherHolders(t *testing.T) {
	h, _ := testHolders(t, false)
	d, _ := h.Get("default")
	r, warns, err := d.Rules(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(warns) != 0 {
		t.Errorf("warnings: %v", warns)
	}
	if r.HolderType != "INDIVIDUAL" || r.HolderName != "J SMITH" || len(r.OtherHolders) != 1 {
		t.Fatalf("rules: %+v", r)
	}
	o := r.OtherHolders[0]
	if o.Name != "SMITH CONSULTING LTD" || o.Type != "BUSINESS" || len(o.Matches) != 1 || o.Matches[0].SortCode != "112233" || o.Matches[0].AccountNumber != "99887766" {
		t.Errorf("other holder: %+v", o)
	}
	if len(r.Spaces) != 2 || len(r.OwnAccountUIDs) != 1 {
		t.Errorf("spaces/accounts: %+v", r)
	}
}

func TestTxnsIncludeSpendingSpacesAndBoundWindow(t *testing.T) {
	h, _ := testHolders(t, false)
	d, _ := h.Get("default")
	txns, _, err := d.Txns(context.Background(), "", synthFrom, synthTo)
	if err != nil {
		t.Fatal(err)
	}
	var main, billsPot int
	for _, x := range txns {
		if x.AccountName != "Personal" {
			t.Fatalf("account: %+v", x)
		}
		if x.Space == "Bills Pot" {
			billsPot++
		}
		if x.Space == "" {
			main++
		}
	}
	if main == 0 || billsPot == 0 {
		t.Errorf("main %d, bills pot %d", main, billsPot)
	}
	if _, _, err := d.Txns(context.Background(), "Personal", time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC), synthTo); err == nil || !strings.Contains(err.Error(), "6 years") {
		t.Errorf("long window accepted: %v", err)
	}
	if _, _, err := d.Txns(context.Background(), "nope", synthFrom, synthTo); err == nil {
		t.Error("unknown account accepted")
	}
}

func TestAuditScrubRedactsEveryToken(t *testing.T) {
	h, _ := testHolders(t, false)
	if got := h.Redact("a personal-token-0123456789 b business-token-0123456789"); strings.Contains(got, "token-0123") {
		t.Errorf("redact: %s", got)
	}
}

func TestRulesWarnWhenAnotherHolderCannotBeRead(t *testing.T) {
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	ps := starlingtest.New(t, fixtureFrom(p, "INDIVIDUAL", "010203", "04050607"))
	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	t.Cleanup(denied.Close)
	cfg := config.Starling{APIURL: ps.URL, Timeout: 5 * time.Second, CacheTTL: time.Minute,
		Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}, {Name: "business", Token: "business-token-0123456789"}}}
	h := newTestHolders(cfg)
	cfg2 := cfg
	cfg2.APIURL = denied.URL
	h.byName["business"].client = starling.New(cfg.Holders[1], cfg2)
	d, _ := h.Get("default")
	txns, warns, err := d.Txns(context.Background(), "", synthFrom, synthTo)
	if err != nil || len(txns) == 0 {
		t.Fatalf("txns: %d %v", len(txns), err)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], `owner-pay classification may be incomplete: holder "business" could not be read`) || strings.Contains(warns[0], "business-token") {
		t.Errorf("warnings: %v", warns)
	}
}

func TestTxnsClassifySpaceLegsAndSkipSavingsGoals(t *testing.T) {
	at := func(d int) time.Time { return time.Date(2026, 5, d, 10, 0, 0, 0, time.UTC) }
	gbp := func(v int64) starling.Money { return starling.Money{Currency: "GBP", MinorUnits: v} }
	item := func(uid, cat, dir, source, cpType, cpUID string, day int) starling.FeedItem {
		return starling.FeedItem{UID: uid, CategoryUID: cat, Direction: dir, Source: source, Status: "SETTLED", Amount: gbp(1000),
			CounterPartyType: cpType, CounterPartyUID: cpUID, CounterPartyName: "X", TransactionTime: at(day)}
	}
	f := starlingtest.Fixture{
		Holder: starling.AccountHolder{UID: "h", Type: "INDIVIDUAL"}, Name: "J SMITH",
		Accounts: []starling.Account{{UID: "acc", Name: "Personal", Currency: "GBP", DefaultCategory: "main"}},
		Spaces:   map[string][]starling.Space{"acc": {{UID: "bills", Name: "Bills Pot", Kind: "spending", Category: "bills"}, {UID: "goal", Name: "Holiday", Kind: "savings", Category: "goal"}}},
		Feed: map[string][]starling.FeedItem{
			"acc/main":  {item("out-leg", "main", "OUT", "INTERNAL_TRANSFER", "CATEGORY", "bills", 3)},
			"acc/bills": {item("in-leg", "bills", "IN", "INTERNAL_TRANSFER", "CATEGORY", "main", 3), item("spend", "bills", "OUT", "MASTER_CARD", "MERCHANT", "m1", 5)},
			"acc/goal":  {item("goal-leg", "goal", "IN", "INTERNAL_TRANSFER", "CATEGORY", "main", 3)},
		},
	}
	srv := starlingtest.New(t, f)
	h := newTestHolders(config.Starling{APIURL: srv.URL, Timeout: time.Second, CacheTTL: time.Minute, Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}}})
	d, _ := h.Get("default")
	txns, warns, err := d.Txns(context.Background(), "Personal", at(1), at(20))
	if err != nil || len(warns) != 0 {
		t.Fatalf("txns: %v %v", err, warns)
	}
	got := map[string]string{}
	for _, x := range txns {
		got[x.UID] = string(x.Class)
	}
	want := map[string]string{"out-leg": "internal", "in-leg": "internal", "spend": "spending"}
	if len(got) != len(want) {
		t.Fatalf("txns: %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q (%v)", k, got[k], v, got)
		}
	}
	for _, r := range srv.Requests() {
		if strings.Contains(r, "/category/goal") {
			t.Errorf("savings goal feed fetched: %s", r)
		}
	}
}
