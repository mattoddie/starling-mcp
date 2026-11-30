package ledger

import (
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

func gbp(p int64) starling.Money { return starling.Money{Currency: "GBP", MinorUnits: p} }

func item(dir, source string, mod func(*starling.FeedItem)) starling.FeedItem {
	it := starling.FeedItem{UID: "u", CategoryUID: "main", Direction: dir, Status: "SETTLED", Source: source, Amount: gbp(1000),
		TransactionTime: time.Date(2026, 6, 30, 23, 30, 0, 0, time.UTC)}
	if mod != nil {
		mod(&it)
	}
	return it
}

func TestClassifyRules(t *testing.T) {
	personal := Rules{HolderType: "INDIVIDUAL", HolderName: "J SMITH",
		OwnAccounts:     []config.AccountMatch{{Name: "J Smith"}, {SortCode: "090909", AccountNumber: "12121212"}},
		CompanyAccounts: []config.AccountMatch{{Name: "Smith Consulting Limited"}},
		OtherHolders:    []OtherHolder{{Name: "Acme Co", Type: "BUSINESS", Matches: []config.AccountMatch{{SortCode: "11-22-33", AccountNumber: "99887766"}}}},
		Spaces:          map[string]string{"sp": "Holiday"}, OwnAccountUIDs: map[string]bool{"own": true}}
	business := Rules{HolderType: "BUSINESS", HolderName: "SMITH CONSULTING LTD", OwnAccounts: personal.OwnAccounts,
		CompanyAccounts: []config.AccountMatch{{SortCode: "30-30-30", AccountNumber: "55554444"}, {Name: "Smith Consulting Tax"}},
		OtherHolders:    []OtherHolder{{Name: "Pat", Type: "INDIVIDUAL", Matches: []config.AccountMatch{{Name: "P JONES"}}}}}
	tests := []struct {
		name string
		it   starling.FeedItem
		r    Rules
		want Class
		kind string
	}{
		{"upcoming", item("OUT", "MASTER_CARD", func(i *starling.FeedItem) { i.Status = "UPCOMING" }), personal, Ignored, ""},
		{"refunded original is spending", item("OUT", "MASTER_CARD", func(i *starling.FeedItem) { i.Status = "REFUNDED" }), personal, Spending, ""},
		{"reversal source", item("IN", "FASTER_PAYMENTS_REVERSAL", nil), personal, Ignored, ""},
		{"category", item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyType = "CATEGORY"; i.CounterPartyUID = "sp" }), personal, Internal, ""},
		{"internal source", item("OUT", "INTERNAL_TRANSFER", nil), personal, Internal, ""},
		{"round-up", item("OUT", "INTERNAL_TRANSFER", func(i *starling.FeedItem) {
			i.CounterPartyType = "CATEGORY"
			i.CounterPartyUID = "sp"
			i.Reference = "Round-up"
		}), personal, Internal, ""},
		{"card item with roundUp is not internal", item("OUT", "MASTER_CARD", func(i *starling.FeedItem) { i.SourceSubType = "ROUND_UP" }), personal, Spending, ""},
		{"name-only own account never matches a merchant", item("OUT", "MASTER_CARD", func(i *starling.FeedItem) { i.CounterPartyType = "MERCHANT"; i.CounterPartyName = "J SMITH" }), personal, Spending, ""},
		{"name-only company never matches a merchant", item("IN", "FASTER_PAYMENTS_IN", func(i *starling.FeedItem) {
			i.CounterPartyType = "MERCHANT"
			i.CounterPartyName = "Smith Consulting Ltd"
		}), personal, Refund, ""},
		{"own account uid", item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyUID = "own" }), personal, Internal, ""},
		{"company by name", item("IN", "FASTER_PAYMENTS_IN", func(i *starling.FeedItem) { i.CounterPartyName = "Smith Consulting Ltd." }), personal, OwnerPay, ""},
		{"explicit drawings reference", item("IN", "FASTER_PAYMENTS_IN", func(i *starling.FeedItem) { i.CounterPartyName = "Smith Consulting Ltd."; i.Reference = "Drawings Jun" }), personal, OwnerPay, "drawings"},
		{"personal withdrawals category", item("IN", "FASTER_PAYMENTS_IN", func(i *starling.FeedItem) { i.SpendingCategory = "PERSONAL_WITHDRAWALS" }), personal, OwnerPay, "drawings"},
		{"other holder business", item("IN", "FASTER_PAYMENTS_IN", func(i *starling.FeedItem) {
			i.CounterPartySortCode = "112233"
			i.CounterPartyAccountNumber = "99887766"
			i.Reference = "Salary Jun"
		}), personal, OwnerPay, "salary"},
		{"dividend category", item("IN", "FASTER_PAYMENTS_IN", func(i *starling.FeedItem) { i.SpendingCategory = "DIVIDENDS" }), personal, OwnerPay, "dividend"},
		{"business to own", item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyName = "j  smith"; i.Reference = "DIV" }), business, OwnerPay, "dividend"},
		{"business to its own account elsewhere", item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) {
			i.CounterPartyName = "SMITH CONSULTING LTD"
			i.CounterPartySortCode, i.CounterPartyAccountNumber = "303030", "55554444"
			i.Reference = "DIV"
		}), business, Internal, ""},
		{"business to its tax account by name", item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyName = "Smith Consulting Tax" }), business, Internal, ""},
		{"business to personal holder", item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyName = "P Jones"; i.Reference = "wages" }), business, OwnerPay, "salary"},
		{"own by account", item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) {
			i.CounterPartyName = "x"
			i.CounterPartySortCode = "09-09-09"
			i.CounterPartyAccountNumber = "12121212"
		}), personal, Internal, ""},
		{"own name only", item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyName = "J SMITH" }), personal, Internal, ""},
		{"account number alone is not a match", item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyName = "x"; i.CounterPartyAccountNumber = "12121212" }), personal, Spending, ""},
		{"card refund", item("IN", "MASTER_CARD", nil), personal, Refund, ""},
		{"chargeback", item("IN", "MASTERCARD_CHARGEBACK", nil), personal, Refund, ""},
		{"fp refund", item("IN", "FASTER_PAYMENTS_REFUND", nil), personal, Refund, ""},
		{"merchant in", item("IN", "OTHER", func(i *starling.FeedItem) { i.CounterPartyType = "MERCHANT" }), personal, Refund, ""},
		{"income", item("IN", "FASTER_PAYMENTS_IN", func(i *starling.FeedItem) { i.CounterPartyName = "Employer" }), personal, Income, ""},
		{"spending", item("OUT", "MASTER_CARD", nil), personal, Spending, ""},
		{"pending is counted", item("OUT", "MASTER_CARD", func(i *starling.FeedItem) { i.Status = "PENDING" }), personal, Spending, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Classify([]starling.FeedItem{tc.it}, Account{}, tc.r)[0]
			if got.Class != tc.want || got.OwnerPayKind != tc.kind {
				t.Fatalf("class %q kind %q (%s), want %q %q", got.Class, got.OwnerPayKind, got.Reason, tc.want, tc.kind)
			}
			if got.Reason == "" {
				t.Error("no reason")
			}
		})
	}
}

