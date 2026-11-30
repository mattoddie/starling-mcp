package synth

import (
	"testing"
	"time"
)

type span struct {
	name     string
	from, to time.Time
}

var spans = []span{
	{"24 months", testFrom, testTo},
	{"6 months", time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), testTo},
	{"10 weeks", time.Date(2026, 9, 21, 0, 0, 0, 0, time.UTC), testTo},
	{"9 days", time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC), testTo},
}

func uidSet(lists ...[]string) map[string]bool {
	m := map[string]bool{}
	for _, l := range lists {
		for _, u := range l {
			m[u] = true
		}
	}
	return m
}

func eachRun(t *testing.T, fn func(t *testing.T, p Profile, g Generated)) {
	for _, seed := range []int64{1, 2, 3, 99} {
		for _, sp := range spans {
			for _, p := range profiles {
				g := Generate(seed, p, sp.from, sp.to)
				t.Run("", func(t *testing.T) { fn(t, p, g) })
			}
		}
	}
}

// Every feed item for a recurring counterparty is in the stream's UIDs unless it
// is explicitly something else (ignored, refund, unusual, internal, decoy).
func TestRecurringCompleteness(t *testing.T) {
	eachRun(t, func(t *testing.T, p Profile, g Generated) {
		stream := map[string]bool{}
		cps := map[string]bool{}
		for _, r := range g.Truth.Recurring {
			cps[Norm(r.Counterparty)] = true
			for _, u := range r.UIDs {
				stream[u] = true
			}
		}
		other := uidSet(g.Truth.Ignored, g.Truth.Refunds, g.Truth.Unusual, g.Truth.NotRecurring)
		for _, items := range g.Feed {
			for _, it := range items {
				if cps[Norm(it.CounterPartyName)] && !stream[it.UID] && !other[it.UID] && it.CategoryUID == g.Accounts[0].DefaultCategory {
					t.Errorf("%s: %s (%s %s) belongs to a recurring counterparty but is in no stream", p, it.UID, it.CounterPartyName, it.Amount)
				}
			}
		}
	})
}

