package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/starling/starlingtest"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

type txnRowOut struct {
	UID, Account, Date, Counterparty, Amount, Direction, Status, Category, Class, Reason, Space, Note string
	Pending, HasReceipt                                                                               bool
	CategoryUid                                                                                       string
}

type txnListOut struct {
	Total, Returned int
	Items           []txnRowOut
	Warnings        []string
}

func listTxns(t *testing.T, args map[string]any) txnListOut {
	t.Helper()
	h, _ := testHolders(t, false)
	return listTxnsWith(t, h, args)
}

func listTxnsWith(t *testing.T, h *Holders, args map[string]any) txnListOut {
	t.Helper()
	text, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_list_transactions", args)
	if isErr {
		t.Fatal(text)
	}
	var out txnListOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err, text)
	}
	return out
}

func TestListTransactionsFilters(t *testing.T) {
	h, _ := testHolders(t, false)
	base := map[string]any{"period": "2026-06", "limit": 1000}
	all := listTxnsWith(t, h, base)
	if all.Total < 20 || all.Total != all.Returned {
		t.Fatalf("total %d returned %d", all.Total, all.Returned)
	}
	for i, r := range all.Items {
		if r.UID == "" || r.Date == "" || r.Class == "" || r.Reason == "" || !strings.HasPrefix(r.Date, "2026-06") {
			t.Fatalf("row %+v", r)
		}
		if i > 0 && r.Date > all.Items[i-1].Date {
			t.Fatal("not newest first")
		}
	}
	// Pick values that exist so each filter has something to find.
	first := all.Items[0]
	var out, in, withSpace, withCat *txnRowOut
	for i := range all.Items {
		r := &all.Items[i]
		switch {
		case r.Direction == "OUT" && out == nil:
			out = r
		case r.Direction == "IN" && in == nil:
			in = r
		}
		if r.Space != "" && withSpace == nil {
			withSpace = r
		}
		if r.Category != "Uncategorised" && withCat == nil {
			withCat = r
		}
	}
	if out == nil || in == nil {
		t.Fatal("synthetic month lacks money in or out")
	}
	check := func(name string, extra map[string]any, keep func(txnRowOut) bool) txnListOut {
		t.Helper()
		args := map[string]any{"period": "2026-06", "limit": 1000}
		for k, v := range extra {
			args[k] = v
		}
		got := listTxnsWith(t, h, args)
		want := 0
		for _, r := range all.Items {
			if keep(r) {
				want++
			}
		}
		if got.Total != want || want == 0 || got.Total >= all.Total && name != "class" && name != "status" {
			t.Errorf("%s: total %d, want %d of %d", name, got.Total, want, all.Total)
		}
		for _, r := range got.Items {
			if !keep(r) {
				t.Errorf("%s: unexpected %+v", name, r)
			}
		}
		return got
	}
	check("direction", map[string]any{"direction": "out"}, func(r txnRowOut) bool { return r.Direction == "OUT" })
	check("status", map[string]any{"status": first.Status}, func(r txnRowOut) bool { return r.Status == first.Status })
	check("class", map[string]any{"class": first.Class}, func(r txnRowOut) bool { return r.Class == first.Class })
	cp := strings.ToLower(first.Counterparty)[:3]
	check("counterparty", map[string]any{"counterparty": cp}, func(r txnRowOut) bool { return strings.Contains(strings.ToLower(r.Counterparty), cp) })
	check("category", map[string]any{"category": strings.ToUpper(withCat.Category)}, func(r txnRowOut) bool { return r.Category == withCat.Category })
	if withSpace != nil {
		check("space", map[string]any{"space": withSpace.Space}, func(r txnRowOut) bool { return r.Space == withSpace.Space })
	}
	// Amount bounds compare size and are inclusive.
	min := out.Amount
	check("min_amount", map[string]any{"min_amount": min}, func(r txnRowOut) bool { return cmpMoney(t, r.Amount, min) >= 0 })
	check("max_amount", map[string]any{"max_amount": min}, func(r txnRowOut) bool { return cmpMoney(t, r.Amount, min) <= 0 })
	// Country and receipts: synthetic items are GB, almost all, and none has a receipt.
	if got := listTxnsWith(t, h, map[string]any{"period": "2026-06", "country": "gb", "limit": 1000}); got.Total == 0 || got.Total > all.Total {
		t.Errorf("country gb: %d of %d", got.Total, all.Total)
	}
	if got := listTxnsWith(t, h, map[string]any{"period": "2026-06", "country": "FR"}); got.Total != 0 {
		t.Errorf("country FR: %d", got.Total)
	}
	if got := listTxnsWith(t, h, map[string]any{"period": "2026-06", "has_receipt": true}); got.Total != 0 {
		t.Errorf("has_receipt true: %d", got.Total)
	}
	if got := listTxnsWith(t, h, map[string]any{"period": "2026-06", "has_receipt": false, "limit": 1000}); got.Total != all.Total {
		t.Errorf("has_receipt false: %d of %d", got.Total, all.Total)
	}
}