func TestOwnerPayKindWholeWords(t *testing.T) {
	r := Rules{HolderType: "INDIVIDUAL", CompanyAccounts: []config.AccountMatch{{Name: "SMITH CONSULTING LTD"}}}
	for ref, want := range map[string]string{
		"individual savings": "", "withdrawing": "", "dividend Q2": "dividend", "DIV1": "dividend", "Divs Jun": "dividend",
		"J SMITH DRAWINGS": "drawings", "Nov salary": "salary", "WAGES": "salary", "payroll-11": "salary", "divider": "",
	} {
		it := item("IN", "FASTER_PAYMENTS_IN", func(i *starling.FeedItem) { i.CounterPartyName = "Smith Consulting Ltd"; i.Reference = ref })
		if g := Classify([]starling.FeedItem{it}, Account{}, r)[0]; g.Class != OwnerPay || g.OwnerPayKind != want {
			t.Errorf("reference %q: %s kind %q, want owner_pay %q", ref, g.Class, g.OwnerPayKind, want)
		}
	}
}

func TestClassifyFields(t *testing.T) {
	r := Rules{Spaces: map[string]string{"sp": "Holiday"}}
	main := Classify([]starling.FeedItem{item("OUT", "MASTER_CARD", nil)}, Account{UID: "a1", Name: "Personal"}, r)[0]
	if main.Account != "a1" || main.AccountName != "Personal" || main.Space != "" {
		t.Errorf("main: %+v", main)
	}
	// A space feed of a second account carries that account, not the first.
	sp := Classify([]starling.FeedItem{item("IN", "INTERNAL_TRANSFER", func(i *starling.FeedItem) {
		i.CategoryUID = "sp"
		i.Status = "PENDING"
		i.CounterPartyType = "CATEGORY"
	})},
		Account{UID: "a2", Name: "Joint"}, r)[0]
	if sp.Account != "a2" || sp.AccountName != "Joint" || sp.Space != "Holiday" || !sp.Pending {
		t.Errorf("space: %+v", sp)
	}
	if h := main.Local.Hour(); h != 0 || main.Local.Day() != 1 { // 23:30 UTC on 30 June is 00:30 BST on 1 July
		t.Errorf("local time %v", main.Local)
	}
}