func TestTruthInvariants(t *testing.T) {
	eachRun(t, func(t *testing.T, p Profile, g Generated) {
		items := allItems(g)
		main := g.Accounts[0].DefaultCategory
		spaces := uidSet(g.SpaceCategories)

		for _, u := range g.Truth.Refunds {
			if items[u].Direction != "IN" {
				t.Errorf("refund %s is not IN", u)
			}
		}

		// Internal: both legs of a space move, or a transfer to the holder's own account elsewhere.
		var mainLegs, spaceLegs int
		for _, u := range g.Truth.Internal {
			it := items[u]
			switch {
			case it.Source == "INTERNAL_TRANSFER" && it.CategoryUID == main && spaces[it.CounterPartyUID]:
				mainLegs++
				found := false
				for _, m := range g.Feed[it.CounterPartyUID] {
					if m.Amount == it.Amount && m.TransactionTime.Equal(it.TransactionTime) && m.Direction != it.Direction && m.CounterPartyUID == main {
						found = true
					}
				}
				if !found {
					t.Errorf("move %s has no space leg", u)
				}
			case it.Source == "INTERNAL_TRANSFER" && spaces[it.CategoryUID]:
				spaceLegs++
			case it.Source == "FASTER_PAYMENTS_OUT" && it.CounterPartyName == "J SMITH" && it.Direction == "OUT" && p == Personal:
			default:
				t.Errorf("internal item %s is neither a space move nor an own-account transfer: %+v", u, it)
			}
		}
		if mainLegs != spaceLegs {
			t.Errorf("%d main legs but %d space legs", mainLegs, spaceLegs)
		}
		for cat, feed := range g.Feed { // every space-move leg is listed
			for _, it := range feed {
				if it.Source == "INTERNAL_TRANSFER" && !uidSet(g.Truth.Internal)[it.UID] {
					t.Errorf("internal transfer %s (feed %s) missing from Truth.Internal", it.UID, cat)
				}
			}
		}

		// Disjointness.
		rec := map[string]bool{}
		for _, r := range g.Truth.Recurring {
			for _, u := range r.UIDs {
				rec[u] = true
			}
		}
		for _, u := range g.Truth.Unusual {
			if rec[u] {
				t.Errorf("unusual %s is in a recurring stream", u)
			}
		}
		income, owner := map[string]bool{}, map[string]bool{}
		for _, in := range g.Truth.Income {
			for _, u := range in.UIDs {
				income[u] = true
			}
		}
		for _, it := range g.Truth.OwnerPay {
			owner[it.UID] = true
		}
		for _, u := range g.Truth.Ignored {
			for name, set := range map[string]map[string]bool{"recurring": rec, "income": income, "owner": owner, "internal": uidSet(g.Truth.Internal),
				"refunds": uidSet(g.Truth.Refunds), "unusual": uidSet(g.Truth.Unusual), "fx": uidSet(g.Truth.FX), "notrecurring": uidSet(g.Truth.NotRecurring)} {
				if set[u] {
					t.Errorf("ignored %s is also in %s", u, name)
				}
			}
		}
		for _, u := range g.Truth.NotRecurring {
			if rec[u] {
				t.Errorf("decoy %s is in a recurring stream", u)
			}
		}

		// Ignored is complete: exactly the items whose status or source means "don't count".
		ign := uidSet(g.Truth.Ignored)
		for _, it := range items {
			must := false
			switch it.Status {
			case "UPCOMING", "UPCOMING_CANCELLED", "REVERSED", "RETRYING", "ACCOUNT_CHECK", "DECLINED", "REFUNDED":
				must = true
			}
			if it.Source == "FASTER_PAYMENTS_REVERSAL" {
				must = true
			}
			if must != ign[it.UID] {
				t.Errorf("%s (%s %s): ignored=%v but must=%v", it.UID, it.Status, it.Source, ign[it.UID], must)
			}
		}

		// Unusual kinds are consistent; first-time merchants are >= 50.00 and appear once.
		counts := map[string]int{}
		for _, it := range items {
			counts[Norm(it.CounterPartyName)]++
		}
		for _, u := range g.Truth.Unusual {
			it := items[u]
			switch g.Truth.UnusualKind[u] {
			case "first_time_merchant":
				if it.Amount.MinorUnits < 5000 || counts[Norm(it.CounterPartyName)] != 1 {
					t.Errorf("first-time merchant %s: amount %d, seen %d times", it.CounterPartyName, it.Amount.MinorUnits, counts[Norm(it.CounterPartyName)])
				}
			case "duplicate":
				if counts[Norm(it.CounterPartyName)] != 2 {
					t.Errorf("duplicate merchant %s seen %d times", it.CounterPartyName, counts[Norm(it.CounterPartyName)])
				}
			case "big_one_off":
				min := int64(50000)
				if p == Business {
					min = 340000
				}
				if it.Amount.MinorUnits < min {
					t.Errorf("big one-off %s only %d", it.CounterPartyName, it.Amount.MinorUnits)
				}
			default:
				t.Errorf("unusual %s has no kind", u)
			}
		}

		// Tail merchants are below 50.00 and never planted names.
		tailNames := map[string]bool{}
		for _, m := range allTail() {
			tailNames[Norm(m.name)] = true
		}
		for _, it := range items {
			if tailNames[Norm(it.CounterPartyName)] && it.Amount.MinorUnits >= 5000 {
				t.Errorf("tail merchant %s at %d", it.CounterPartyName, it.Amount.MinorUnits)
			}
		}
	})
}

func allTail() []merchant {
	return append(tailMerchants(personalTailPrefixes, personalTailTypes), tailMerchants(businessTailPrefixes, businessTailTypes)...)
}