// cmpMoney compares two amounts such as "£1,234.56" by size.
func cmpMoney(t *testing.T, a, b string) int {
	t.Helper()
	x, _, err1 := parseAmount("a", strings.TrimPrefix(a, "-"))
	y, _, err2 := parseAmount("b", strings.TrimPrefix(b, "-"))
	if err1 != nil || err2 != nil {
		t.Fatal(a, b, err1, err2)
	}
	switch {
	case x < y:
		return -1
	case x > y:
		return 1
	}
	return 0
}

func TestListTransactionsPaging(t *testing.T) {
	h, _ := testHolders(t, false)
	all := listTxnsWith(t, h, map[string]any{"period": "2026-06", "limit": 1000})
	p1 := listTxnsWith(t, h, map[string]any{"period": "2026-06", "limit": 5})
	p2 := listTxnsWith(t, h, map[string]any{"period": "2026-06", "limit": 5, "offset": 5})
	if p1.Total != all.Total || p1.Returned != 5 || p2.Returned != 5 {
		t.Fatalf("paging %d/%d/%d", p1.Total, p1.Returned, p2.Returned)
	}
	for i := 0; i < 5; i++ {
		if p1.Items[i].UID != all.Items[i].UID || p2.Items[i].UID != all.Items[5+i].UID {
			t.Fatal("pages do not follow the full list")
		}
	}
	if end := listTxnsWith(t, h, map[string]any{"period": "2026-06", "offset": all.Total + 10}); end.Returned != 0 || end.Total != all.Total {
		t.Errorf("past the end: %+v", end)
	}
	def := listTxnsWith(t, h, map[string]any{"period": "2025-12-01..2026-11-29"})
	if def.Returned != 100 || def.Total <= 100 {
		t.Errorf("default limit: %d of %d", def.Returned, def.Total)
	}
}

func TestListTransactionsFieldsAndErrors(t *testing.T) {
	h, _ := testHolders(t, false)
	session := connect(t, NewServer(h, config.AllTools(), nil))
	text, isErr := callTool(t, session, "starling_list_transactions", map[string]any{"period": "2026-06", "limit": 2, "fields": []string{"date", "amount"}})
	if isErr {
		t.Fatal(text)
	}
	var out struct{ Items []map[string]any }
	if err := json.Unmarshal([]byte(text), &out); err != nil || len(out.Items) != 2 || len(out.Items[0]) != 2 {
		t.Fatalf("fields: %v %s", err, text)
	}
	for args, want := range map[string]string{
		`{"min_amount":"abc"}`:                  "min_amount",
		`{"max_amount":"-5"}`:                   "max_amount",
		`{"min_amount":"20","max_amount":"10"}`: "larger",
		`{"class":"bogus"}`:                     "class", `{"status":"bogus"}`: "status", `{"min_amount":"€5"}`: "GBP", `{"direction":"sideways"}`: "direction",
		`{"fields":["nope"]}`:                 "unknown field",
		`{"period":"whenever"}`:               "",
		`{"limit":-1}`:                        "negative",
		`{"account":"nonexistent"}`:           "no account",
		`{"period":"2010-01-01..2020-01-01"}`: "6 years",
	} {
		var a map[string]any
		_ = json.Unmarshal([]byte(args), &a)
		text, isErr := callTool(t, session, "starling_list_transactions", a)
		if !isErr || !strings.Contains(text, want) {
			t.Errorf("%s: error=%v %q, want %q", args, isErr, text, want)
		}
	}
}