func TestReasonSaysNameOnly(t *testing.T) {
	r := Rules{HolderType: "INDIVIDUAL", OwnAccounts: []config.AccountMatch{{Name: "J SMITH"}, {SortCode: "090909", AccountNumber: "12121212"}}}
	byNm := Classify([]starling.FeedItem{item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyName = "J SMITH" })}, Account{}, r)[0]
	byAcct := Classify([]starling.FeedItem{item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) {
		i.CounterPartyName = "other"
		i.CounterPartySortCode, i.CounterPartyAccountNumber = "090909", "12121212"
	})}, Account{}, r)[0]
	if !strings.Contains(byNm.Reason, "(matched by name only)") || strings.Contains(byAcct.Reason, "name only") {
		t.Errorf("reasons: %q / %q", byNm.Reason, byAcct.Reason)
	}
}

func TestRefundNotIncome(t *testing.T) {
	it := item("IN", "MASTER_CARD", func(i *starling.FeedItem) { i.CounterPartyType = "MERCHANT"; i.CounterPartyName = "Shop" })
	if c := Classify([]starling.FeedItem{it}, Account{}, Rules{HolderType: "INDIVIDUAL"})[0].Class; c != Refund {
		t.Fatalf("card refund classed %q", c)
	}
}

func TestOwnerPayBothSides(t *testing.T) {
	biz := Rules{HolderType: "BUSINESS", OwnAccounts: []config.AccountMatch{{Name: "J SMITH"}}}
	out := item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyName = "J SMITH"; i.SpendingCategory = "DIRECTORS_WAGES" })
	if g := Classify([]starling.FeedItem{out}, Account{}, biz)[0]; g.Class != OwnerPay || g.OwnerPayKind != "salary" {
		t.Errorf("business side: %+v", g)
	}
	pers := Rules{HolderType: "INDIVIDUAL", CompanyAccounts: []config.AccountMatch{{Name: "SMITH CONSULTING LTD"}}}
	in := item("IN", "FASTER_PAYMENTS_IN", func(i *starling.FeedItem) { i.CounterPartyName = "SMITH CONSULTING LIMITED" })
	if g := Classify([]starling.FeedItem{in}, Account{}, pers)[0]; g.Class != OwnerPay {
		t.Errorf("personal side: %+v", g)
	}
}

// rulesFor builds rules the way a user would configure them: the personal ISA
// account and the company's account by sort code and account number.
func rulesFor(g synth.Generated, holderType string) Rules {
	r := Rules{HolderType: holderType, HolderName: g.HolderName, Spaces: map[string]string{}, OwnAccountUIDs: map[string]bool{},
		OwnAccounts:     []config.AccountMatch{{SortCode: "090909", AccountNumber: "12121212"}},
		CompanyAccounts: []config.AccountMatch{{SortCode: "010203", AccountNumber: "04050607"}}}
	for _, sp := range g.Spaces {
		r.Spaces[sp.UID] = sp.Name
	}
	for _, a := range g.Accounts {
		r.OwnAccountUIDs[a.UID] = true
	}
	return r
}

