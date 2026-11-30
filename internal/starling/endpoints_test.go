package starling_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/starling/starlingtest"
)

func gbp(n int64) starling.Money { return starling.Money{Currency: "GBP", MinorUnits: n} }

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

const (
	acct = "11111111-1111-1111-1111-111111111111"
	cat  = "22222222-2222-2222-2222-222222222222"
)

func fixture() starlingtest.Fixture {
	item := starling.FeedItem{
		UID: "item-1", CategoryUID: cat, Amount: gbp(1250), SourceAmount: gbp(1250), Direction: "OUT", Status: "SETTLED",
		Source: "MASTER_CARD", SourceSubType: "CONTACTLESS", CounterPartyType: "MERCHANT", CounterPartyUID: "cp-1",
		CounterPartyName: "Corner Cafe", CounterPartySortCode: "04-00-04", CounterPartyAccountNumber: "12345678",
		Reference: "Latte", Country: "GB", SpendingCategory: "EATING_OUT", UserNote: "lunch",
		TransactionTime: at("2024-03-01T12:00:00Z"), SettlementTime: at("2024-03-02T12:00:00Z"), UpdatedAt: at("2024-03-02T12:00:00Z"),
		HasReceipt: true, HasAttachment: true, TotalFees: gbp(5),
	}
	return starlingtest.Fixture{
		Holder: starling.AccountHolder{UID: "holder-1", Type: "SOLE_TRADER"}, Name: "J SMITH",
		Scopes:      []string{"account:read", "balance:read"},
		Accounts:    []starling.Account{{UID: acct, Name: "Personal", Type: "PRIMARY", Currency: "GBP", DefaultCategory: cat, CreatedAt: at("2020-01-02T03:04:05Z")}},
		Balances:    map[string]starling.Balance{acct: {Cleared: gbp(100000), Effective: gbp(99000), PendingTransactions: gbp(-1000), TotalCleared: gbp(150000), TotalEffective: gbp(149000)}},
		Identifiers: map[string]starling.Identifiers{acct: {AccountNumber: "12345678", SortCode: "60-83-71", IBAN: "GB00SMTH60837112345678", BIC: "SMTHGB2L"}},
		Spaces: map[string][]starling.Space{acct: {
			{UID: "goal-1", Category: "goal-1", Name: "Holiday", Kind: "savings", Balance: gbp(25000), Target: gbp(100000), SavedPercentage: 25},
			{UID: "space-1", Category: "space-1", Name: "Groceries", Kind: "spending", Balance: gbp(4000)},
		}},
		Feed:        map[string][]starling.FeedItem{acct + "/" + cat: {item}},
		Mastercard:  map[string]map[string]any{"item-1": {"mcc": 5812, "cardLast4": "4242"}},
		Attachments: map[string][]map[string]any{"item-1": {{"feedItemAttachmentUid": "att-1", "attachmentType": "pdf"}}},
		Export:      "Date,Counter Party\n01/03/2024,Corner Cafe\n",
		Mandates: []starling.Mandate{{UID: "m-1", Reference: "REF1", Originator: "SMITH CONSULTING LTD", Status: "LIVE", AccountUID: acct, CategoryUID: cat,
			Created: at("2023-01-01T00:00:00Z"), LastPayment: &starling.MandatePayment{Date: at("2024-02-01T00:00:00Z"), Amount: gbp(999)}}},
		MandatePayments: map[string][]starling.MandatePayment{"m-1": {
			{Date: at("2023-12-01T00:00:00Z"), Amount: gbp(999)}, {Date: at("2024-02-01T00:00:00Z"), Amount: gbp(999)}}},
		StandingOrders: map[string][]starling.StandingOrder{acct + "/" + cat: {{UID: "so-1", PayeeUID: "payee-1", Reference: "Rent", CategoryUID: cat,
			Amount: gbp(80000), Frequency: "MONTHLY", NextDate: at("2024-04-01T00:00:00Z")}}},
		Upcoming: map[string][]time.Time{"so-1": {at("2024-04-01T00:00:00Z"), at("2024-05-01T00:00:00Z"), at("2024-06-01T00:00:00Z")}},
		Payees: []starling.Payee{{UID: "payee-1", Name: "Landlord", Type: "INDIVIDUAL",
			Accounts: []starling.PayeeAccount{{UID: "pa-1", Description: "Main", SortCode: "112233", AccountNumber: "87654321"}}}},
		PayeePayments: map[string][]starling.FeedItem{"payee-1/pa-1": {
			{UID: "pay-1", Amount: gbp(80000), Reference: "Rent", TransactionTime: at("2024-03-01T00:00:00Z"), SpendingCategory: "RENT"}}},
		Scheduled: map[string][]starling.ScheduledPayment{"payee-1": {{PayeeUID: "payee-1", PayeeName: "Landlord", Reference: "Rent",
			Amount: gbp(80000), NextDate: at("2024-04-01T00:00:00Z"), Recurring: true}}},
		Cards: []starling.Card{{UID: "card-1", Last4: "4242", Enabled: true, Controls: map[string]bool{
			"pos": true, "atm": false, "online": true, "mobileWallet": true, "gambling": false, "magStripe": false}}},
	}
}