func TestParseAmount(t *testing.T) {
	for in, want := range map[string]int64{"12.5": 1250, "£12.50": 1250, " €3 ": 300, "1,234.5": 123450, "0.05": 5, "7": 700} {
		if got, _, err := parseAmount("x", in); err != nil || got != want {
			t.Errorf("%q: %d %v", in, got, err)
		}
	}
	for _, in := range []string{"abc", "", "-1", "1.234", "£", "1.2.3", "12 pounds", "1,2", "12,34", "1,23,456"} {
		if _, _, err := parseAmount("x", in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestListTransactionsWarnsWhenOtherHolderUnreadable(t *testing.T) {
	h, servers := testHolders(t, false)
	servers["ltd"].Close()
	out := listTxnsWith(t, h, map[string]any{"period": "2026-06", "limit": 1})
	if len(out.Warnings) == 0 || !strings.Contains(out.Warnings[0], "ltd") {
		t.Errorf("warnings: %v", out.Warnings)
	}
}

func TestGetTransaction(t *testing.T) {
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	f := fixtureFrom(p, "INDIVIDUAL", "010203", "04050607", "account:read")
	acct := p.Accounts[0].UID
	var item starling.FeedItem
	var cat string
	for k, items := range f.Feed {
		for _, it := range items {
			if strings.HasPrefix(k, acct+"/") && it.Source == "MASTER_CARD" && it.Status == "SETTLED" && item.UID == "" {
				item, cat = it, strings.SplitN(k, "/", 2)[1]
			}
		}
	}
	if item.UID == "" {
		t.Fatal("no card payment in the synthetic history")
	}
	f.Mastercard = map[string]map[string]any{item.UID: {"merchantCategoryCode": "5411"}}
	f.Attachments = map[string][]map[string]any{item.UID: {{"feedItemAttachmentUid": "att-1"}}}
	item.HasAttachment = true
	srv := starlingtest.New(t, f)
	h := newTestHolders(config.Starling{APIURL: srv.URL, Timeout: time.Second, CacheTTL: time.Minute, Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}}})
	session := connect(t, NewServer(h, config.AllTools(), nil))
	args := map[string]any{"account": acct, "category_uid": cat, "feed_item_uid": item.UID}
	text, isErr := callTool(t, session, "starling_get_transaction", args)
	if isErr {
		t.Fatal(text)
	}
	var out struct {
		Transaction map[string]any
		Mastercard  map[string]any
		Notes       []string
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if out.Transaction["uid"] != item.UID || out.Transaction["class"] != "spending" || out.Transaction["reason"] == "" ||
		out.Transaction["amount"] != money(item.Amount) || out.Mastercard["merchantCategoryCode"] != "5411" {
		t.Errorf("transaction: %s", text)
	}
	if text, isErr = callTool(t, session, "starling_get_transaction", map[string]any{"category_uid": cat, "feed_item_uid": item.UID}); !isErr || !strings.Contains(text, "required") {
		t.Errorf("missing account: %v %s", isErr, text)
	}
	args["feed_item_uid"] = "nope"
	if text, isErr = callTool(t, session, "starling_get_transaction", args); !isErr {
		t.Errorf("unknown item accepted: %s", text)
	}
}

func TestGetTransactionNotesMissingScopes(t *testing.T) {
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	f := fixtureFrom(p, "INDIVIDUAL", "010203", "04050607", "account:read")
	var item starling.FeedItem
	var cat string
	for k, items := range f.Feed {
		for _, it := range items {
			if strings.HasPrefix(k, p.Accounts[0].UID+"/") && it.Source == "MASTER_CARD" && it.Status == "SETTLED" {
				item, cat = it, strings.SplitN(k, "/", 2)[1]
			}
		}
	}
	if item.UID == "" {
		t.Skip("no card payment in the synthetic history")
	}
	// The mock has no card details for the item: the tool says so rather than failing.
	srv := starlingtest.New(t, f)
	h := newTestHolders(config.Starling{APIURL: srv.URL, Timeout: time.Second, CacheTTL: time.Minute, Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}}})
	text, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_get_transaction",
		map[string]any{"account": p.Accounts[0].UID, "category_uid": cat, "feed_item_uid": item.UID})
	if isErr || !strings.Contains(text, "card payment details not available") {
		t.Errorf("notes: %v %s", isErr, text)
	}
}

