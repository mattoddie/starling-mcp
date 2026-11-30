package ledger

import (
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

func TestSuspectOwn(t *testing.T) {
	g := synth.Generate(1, synth.Personal, time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
	r := rulesFor(g, "INDIVIDUAL")
	r.OwnAccounts = nil // the user forgot to list the ISA
	txns := Classify(g.Feed[g.Accounts[0].DefaultCategory], Account{}, r)
	got := SuspectOwn(txns, g.HolderName)
	if len(got) != 1 || got[0].Counterparty != "J SMITH" || got[0].Count < 12 || got[0].Example == "" || got[0].Total.Currency != "GBP" {
		t.Fatalf("suspects: %+v", got)
	}
	// Once listed, it is no longer suspect; the company never is.
	r = rulesFor(g, "INDIVIDUAL")
	if s := SuspectOwn(Classify(g.Feed[g.Accounts[0].DefaultCategory], Account{}, r), g.HolderName); len(s) != 0 {
		t.Fatalf("listed account still suspect: %+v", s)
	}
}

func TestSuspectOwnMatching(t *testing.T) {
	mk := func(name string) []Txn {
		return []Txn{{FeedItem: item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyName = name }), Class: Spending},
			{FeedItem: item("OUT", "FASTER_PAYMENTS_OUT", func(i *starling.FeedItem) { i.CounterPartyName = name }), Class: Spending}}
	}
	for name, want := range map[string]bool{"J SMITH": true, "Mr J. Smith": true, "SMITH J": true, "Jane Smith": true, "SMITH CONSULTING": false, "B SMITH": false, "JONES": false} {
		if got := len(SuspectOwn(mk(name), "J Smith")) == 1; got != want {
			t.Errorf("%q: suspect=%v want %v", name, got, want)
		}
	}
	one := mk("J SMITH")[:1]
	if len(SuspectOwn(one, "J SMITH")) != 0 {
		t.Error("a single transaction is not enough")
	}
}