func TestEndpointsDecode(t *testing.T) {
	srv := starlingtest.New(t, fixture())
	c := newClient(srv.URL)
	ctx := context.Background()
	from, to := at("2024-01-01T00:00:00Z"), at("2024-12-31T00:00:00Z")

	t.Run("identity", func(t *testing.T) {
		id, err := c.Identity(ctx)
		if err != nil || id.AccountHolderUID != "holder-1" || id.ExpiresInSeconds != 3600 || len(id.Scopes) != 2 {
			t.Errorf("%+v %v", id, err)
		}
	})
	t.Run("account holder", func(t *testing.T) {
		h, err := c.AccountHolder(ctx)
		if err != nil || h.UID != "holder-1" || h.Type != "SOLE_TRADER" {
			t.Errorf("%+v %v", h, err)
		}
	})
	t.Run("holder name", func(t *testing.T) {
		n, err := c.HolderName(ctx)
		if err != nil || n != "J SMITH" {
			t.Errorf("%q %v", n, err)
		}
	})
	t.Run("accounts", func(t *testing.T) {
		a, err := c.Accounts(ctx)
		if err != nil || len(a) != 1 || a[0].UID != acct || a[0].Type != "PRIMARY" || a[0].DefaultCategory != cat ||
			a[0].Currency != "GBP" || !a[0].CreatedAt.Equal(at("2020-01-02T03:04:05Z")) {
			t.Errorf("%+v %v", a, err)
		}
	})
	t.Run("balance", func(t *testing.T) {
		b, err := c.Balance(ctx, acct)
		if err != nil || b.Cleared != gbp(100000) || b.Effective != gbp(99000) || b.PendingTransactions != gbp(-1000) ||
			b.TotalCleared != gbp(150000) || b.TotalEffective != gbp(149000) {
			t.Errorf("%+v %v", b, err)
		}
	})
	t.Run("identifiers", func(t *testing.T) {
		i, err := c.Identifiers(ctx, acct)
		if err != nil || i.AccountNumber != "12345678" || i.SortCode != "60-83-71" || i.IBAN != "GB00SMTH60837112345678" || i.BIC != "SMTHGB2L" {
			t.Errorf("%+v %v", i, err)
		}
	})
	t.Run("spaces", func(t *testing.T) {
		s, err := c.Spaces(ctx, acct)
		if err != nil || len(s) != 2 {
			t.Fatalf("%+v %v", s, err)
		}
		if g := s[0]; g.Kind != "savings" || g.UID != "goal-1" || g.Balance != gbp(25000) || g.Target != gbp(100000) || g.SavedPercentage != 25 || g.Category != "goal-1" {
			t.Errorf("goal %+v", g)
		}
		if sp := s[1]; sp.Kind != "spending" || sp.Name != "Groceries" || sp.Balance != gbp(4000) || sp.Category != "space-1" {
			t.Errorf("space %+v", sp)
		}
	})
	t.Run("feed", func(t *testing.T) {
		f, err := c.Feed(ctx, acct, cat, from, to)
		if err != nil || len(f) != 1 {
			t.Fatalf("%+v %v", f, err)
		}
		it := f[0]
		if it.UID != "item-1" || it.Amount != gbp(1250) || it.Direction != "OUT" || it.Status != "SETTLED" || it.CounterPartyName != "Corner Cafe" ||
			it.CounterPartySortCode != "04-00-04" || it.CounterPartyAccountNumber != "12345678" || it.SpendingCategory != "EATING_OUT" ||
			it.UserNote != "lunch" || !it.HasReceipt || !it.HasAttachment || it.TotalFees != gbp(5) || !it.SettlementTime.Equal(at("2024-03-02T12:00:00Z")) {
			t.Errorf("%+v", it)
		}
	})
	t.Run("feed item", func(t *testing.T) {
		it, err := c.FeedItem(ctx, acct, cat, "item-1")
		if err != nil || it.Reference != "Latte" || it.Source != "MASTER_CARD" || it.SourceSubType != "CONTACTLESS" || it.Country != "GB" {
			t.Errorf("%+v %v", it, err)
		}
	})
	t.Run("mastercard", func(t *testing.T) {
		m, err := c.MastercardDetails(ctx, acct, cat, "item-1")
		if err != nil || m["cardLast4"] != "4242" {
			t.Errorf("%v %v", m, err)
		}
	})
	t.Run("attachments", func(t *testing.T) {
		a, err := c.Attachments(ctx, acct, cat, "item-1")
		if err != nil || len(a) != 1 || a[0]["feedItemAttachmentUid"] != "att-1" {
			t.Errorf("%v %v", a, err)
		}
	})
	t.Run("feed export", func(t *testing.T) {
		s, err := c.FeedExport(ctx, acct, from, to)
		if err != nil || !strings.Contains(s, "Corner Cafe") {
			t.Errorf("%q %v", s, err)
		}
	})
	t.Run("mandates", func(t *testing.T) {
		m, err := c.Mandates(ctx, acct)
		if err != nil || len(m) != 1 || m[0].Originator != "SMITH CONSULTING LTD" || m[0].Status != "LIVE" || m[0].CategoryUID != cat ||
			m[0].LastPayment == nil || m[0].LastPayment.Amount != gbp(999) || !m[0].LastPayment.Date.Equal(at("2024-02-01T00:00:00Z")) ||
			!m[0].Created.Equal(at("2023-01-01T00:00:00Z")) || !m[0].Cancelled.IsZero() {
			t.Errorf("%+v %v", m, err)
		}
	})
	t.Run("mandate payments", func(t *testing.T) {
		p, err := c.MandatePayments(ctx, "m-1", at("2024-01-01T00:00:00Z"))
		if err != nil || len(p) != 1 || p[0].Amount != gbp(999) || !p[0].Date.Equal(at("2024-02-01T00:00:00Z")) {
			t.Errorf("%+v %v", p, err)
		}
	})
	t.Run("standing orders", func(t *testing.T) {
		s, err := c.StandingOrders(ctx, acct, cat)
		if err != nil || len(s) != 1 || s[0].UID != "so-1" || s[0].Frequency != "MONTHLY" || s[0].Amount != gbp(80000) ||
			s[0].Reference != "Rent" || s[0].PayeeUID != "payee-1" || !s[0].NextDate.Equal(at("2024-04-01T00:00:00Z")) {
			t.Errorf("%+v %v", s, err)
		}
	})
	t.Run("standing order upcoming", func(t *testing.T) {
		d, err := c.StandingOrderUpcoming(ctx, acct, cat, "so-1", 2)
		if err != nil || len(d) != 2 || !d[1].Equal(at("2024-05-01T00:00:00Z")) {
			t.Errorf("%v %v", d, err)
		}
	})
	t.Run("payees", func(t *testing.T) {
		p, err := c.Payees(ctx)
		if err != nil || len(p) != 1 || p[0].Name != "Landlord" || p[0].Type != "INDIVIDUAL" || len(p[0].Accounts) != 1 ||
			p[0].Accounts[0] != (starling.PayeeAccount{UID: "pa-1", Description: "Main", SortCode: "112233", AccountNumber: "87654321"}) {
			t.Errorf("%+v %v", p, err)
		}
	})
	t.Run("payee payments", func(t *testing.T) {
		p, err := c.PayeePayments(ctx, "payee-1", "pa-1", from)
		if err != nil || len(p) != 1 || p[0].UID != "pay-1" || p[0].Amount != gbp(80000) || p[0].SpendingCategory != "RENT" ||
			!p[0].TransactionTime.Equal(at("2024-03-01T00:00:00Z")) {
			t.Errorf("%+v %v", p, err)
		}
	})
	t.Run("scheduled payments", func(t *testing.T) {
		s, err := c.ScheduledPayments(ctx, "payee-1", "pa-1")
		if err != nil || len(s) != 1 || s[0].PayeeName != "Landlord" || s[0].Amount != gbp(80000) || !s[0].Recurring ||
			!s[0].NextDate.Equal(at("2024-04-01T00:00:00Z")) {
			t.Errorf("%+v %v", s, err)
		}
	})
	t.Run("payee endpoints refuse the holder's account", func(t *testing.T) {
		// The path takes the payee's account (payeeAccountUid), as the sandbox showed.
		_, err := c.PayeePayments(ctx, "payee-1", acct, from)
		var e *starling.Error
		if !errors.As(err, &e) || e.Status != 403 || !strings.Contains(err.Error(), "PayeeAccountUid") {
			t.Errorf("payments: %v", err)
		}
		if _, err := c.ScheduledPayments(ctx, "payee-1", acct); !errors.As(err, &e) || e.Status != 403 {
			t.Errorf("scheduled: %v", err)
		}
	})
	t.Run("cards", func(t *testing.T) {
		k, err := c.Cards(ctx)
		if err != nil || len(k) != 1 || k[0].UID != "card-1" || k[0].Last4 != "4242" || !k[0].Enabled ||
			!k[0].Controls["pos"] || k[0].Controls["atm"] || !k[0].Controls["mobileWallet"] {
			t.Errorf("%+v %v", k, err)
		}
	})
}