func TestExportTransactions(t *testing.T) {
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	f := fixtureFrom(p, "INDIVIDUAL", "010203", "04050607", "account:read")
	f.Export = "Date,Counter Party,Amount\n2026-06-01,SHOP,-1.00\n"
	srv := starlingtest.New(t, f)
	h := newTestHolders(config.Starling{APIURL: srv.URL, Timeout: time.Second, CacheTTL: time.Minute, Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}}})
	session := connect(t, NewServer(h, config.AllTools(), nil))
	text, isErr := callTool(t, session, "starling_export_transactions", map[string]any{"period": "2026-06"})
	var out struct{ CSV, Note string }
	if err := json.Unmarshal([]byte(text), &out); isErr || err != nil || out.CSV != f.Export || out.Note != "" {
		t.Fatalf("export: %v %v %s", isErr, err, text)
	}
	// Over 1 MiB is cut at a line boundary, with a note.
	line := "2026-06-01,SHOP,-1.00\n"
	f.Export = "Date,Counter Party,Amount\n" + strings.Repeat(line, (maxExportBytes/len(line))+50)
	srv2 := starlingtest.New(t, f)
	h2 := newTestHolders(config.Starling{APIURL: srv2.URL, Timeout: time.Second, CacheTTL: time.Minute, Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}}})
	text, isErr = callTool(t, connect(t, NewServer(h2, config.AllTools(), nil)), "starling_export_transactions", map[string]any{"period": "2026-06"})
	if err := json.Unmarshal([]byte(text), &out); isErr || err != nil {
		t.Fatalf("export: %v %v", isErr, err)
	}
	if len(out.CSV) > maxExportBytes || !strings.HasSuffix(out.CSV, "\n") || !strings.Contains(out.Note, "truncated") {
		t.Errorf("truncation: %d bytes, note %q", len(out.CSV), out.Note)
	}
}

func singleHolder(t *testing.T, f starlingtest.Fixture) (*Holders, *starlingtest.Server) {
	t.Helper()
	srv := starlingtest.New(t, f)
	return newTestHolders(config.Starling{APIURL: srv.URL, Timeout: time.Second, CacheTTL: time.Minute,
		Holders: []config.Holder{{Name: "default", Token: "personal-token-0123456789"}}}), srv
}

func TestExportUsesUKDays(t *testing.T) {
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	f := fixtureFrom(p, "INDIVIDUAL", "010203", "04050607", "account:read")
	f.Export = "Date,Counter Party\n"
	h, srv := singleHolder(t, f)
	session := connect(t, NewServer(h, config.AllTools(), nil))
	for period, want := range map[string]string{"2026-06": "end=2026-06-30&start=2026-06-01", "2026-01": "end=2026-01-31&start=2026-01-01"} {
		if text, isErr := callTool(t, session, "starling_export_transactions", map[string]any{"period": period}); isErr {
			t.Fatal(text)
		}
		var found bool
		for _, r := range srv.Requests() {
			found = found || strings.Contains(r, "feed-export") && strings.Contains(r, want)
		}
		if !found {
			t.Errorf("%s: no request with %s in %v", period, want, srv.Requests())
		}
	}
}

func TestExportRedactsToken(t *testing.T) {
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	f := fixtureFrom(p, "INDIVIDUAL", "010203", "04050607", "account:read")
	f.Export = "Date,Note\n2026-06-01,personal-token-0123456789\n"
	h, _ := singleHolder(t, f)
	text, _ := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_export_transactions", map[string]any{"period": "2026-06"})
	if strings.Contains(text, "personal-token-0123456789") {
		t.Errorf("token leaked: %s", text)
	}
}