// No noise merchant, tail merchant or planted event name may collide with a
// recurring counterparty after normalisation.
func TestNoNameCollisions(t *testing.T) {
	names := map[string]string{}
	for _, tbl := range [][]merchant{personalMerchants, businessMerchants, allTail()} {
		for _, m := range tbl {
			names[Norm(m.name)] = m.name
		}
	}
	for _, p := range profiles {
		g := Generate(1, p, testFrom, testTo)
		for _, r := range g.Truth.Recurring {
			if n, ok := names[Norm(r.Counterparty)]; ok {
				t.Errorf("%s: recurring %q collides with merchant %q", p, r.Counterparty, n)
			}
		}
	}
}

func TestPlantedEventsAndStatuses(t *testing.T) {
	for _, p := range profiles {
		g := Generate(11, p, testFrom, testTo)
		items := allItems(g)
		kinds := map[string]int{}
		for _, k := range g.Truth.UnusualKind {
			kinds[k]++
		}
		if kinds["big_one_off"] < 3 || kinds["duplicate"] < 3 || kinds["first_time_merchant"] < 4 {
			t.Errorf("%s: planted events too few: %v", p, kinds)
		}
		var partial, fpRefund bool
		for _, u := range g.Truth.Refunds {
			switch items[u].Source {
			case "FASTER_PAYMENTS_REFUND":
				fpRefund = true
			case "MASTER_CARD":
				// partial refunds leave their purchase SETTLED
			}
		}
		for _, u := range g.Truth.Refunds {
			it := items[u]
			for _, o := range items {
				if o.CounterPartyName == it.CounterPartyName && o.Direction == "OUT" && o.Status == "SETTLED" && o.Amount.MinorUnits > it.Amount.MinorUnits && it.Source == "MASTER_CARD" {
					partial = true
				}
			}
		}
		if !partial || !fpRefund {
			t.Errorf("%s: partial refund %v, faster payments refund %v", p, partial, fpRefund)
		}
		seen := map[string]bool{}
		for _, it := range items {
			seen[it.Status] = true
			seen[it.Source] = true
		}
		for _, want := range []string{"SETTLED", "PENDING", "DECLINED", "REFUNDED", "UPCOMING", "UPCOMING_CANCELLED", "REVERSED", "RETRYING", "ACCOUNT_CHECK", "FASTER_PAYMENTS_REVERSAL"} {
			if !seen[want] && !(want == "PENDING" && p == Business) { // few card payments in the last days
				t.Errorf("%s: no %s item", p, want)
			}
		}
		if len(g.Truth.NotRecurring) < 6 {
			t.Errorf("%s: only %d decoys", p, len(g.Truth.NotRecurring))
		}
		// Jitter: a card subscription's day of month is not constant.
		days := map[int]bool{}
		for _, r := range g.Truth.Recurring {
			if r.Counterparty == "StreamFlix" || r.Counterparty == "Ledgerly Accounting Software" {
				for _, u := range r.UIDs {
					days[items[u].TransactionTime.In(london).Day()] = true
				}
			}
		}
		if len(days) < 3 {
			t.Errorf("%s: subscription dates do not drift: %v", p, days)
		}
		// Names are decorated for at least some card items.
		decorated := false
		for _, it := range items {
			if it.Source == "MASTER_CARD" && Norm(it.CounterPartyName) != it.CounterPartyName {
				decorated = true
			}
		}
		if !decorated {
			t.Errorf("%s: no decorated counterparty names", p)
		}
	}
}

func TestBusinessSpaceAndIncome(t *testing.T) {
	g := Generate(2, Business, testFrom, testTo)
	tax := g.SpaceCategories[0]
	if n := len(g.Feed[tax]); n != 24 {
		t.Errorf("tax pot has %d legs, want 24", n)
	}
	sources := map[string]string{}
	for _, in := range g.Truth.Income {
		sources[in.Source] = in.Interval
	}
	if sources["ORCHARD HEALTH TRUST"] != "monthly" || sources["NORTHGATE LOGISTICS LTD"] != "irregular" || len(sources) < 4 {
		t.Errorf("income entries: %v", sources)
	}
}