func TestSynthAgreement(t *testing.T) {
	from, to := time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	for _, p := range []synth.Profile{synth.Personal, synth.Business} {
		for _, seed := range []int64{1, 2, 3} {
			g := synth.Generate(seed, p, from, to)
			ht := "INDIVIDUAL"
			if p == synth.Business {
				ht = "BUSINESS"
			}
			r := rulesFor(g, ht)
			acct := Account{UID: g.Accounts[0].UID, Name: g.Accounts[0].Name}
			internal, owner, refunds, ignored := set(g.Truth.Internal), map[string]bool{}, set(g.Truth.Refunds), set(g.Truth.Ignored)
			for _, it := range g.Truth.OwnerPay {
				owner[it.UID] = true
			}
			n := 0
			for _, items := range g.Feed {
				for _, tx := range Classify(items, acct, r) {
					n++
					want := Class("")
					switch {
					case ignored[tx.UID]:
						want = Ignored
					case internal[tx.UID]:
						want = Internal
					case owner[tx.UID]:
						want = OwnerPay
					case refunds[tx.UID]:
						want = Refund
					}
					if want == "" {
						want = Spending
						if tx.Direction == "IN" {
							want = Income
						}
					}
					// Everything outside the answer key is plain spending or income.
					if tx.Class != want && !(want == Spending || want == Income) {
						t.Errorf("%s/%d %s %q: class %q (%s), want %q", p, seed, tx.UID, tx.CounterPartyName, tx.Class, tx.Reason, want)
					}
					if (want == Spending || want == Income) && tx.Class != Spending && tx.Class != Income {
						t.Errorf("%s/%d %s %q: %q (%s) not in the answer key", p, seed, tx.UID, tx.CounterPartyName, tx.Class, tx.Reason)
					}
				}
			}
			if n == 0 {
				t.Fatal("no items")
			}
		}
	}
}

func set(s []string) map[string]bool {
	m := map[string]bool{}
	for _, v := range s {
		m[v] = true
	}
	return m
}

func TestNormMatchesSynthNorm(t *testing.T) {
	g := synth.Generate(1, synth.Personal, time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
	for _, it := range g.Truth.OwnerPay {
		if got, want := NormName(it.CounterPartyName), synth.Norm(it.CounterPartyName); got != want && NormName(want) != got && strings.TrimSuffix(got, " LTD") != want {
			t.Errorf("%q: NormName %q, synth.Norm %q", it.CounterPartyName, got, want)
		}
	}
	for _, n := range []string{"SMITH CONSULTING LTD", "SMITH CONSULTING LIMITED", "Smith  Consulting Ltd."} {
		if got := NormName(n); got != "SMITH CONSULTING LTD" {
			t.Errorf("%q -> %q", n, got)
		}
	}
}

func TestMerchantKey(t *testing.T) {
	for _, n := range []string{"StreamFlix", "SQ *STREAMFLIX", "StreamFlix*1A2B3", "STREAMFLIX 0421", "PAYPAL *StreamFlix", "StreamFlix *1A2B3", "SUMUP *StreamFlix"} {
		if got := MerchantKey(n); got != "STREAMFLIX" {
			t.Errorf("MerchantKey(%q) = %q", n, got)
		}
	}
	if got := MerchantKey("TESCO STORES 3012"); got != MerchantKey("Tesco Stores") {
		t.Errorf("store number kept: %q", got)
	}
	distinct := map[string]string{
		"Studio 54": "STUDIO 54", "Studio 21": "STUDIO 21", "Channel 4": "CHANNEL 4", "Channel 5": "CHANNEL 5",
		"Formula 1": "FORMULA 1", "ASDA 24/7": "ASDA 24 7", "SP Energy Networks": "SP ENERGY NETWORKS", "7": "7",
	}
	for in, want := range distinct {
		if got := MerchantKey(in); got != want {
			t.Errorf("MerchantKey(%q) = %q, want %q", in, got, want)
		}
	}
}