func TestGetTransactionRejectsBadUIDs(t *testing.T) {
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	h, srv := singleHolder(t, fixtureFrom(p, "INDIVIDUAL", "010203", "04050607", "account:read"))
	text, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_get_transaction",
		map[string]any{"account": p.Accounts[0].UID, "category_uid": p.Accounts[0].DefaultCategory, "feed_item_uid": "x/mastercard"})
	if !isErr || !strings.Contains(text, "invalid identifier") {
		t.Errorf("%v %s", isErr, text)
	}
	for _, r := range srv.Requests() {
		if strings.Contains(r, "x/mastercard") {
			t.Errorf("request sent: %s", r)
		}
	}
}

func TestIgnoredRowsAreHiddenByDefault(t *testing.T) {
	h, _ := testHolders(t, false)
	args := func(extra map[string]any) map[string]any {
		a := map[string]any{"period": "2025-12-01..2026-11-29", "limit": 1000}
		for k, v := range extra {
			a[k] = v
		}
		return a
	}
	for _, r := range listTxnsWith(t, h, args(nil)).Items {
		if r.Class == "ignored" {
			t.Fatalf("ignored row listed: %+v", r)
		}
	}
	ign := listTxnsWith(t, h, args(map[string]any{"class": "ignored"}))
	if ign.Total == 0 {
		t.Fatal("no ignored rows in the synthetic year")
	}
	st := ign.Items[0].Status
	if got := listTxnsWith(t, h, args(map[string]any{"status": st})); got.Total == 0 {
		t.Errorf("status %s hides its rows", st)
	}
}

func TestCounterpartyMatchIgnoresPunctuationAndCase(t *testing.T) {
	h, _ := testHolders(t, false)
	all := listTxnsWith(t, h, map[string]any{"period": "2026-06", "limit": 1000})
	var name string
	for _, r := range all.Items {
		if strings.ContainsAny(r.Counterparty, " .'") {
			name = r.Counterparty
			break
		}
	}
	if name == "" {
		t.Skip("no multi-word counterparty")
	}
	q := strings.ToLower(strings.ReplaceAll(name, " ", "  "))
	q = strings.NewReplacer(".", "", "'", "").Replace(q)
	if got := listTxnsWith(t, h, map[string]any{"period": "2026-06", "counterparty": q}); got.Total == 0 {
		t.Errorf("%q did not match %q", q, name)
	}
}

func TestEURAccount(t *testing.T) {
	p := synth.Generate(1, synth.Personal, synthFrom, synthTo)
	f := fixtureFrom(p, "INDIVIDUAL", "010203", "04050607", "account:read")
	eur := func(m starling.Money) starling.Money { m.Currency = "EUR"; return m }
	for i := range f.Accounts {
		f.Accounts[i].Currency = "EUR"
	}
	for k, items := range f.Feed {
		cp := append([]starling.FeedItem(nil), items...)
		for i := range cp {
			cp[i].Amount, cp[i].SourceAmount, cp[i].TotalFees = eur(cp[i].Amount), eur(cp[i].SourceAmount), eur(cp[i].TotalFees)
		}
		f.Feed[k] = cp
	}
	h, _ := singleHolder(t, f)
	all := listTxnsWith(t, h, map[string]any{"period": "2026-06", "limit": 1000})
	if all.Total == 0 || !strings.HasPrefix(strings.TrimPrefix(all.Items[0].Amount, "-"), "€") {
		t.Fatalf("EUR money output: %+v", all.Items)
	}
	if got := listTxnsWith(t, h, map[string]any{"period": "2026-06", "min_amount": "€12.50", "limit": 1000}); got.Total == 0 || got.Total >= all.Total {
		t.Errorf("€12.50 filter: %d of %d", got.Total, all.Total)
	}
	text, isErr := callTool(t, connect(t, NewServer(h, config.AllTools(), nil)), "starling_list_transactions", map[string]any{"period": "2026-06", "min_amount": "£12.50"})
	if !isErr || !strings.Contains(text, "EUR") {
		t.Errorf("£12.50 on a EUR account: %v %s", isErr, text)
	}
}