func feedFixture(items ...starling.FeedItem) starlingtest.Fixture {
	return starlingtest.Fixture{Feed: map[string][]starling.FeedItem{acct + "/" + cat: items}}
}

func TestFeedChunksOverAYear(t *testing.T) {
	mk := func(uid, when string) starling.FeedItem {
		return starling.FeedItem{UID: uid, TransactionTime: at(when), UpdatedAt: at(when)}
	}
	srv := starlingtest.New(t, feedFixture(
		mk("a", "2024-01-01T00:00:00Z"),
		mk("edge", "2024-12-30T00:00:00Z"),
		mk("b", "2024-12-30T23:59:59Z"),
	))
	got, err := newClient(srv.URL).Feed(context.Background(), acct, cat, at("2024-01-01T00:00:00Z"), at("2026-01-01T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, it := range got {
		seen[it.UID]++
	}
	if len(got) != 3 || seen["a"] != 1 || seen["edge"] != 1 || seen["b"] != 1 {
		t.Errorf("items: %v", seen)
	}
	if n := len(srv.Requests()); n < 3 {
		t.Errorf("%d requests: %v", n, srv.Requests())
	}
	for _, r := range srv.Requests() {
		if strings.Contains(r, "minTransactionTimestamp=2024-01-01T00%3A00%3A00.000Z") && !strings.Contains(r, "maxTransactionTimestamp=2024-12-30T00%3A00%3A00.000Z") {
			t.Errorf("first chunk should end at 2024-12-30: %s", r)
		}
	}
}

func TestFeedDedupesByLatestUpdate(t *testing.T) {
	old := starling.FeedItem{UID: "x", Amount: gbp(1000), TransactionTime: at("2024-06-01T00:00:00Z"), UpdatedAt: at("2024-06-01T00:00:00Z")}
	upd := old
	upd.Amount, upd.TransactionTime, upd.UpdatedAt = gbp(1250), at("2025-03-01T00:00:00Z"), at("2024-06-02T00:00:00Z")
	// the same UID comes back from two different chunks (an item re-timed between requests)
	srv := starlingtest.New(t, feedFixture(upd, old))
	got, err := newClient(srv.URL).Feed(context.Background(), acct, cat, at("2024-01-01T00:00:00Z"), at("2025-12-31T00:00:00Z"))
	if err != nil || len(got) != 1 || got[0].Amount != gbp(1250) {
		t.Errorf("%+v %v", got, err)
	}
}

func TestFeedWindowOverAYearIsRefusedByTheMock(t *testing.T) {
	srv := starlingtest.New(t, feedFixture())
	var out map[string]any
	err := newClient(srv.URL).Get(context.Background(), "/api/v2/feed/account/"+acct+"/category/"+cat+"/transactions-between",
		map[string][]string{"minTransactionTimestamp": {"2024-01-01T00:00:00.000Z"}, "maxTransactionTimestamp": {"2025-06-01T00:00:00.000Z"}}, &out)
	if e, ok := err.(*starling.Error); !ok || e.Status != 400 {
		t.Errorf("%v", err)
	}
}

func TestDateParamsUseUKCalendarDay(t *testing.T) {
	srv := starlingtest.New(t, fixture())
	c := newClient(srv.URL)
	// 1 June and 30 June are London midnights, 23:00 the day before in UTC.
	if _, err := c.FeedExport(context.Background(), acct, at("2026-05-31T23:00:00Z"), at("2026-06-29T23:00:00Z")); err != nil {
		t.Fatal(err)
	}
	// In winter London midnight is UTC midnight.
	if _, err := c.FeedExport(context.Background(), acct, at("2026-01-01T00:00:00Z"), at("2026-01-30T00:00:00Z")); err != nil {
		t.Fatal(err)
	}
	reqs := srv.Requests()
	if got := reqs[len(reqs)-2]; !strings.Contains(got, "start=2026-06-01") || !strings.Contains(got, "end=2026-06-30") {
		t.Errorf("summer export: %s", got)
	}
	if got := reqs[len(reqs)-1]; !strings.Contains(got, "start=2026-01-01") || !strings.Contains(got, "end=2026-01-30") {
		t.Errorf("winter export: %s", got)
	}
}

func TestPathUIDsAreValidated(t *testing.T) {
	srv := starlingtest.New(t, fixture())
	c := newClient(srv.URL)
	ctx := context.Background()
	for _, bad := range []string{"x/mastercard", "a b", "", "..", "a?b", strings.Repeat("a", 65)} {
		if _, err := c.FeedItem(ctx, acct, cat, bad); err == nil || !strings.Contains(err.Error(), "invalid identifier") {
			t.Errorf("item %q: %v", bad, err)
		}
		if _, err := c.Balance(ctx, bad); err == nil {
			t.Errorf("account %q accepted", bad)
		}
		if _, err := c.MastercardDetails(ctx, acct, bad, "item-1"); err == nil {
			t.Errorf("category %q accepted", bad)
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
	if _, err := c.FeedItem(ctx, acct, cat, "item-1"); err != nil {
		t.Error(err)
	}
}
