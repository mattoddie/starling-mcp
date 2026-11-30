package analysis

import (
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

var wantKind = map[string]string{
	"big_one_off":         "large-for-",
	"duplicate":           "possible-duplicate",
	"first_time_merchant": "first-time-merchant",
}

// unusualByMonth runs FindUnusual month by month the way a user would, each
// month judged against everything before it.
func unusualByMonth(txns []ledger.Txn, now time.Time) map[string][]Finding {
	rec := FindRecurring(txns, now, "out")
	out := map[string][]Finding{}
	for m := time.Date(recurStart.Year(), recurStart.Month(), 1, 0, 0, 0, 0, london); m.Before(recurEnd); m = m.AddDate(0, 1, 0) {
		p := Period{Label: m.Format("2006-01"), From: m, To: m.AddDate(0, 1, 0)}
		var hist, cur []ledger.Txn // history is everything else, so a merchant seen later is not new
		for _, t := range txns {
			if l := localOf(t); !l.Before(p.From) && l.Before(p.To) {
				cur = append(cur, t)
			} else {
				hist = append(hist, t)
			}
		}
		out[p.Label] = FindUnusual(cur, hist, p, rec)
	}
	return out
}

func TestUnusualSynth(t *testing.T) {
	for _, p := range []synth.Profile{synth.Personal, synth.Business} {
		for seed := int64(1); seed <= 5; seed++ {
			g, txns := synthHistory(seed, p)
			by := unusualByMonth(txns, recurEnd)
			found := map[string]Finding{}
			planted := set(g.Truth.Unusual)
			fx := set(g.Truth.FX)
			var total, hit int
			for month, fs := range by {
				if len(fs) > 10 {
					t.Errorf("%s/%d %s: %d findings, want at most 10", p, seed, month, len(fs))
				}
				for _, f := range fs {
					if f.Kind == "price-rise" {
						continue
					}
					found[f.Txn.UID] = f
					total++
					if planted[f.Txn.UID] || fx[f.Txn.UID] {
						hit++
					} else {
						t.Logf("%s/%d extra %s %s %s: %s", p, seed, f.Kind, f.Txn.UID[:6], f.Txn.TransactionTime.Format("2006-01-02"), f.Detail)
					}
				}
			}
			for _, uid := range g.Truth.Unusual {
				f, ok := found[uid]
				kind := g.Truth.UnusualKind[uid]
				if !ok {
					t.Errorf("%s/%d: missed %s (%s)", p, seed, uid, kind)
				} else if want := wantKind[kind]; len(f.Kind) < len(want) || f.Kind[:len(want)] != want {
					t.Errorf("%s/%d: %s is %s, want %s: %s", p, seed, uid, f.Kind, kind, f.Detail)
				}
			}
			rises := 0
			for _, fs := range by {
				for _, f := range fs {
					if f.Kind == "price-rise" {
						rises++
					}
				}
			}
			want := 0
			for _, r := range FindRecurring(txns, recurEnd, "out") {
				want += len(r.PriceChanges)
			}
			if rises != want {
				t.Errorf("%s/%d: %d price-rise findings, recurring has %d price changes", p, seed, rises, want)
			}
			t.Logf("%s/%d: %d findings, precision %d/%d", p, seed, total, hit, total)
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

func dupTxn(uid string, amt int64, at time.Time, class ledger.Class, dir string) ledger.Txn {
	t := ledger.Txn{Class: class, Local: at.In(london)}
	t.UID, t.Direction, t.Status, t.Source = uid, dir, "SETTLED", "MASTER_CARD"
	t.CounterPartyName = "Brightpath Marketplace"
	t.Amount = starling.Money{Currency: "GBP", MinorUnits: amt}
	t.TransactionTime = at
	return t
}

func TestDuplicateRefundedNotFlagged(t *testing.T) {
	at := time.Date(2026, 5, 4, 16, 20, 0, 0, time.UTC)
	a := dupTxn("a", 4599, at, ledger.Spending, "OUT")
	b := dupTxn("b", 4599, at.Add(3*time.Minute), ledger.Spending, "OUT")
	back := dupTxn("r", 4599, at.AddDate(0, 0, 6), ledger.Refund, "IN")
	p := Period{From: day(2026, 5, 1), To: day(2026, 6, 1)}
	got := FindUnusual([]ledger.Txn{a, b}, nil, p, nil)
	if len(got) != 1 || got[0].Kind != "possible-duplicate" || got[0].Txn.UID != "b" || got[0].Related[0] != "a" {
		t.Fatalf("unrefunded duplicate: %+v", got)
	}
	if got := FindUnusual([]ledger.Txn{a, b, back}, nil, p, nil); len(got) != 0 {
		t.Fatalf("refunded duplicate flagged: %+v", got)
	}
	c := dupTxn("c", 4599, at.Add(11*time.Minute), ledger.Spending, "OUT")
	if got := FindUnusual([]ledger.Txn{a, c}, nil, p, nil); len(got) != 0 {
		t.Fatalf("11 minutes apart flagged: %+v", got)
	}
}
