//go:build sandbox

package starling_test

// An opt-in smoke test against Starling's sandbox API. It checks that every
// typed endpoint decodes and that assumptions made about the real API hold.
// Run it with:
//
//	STARLING_SANDBOX_TOKEN=... go test -tags sandbox -v ./internal/starling/
//
// The token is a sandbox personal access token and must never be committed.

import (
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/analysis"
	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

const sandboxURL = "https://api-sandbox.starlingbank.com"

// count tallies how many of n items have a field populated.
type count struct{ n, set int }

func (c *count) add(ok bool) {
	c.n++
	if ok {
		c.set++
	}
}

func TestSandboxSmoke(t *testing.T) {
	token := os.Getenv("STARLING_SANDBOX_TOKEN")
	if token == "" {
		t.Skip("STARLING_SANDBOX_TOKEN is not set: create a sandbox token at developer.starlingbank.com and set it to run this test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c := starling.New(config.Holder{Name: "sandbox", Token: token}, config.Starling{APIURL: sandboxURL, Timeout: 30 * time.Second})

	// must stops the test, naming the endpoint, when a call errors: only for
	// the calls everything else depends on (identity, accounts, balance).
	must := func(path string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %s", path, c.Redact(err.Error()))
		}
	}
	// soft records a failure with the endpoint path and carries on, so one run
	// reports every finding.
	soft := func(path string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: %s", path, c.Redact(err.Error()))
		}
	}

	id, err := c.Identity(ctx)
	must("GET /api/v2/personal-access-token", err)
	t.Logf("token: holder %s, scopes %v", id.AccountHolderUID, id.Scopes)
	holder, err := c.AccountHolder(ctx)
	soft("GET /api/v2/account-holder", err)
	if holder.UID == "" || holder.Type == "" {
		t.Errorf("account-holder: uid/type empty: %+v", holder)
	}
	name, err := c.HolderName(ctx)
	soft("GET /api/v2/account-holder/name", err)
	t.Logf("holder type %s, name present: %v", holder.Type, name != "")

	accts, err := c.Accounts(ctx)
	must("GET /api/v2/accounts", err)
	if len(accts) == 0 {
		t.Fatal("accounts: the sandbox returned no accounts")
	}
	cards, err := c.Cards(ctx)
	soft("GET /api/v2/cards", err)
	t.Logf("cards: %d", len(cards))
	payees, err := c.Payees(ctx)
	soft("GET /api/v2/payees", err)
	t.Logf("payees: %d", len(payees))

	now := time.Now()
	from := now.AddDate(-2, 0, 0)
	var (
		fields                                          = map[string]*count{}
		standing, standingPayee, sched, schedCategory   count
		mandates, mandateCategory                       count
		spaceFeedOK, spaceFeedItems, spaceCategoryMatch int
		allTxns, allSettled                             []ledger.Txn
	)
	for _, k := range []string{"direction", "status", "source", "counterPartyType", "counterPartyName", "spendingCategory", "transactionTime", "amount"} {
		fields[k] = &count{}
	}

	for _, a := range accts {
		prefix := "account " + a.Name
		if a.UID == "" || a.DefaultCategory == "" || a.Currency == "" {
			t.Errorf("%s: GET /api/v2/accounts: uid/defaultCategory/currency empty: %+v", prefix, a)
		}
		bal, err := c.Balance(ctx, a.UID)
		must("GET /api/v2/accounts/{uid}/balance", err)
		if bal.Effective.Currency == "" {
			t.Errorf("%s: balance: effective balance has no currency", prefix)
		}
		ids, err := c.Identifiers(ctx, a.UID)
		soft("GET /api/v2/accounts/{uid}/identifiers", err)
		t.Logf("%s: identifiers present: account number %v, IBAN %v", prefix, ids.AccountNumber != "", ids.IBAN != "")

		spaces, err := c.Spaces(ctx, a.UID)
		soft("GET /api/v2/account/{uid}/spaces", err)
		spaceNames := map[string]string{}
		for _, s := range spaces {
			spaceNames[s.Category] = s.Name
		}
		t.Logf("%s: %d spaces", prefix, len(spaces))

		items, err := c.Feed(ctx, a.UID, a.DefaultCategory, from, now)
		soft("GET /api/v2/feed/account/{uid}/category/{defaultCategory}/transactions-between", err)
		t.Logf("%s: %d feed items in the last two years", prefix, len(items))
		rules := ledger.Rules{HolderType: holder.Type, HolderName: name, Spaces: spaceNames, OwnAccountUIDs: map[string]bool{a.UID: true}}
		acct := ledger.Account{UID: a.UID, Name: a.Name}
		all := items

		// Assumption: a space's UID works as the feed categoryUid.
		for _, s := range spaces {
			path := "GET /api/v2/feed/account/{uid}/category/{space " + s.Kind + " uid}/transactions-between"
			sf, err := c.Feed(ctx, a.UID, s.UID, from, now)
			if err != nil {
				t.Errorf("ASSUMPTION WRONG (space UID is a feed categoryUid): %s: %s", path, c.Redact(err.Error()))
				continue
			}
			spaceFeedOK++
			spaceFeedItems += len(sf)
			if len(sf) == 0 {
				t.Logf("FINDING space %q (%s): the feed request was accepted but returned 0 items, so 'space UID is a feed categoryUid' is UNPROVEN for it", s.Name, s.Kind)
			}
			for _, it := range sf {
				if it.CategoryUID == s.UID {
					spaceCategoryMatch++
				} else if it.CategoryUID != "" {
					t.Errorf("ASSUMPTION WRONG: %s: item %s has categoryUid %s, want the space UID %s", path, it.UID, it.CategoryUID, s.UID)
				}
			}
			all = append(all, sf...)
		}

		// Assumption: standing orders carry payeeUid; scheduled payments carry categoryUid.
		cats := []string{a.DefaultCategory}
		for _, s := range spaces {
			cats = append(cats, s.UID)
		}
		for _, cat := range cats {
			sos, err := c.StandingOrders(ctx, a.UID, cat)
			soft("GET /api/v2/payments/local/account/{uid}/category/{cat}/standing-orders", err)
			for _, so := range sos {
				standing.add(true)
				standingPayee.add(so.PayeeUID != "")
				if so.UID != "" {
					_, err := c.StandingOrderUpcoming(ctx, a.UID, cat, so.UID, 3)
					soft("GET .../standing-orders/{uid}/upcoming-payments", err)
				}
			}
		}
		ms, err := c.Mandates(ctx, a.UID)
		soft("GET /api/v2/direct-debit/mandates/account/{uid}", err)
		for _, m := range ms {
			mandates.add(true)
			mandateCategory.add(m.CategoryUID != "")
			_, err := c.MandatePayments(ctx, m.UID, from)
			soft("GET /api/v2/direct-debit/mandates/{uid}/payments", err)
		}

		// FeedItem fields the classifier relies on.
		for _, it := range all {
			fields["direction"].add(it.Direction != "")
			fields["status"].add(it.Status != "")
			fields["source"].add(it.Source != "")
			fields["counterPartyType"].add(it.CounterPartyType != "")
			fields["counterPartyName"].add(it.CounterPartyName != "")
			fields["spendingCategory"].add(it.SpendingCategory != "")
			fields["transactionTime"].add(!it.TransactionTime.IsZero())
			fields["amount"].add(it.Amount.Currency != "")
			if it.UID == "" || it.CategoryUID == "" {
				t.Errorf("%s: feed item has empty uid/categoryUid: %+v", prefix, it)
			}
		}
		txns := ledger.Classify(all, acct, rules)
		allTxns = append(allTxns, txns...)
		// Balance reconstruction uses only this account's main-feed settled items.
		var mainSettled []ledger.Txn
		for _, x := range ledger.Classify(items, acct, rules) {
			if !x.Pending {
				mainSettled = append(mainSettled, x)
			}
		}
		allSettled = append(allSettled, mainSettled...)
		h := analysis.ReconstructBalance(bal.Cleared, mainSettled, now.AddDate(0, 0, -90), now)
		t.Logf("%s: reconstructed %d days of balance from %d settled main-feed items", prefix, len(h.Days), len(mainSettled))

		// Feed export: are items dated on the end day included?
		exportEndDay(t, ctx, c, a, items)

		// Item-level endpoints, on one item.
		if len(items) > 0 {
			it := items[0]
			if _, err := c.FeedItem(ctx, a.UID, it.CategoryUID, it.UID); err != nil {
				t.Errorf("%s: GET .../feed-item/{uid}: %s", prefix, c.Redact(err.Error()))
			}
			// These return 404 for items without a card payment or attachment; log only.
			if _, err := c.MastercardDetails(ctx, a.UID, it.CategoryUID, it.UID); err != nil {
				t.Logf("%s: mastercard details for one item: %s", prefix, c.Redact(err.Error()))
			}
			if _, err := c.Attachments(ctx, a.UID, it.CategoryUID, it.UID); err != nil {
				t.Logf("%s: attachments for one item: %s", prefix, c.Redact(err.Error()))
			}
		}
	}

	// Payee endpoints take the payee's account (payeeAccountUid from the payees
	// list), not the holder's: Starling answers a holder account with a 403.
	for _, p := range payees {
		for _, pa := range p.Accounts {
			sps, err := c.ScheduledPayments(ctx, p.UID, pa.UID)
			soft("GET /api/v2/payees/{uid}/account/{payeeAccountUid}/scheduled-payments", err)
			for _, sp := range sps {
				sched.add(true)
				schedCategory.add(sp.CategoryUID != "")
			}
			_, err = c.PayeePayments(ctx, p.UID, pa.UID, from)
			soft("GET /api/v2/payees/{uid}/account/{payeeAccountUid}/payments", err)
		}
	}

	// Report the assumptions.
	t.Logf("FINDING space feeds: %d fetched by space UID without error, %d items, %d carrying the space UID as categoryUid", spaceFeedOK, spaceFeedItems, spaceCategoryMatch)
	presence := func(what string, total, set count) {
		t.Helper()
		t.Logf("FINDING %s: %d present, %d with the field", what, total.n, set.set)
		if total.n > 0 && set.set == 0 {
			t.Errorf("ASSUMPTION WRONG: %s: none of %d carry the field", what, total.n)
		}
	}
	presence("standing orders payeeUid", standing, standingPayee)
	presence("scheduled payments categoryUid", sched, schedCategory)
	presence("mandates categoryUid", mandates, mandateCategory)
	for k, v := range fields {
		t.Logf("FINDING feed item %s: populated on %d of %d", k, v.set, v.n)
		required := k == "direction" || k == "status" || k == "transactionTime" || k == "amount"
		switch {
		case v.n == 0:
		case required && v.set < v.n:
			t.Errorf("ASSUMPTION WRONG: feed item field %s is empty on %d of %d items (check wireFeedItem in endpoints.go)", k, v.n-v.set, v.n)
		case v.set == 0:
			t.Logf("FINDING feed item %s is empty on all %d items: the sandbox data may be sparse, or the decoder may be wrong", k, v.n)
		}
	}

	// The analysis functions run over what was fetched.
	period := analysis.Period{Label: "last two years", From: from, To: now}
	sum := analysis.Summarise(allTxns, nil, analysis.SummaryOptions{Period: period, GroupBy: "category", Direction: "both"})
	recurring := analysis.FindRecurring(allTxns, now, "out")
	income := analysis.FindIncome(allTxns, now)
	unusual := analysis.FindUnusual(allTxns, nil, period, recurring)
	t.Logf("analysis: %d txns (%d settled); summary %d currencies, %d exclusions; %d recurring, %d income streams, %d unusual",
		len(allTxns), len(allSettled), len(sum.Currencies), len(sum.Excluded), len(recurring), len(income), len(unusual))
}

// exportEndDay exports a few days ending on the day of the newest feed item and
// logs whether that end day is in the CSV.
func exportEndDay(t *testing.T, ctx context.Context, c *starling.Client, a starling.Account, items []starling.FeedItem) {
	t.Helper()
	london, _ := time.LoadLocation("Europe/London")
	var newest *starling.FeedItem
	for i := range items {
		it := &items[i]
		if it.Status == "SETTLED" && !it.TransactionTime.IsZero() && (newest == nil || it.TransactionTime.After(newest.TransactionTime)) {
			newest = it
		}
	}
	if newest == nil {
		t.Logf("FINDING feed export end date: no settled item to test with on %s", a.Name)
		return
	}
	end := newest.TransactionTime.In(london)
	csv_, err := c.FeedExport(ctx, a.UID, end.AddDate(0, 0, -3), end)
	if err != nil {
		t.Errorf("GET /api/v2/accounts/{uid}/feed-export: %s", c.Redact(err.Error()))
		return
	}
	if strings.TrimSpace(csv_) == "" {
		t.Errorf("GET /api/v2/accounts/{uid}/feed-export: empty CSV for %s to %s", end.AddDate(0, 0, -3).Format("2006-01-02"), end.Format("2006-01-02"))
		return
	}
	rd := csv.NewReader(strings.NewReader(csv_))
	rd.FieldsPerRecord = -1 // rows may have a different number of fields from the header
	rows, err := rd.ReadAll()
	if err != nil || len(rows) < 1 {
		t.Errorf("GET /api/v2/accounts/{uid}/feed-export: CSV did not parse (%s); first line %q", c.Redact(fmt.Sprint(err)), c.Redact(firstLine(csv_)))
		return
	}
	header := rows[0]
	col := -1
	for i, h := range header {
		if strings.Contains(strings.ToLower(h), "date") {
			col = i
			break
		}
	}
	if col < 0 {
		t.Logf("FINDING feed export end date: no date column in header %q, cannot tell", c.Redact(strings.Join(header, ",")))
		return
	}
	layouts := []string{"02/01/2006", "2006-01-02", "2006-01-02T15:04:05Z07:00", "2006-01-02T15:04:05.000Z07:00"}
	endDay := end.Format("2006-01-02")
	onEnd, parsed := 0, 0
	format := ""
	for _, r := range rows[1:] {
		if col >= len(r) {
			continue
		}
		for _, l := range layouts {
			if d, err := time.Parse(l, r[col]); err == nil {
				parsed++
				format = l
				if d.Format("2006-01-02") == endDay {
					onEnd++
				}
				break
			}
		}
	}
	t.Logf("FINDING feed export: header %q, date column %q, date format %q, %d of %d rows parsed", c.Redact(strings.Join(header, ",")), header[col], format, parsed, len(rows)-1)
	switch {
	case parsed == 0:
		t.Logf("FINDING feed export end date: no date parsed (first data row %q), cannot tell", c.Redact(strings.Join(firstRow(rows), ",")))
	case onEnd > 0:
		t.Logf("FINDING feed export end date is INCLUSIVE: %d rows dated %s when end=%s (the client sends London dates)", onEnd, endDay, endDay)
	default:
		t.Logf("FINDING feed export end date is EXCLUSIVE: no rows dated %s when end=%s, though the feed has an item that day", endDay, endDay)
	}
}

func firstRow(rows [][]string) []string {
	if len(rows) > 1 {
		return rows[1]
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
