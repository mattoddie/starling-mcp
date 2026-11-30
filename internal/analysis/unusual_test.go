package analysis

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"github.com/mattoddie/starling-mcp/internal/synth"
)

var wantKind = map[string]string{
	"big_one_off":         "large-for-", // or first-time-merchant: a big payment to a new merchant is reported as new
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
		var hist, cur []ledger.Txn // history is only what came before: nothing from the future
		for _, t := range txns {
			switch l := localOf(t); {
			case l.Before(p.From):
				hist = append(hist, t)
			case l.Before(p.To):
				cur = append(cur, t)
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
			var total, hit, extra, untrimmed int
			for _, fs := range by {
				untrimmed += len(fs)
				if len(fs) > 10 {
					fs = fs[:10] // callers cap the count; the most severe come first
				}
				for _, f := range fs {
					if f.Kind == "price-rise" {
						continue
					}
					found[f.Txn.UID] = f
					total++
					switch {
					case planted[f.Txn.UID] || fx[f.Txn.UID]:
						hit++
					case f.Kind == "first-time-merchant":
						extra++ // a genuine first sizeable payment to a new merchant, just not planted
					}
				}
			}
			for _, uid := range g.Truth.Unusual {
				f, ok := found[uid]
				kind := g.Truth.UnusualKind[uid]
				if !ok {
					t.Errorf("%s/%d: missed %s (%s)", p, seed, uid, kind)
				} else if want := wantKind[kind]; !strings.HasPrefix(f.Kind, want) && !(kind == "big_one_off" && f.Kind == "first-time-merchant") {
					t.Errorf("%s/%d: %s is %s, want %s: %s", p, seed, uid, f.Kind, kind, f.Detail)
				}
			}
			if avg := float64(untrimmed) / float64(len(by)); avg > 20 {
				t.Errorf("%s/%d: %.1f findings a month untrimmed, want at most 20 on average", p, seed, avg)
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
			t.Logf("%s/%d: top-10 findings %d, planted or fx %d, unlabelled first-time %d, other %d", p, seed, total, hit, extra, total-hit-extra)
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

var (
	base = time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	seq  int
)

func spend(name, cat string, pence int64, at time.Time) ledger.Txn {
	seq++
	t := dupTxn(fmt.Sprintf("u%d", seq), pence, at, ledger.Spending, "OUT")
	t.CounterPartyName, t.SpendingCategory = name, cat
	return t
}

// background is ordinary spending over 100 days before 2026-04-15, enough
// history for the first-time rule.
func background() []ledger.Txn {
	var h []ledger.Txn
	for d := 0; d < 100; d += 4 {
		h = append(h, spend("Corner Shop", "GROCERIES", int64(500+d), base.AddDate(0, 0, d)))
	}
	return h
}

var aprilP = Period{From: day(2026, 4, 15), To: day(2026, 6, 1)}

func kinds(fs []Finding) []string {
	var k []string
	for _, f := range fs {
		k = append(k, f.Kind+":"+f.Txn.UID)
	}
	return k
}

func TestLargeForSmallMerchant(t *testing.T) {
	h := background()
	for i := 0; i < 6; i++ {
		h = append(h, spend("Bean Cafe", "EATING_OUT", 360+int64(i)*10, base.AddDate(0, 0, 20+i*7)))
	}
	spike := spend("Bean Cafe", "EATING_OUT", 12000, day(2026, 4, 20))
	got := FindUnusual([]ledger.Txn{spike}, h, aprilP, nil)
	if len(got) != 1 || got[0].Kind != "large-for-merchant" || got[0].Severity < 5 {
		t.Fatalf("cafe spike: %+v", got)
	}
	ok := spend("Bean Cafe", "EATING_OUT", 600, day(2026, 4, 21))
	if got := FindUnusual([]ledger.Txn{ok}, h, aprilP, nil); len(got) != 0 {
		t.Fatalf("small spike under the floor flagged: %+v", got)
	}
}

func TestLargeAtRecurringMerchant(t *testing.T) {
	h := background()
	for i := 0; i < 10; i++ {
		h = append(h, spend("Tesco", "GROCERIES", 6000+int64(i%4)*1000, base.AddDate(0, 0, 7*i+1)))
	}
	rec := []Recurring{{Counterparty: "Tesco", Typical: starling.Money{Currency: "GBP", MinorUnits: 7500}}}
	big := spend("Tesco", "GROCERIES", 70000, day(2026, 4, 20))
	usual := spend("Tesco", "GROCERIES", 7800, day(2026, 4, 21))
	got := FindUnusual([]ledger.Txn{big, usual}, h, aprilP, rec)
	if len(got) != 1 || got[0].Kind != "large-for-merchant" || got[0].Txn.UID != big.UID {
		t.Fatalf("tesco: %v", kinds(got))
	}
}

func TestFirstTimeIsCausal(t *testing.T) {
	h := background()
	first := spend("Iron Gym", "FITNESS", 6000, day(2026, 4, 20))
	later := spend("Iron Gym", "FITNESS", 6000, day(2026, 5, 20))
	got := FindUnusual([]ledger.Txn{first}, append(h, later), aprilP, nil)
	if len(got) != 1 || got[0].Kind != "first-time-merchant" {
		t.Fatalf("first month: %v", kinds(got))
	}
	may := Period{From: day(2026, 5, 1), To: day(2026, 6, 1)}
	if got := FindUnusual([]ledger.Txn{later}, append(h, first), may, nil); len(got) != 0 {
		t.Fatalf("repeat flagged as new: %v", kinds(got))
	}
}

func TestCardTesting(t *testing.T) {
	h := background()
	probe := spend("Shady Shop", "SHOPPING", 500, day(2026, 4, 20))
	hit := spend("Shady Shop", "SHOPPING", 8000, day(2026, 4, 20).Add(2*time.Hour))
	got := FindUnusual([]ledger.Txn{probe, hit}, h, aprilP, nil)
	if len(got) != 1 || got[0].Txn.UID != hit.UID || got[0].Kind != "first-time-merchant" || len(got[0].Related) != 1 || got[0].Related[0] != probe.UID {
		t.Fatalf("card testing: %v", kinds(got))
	}
}

func TestAccountCurrencyAndFees(t *testing.T) {
	var h []ledger.Txn
	for d := 0; d < 100; d += 4 {
		x := spend("Corner Shop", "GROCERIES", 500, base.AddDate(0, 0, d))
		x.Amount.Currency = "EUR"
		h = append(h, x)
	}
	n := spend("Cafe Nuevo", "EATING_OUT", 6000, day(2026, 4, 20))
	n.Amount.Currency = "EUR"
	n.SourceAmount = starling.Money{Currency: "EUR", MinorUnits: 6000}
	n.TotalFees = starling.Money{Currency: "EUR", MinorUnits: 150} // same currency: no fx
	got := FindUnusual([]ledger.Txn{n}, h, aprilP, nil)
	if len(got) != 1 || got[0].Kind != "first-time-merchant" {
		t.Fatalf("EUR account: %v", kinds(got))
	}
	f := spend("Cloud Tools", "SOFTWARE", 3000, day(2026, 4, 22))
	f.SourceAmount = starling.Money{Currency: "USD", MinorUnits: 3800}
	f.TotalFees = starling.Money{Currency: "GBP", MinorUnits: 80}
	got = FindUnusual([]ledger.Txn{f}, append(h, spend("Cloud Tools", "SOFTWARE", 3000, day(2026, 4, 1))), aprilP, nil)
	if len(got) != 1 || got[0].Kind != "fx-fee" {
		t.Fatalf("fx: %v", kinds(got))
	}
}

func TestFirstTimeNeedsHistory(t *testing.T) {
	h := background() // starts 2026-01-05
	early := spend("New Place", "SHOPPING", 9000, base.AddDate(0, 0, 10))
	if got := FindUnusual([]ledger.Txn{early}, h, Period{From: day(2026, 1, 1), To: day(2026, 2, 1)}, nil); len(got) != 0 {
		t.Fatalf("flagged inside the first 30 days: %v", kinds(got))
	}
	late := spend("New Place", "SHOPPING", 9000, base.AddDate(0, 0, 40))
	if got := FindUnusual([]ledger.Txn{late}, h, Period{From: day(2026, 1, 1), To: day(2026, 3, 1)}, nil); len(got) != 1 {
		t.Fatalf("not flagged after 40 days: %v", kinds(got))
	}
}

func TestRefundCoversOnePair(t *testing.T) {
	at := time.Date(2026, 5, 4, 16, 20, 0, 0, time.UTC)
	a, b := dupTxn("a", 4599, at, ledger.Spending, "OUT"), dupTxn("b", 4599, at.Add(2*time.Minute), ledger.Spending, "OUT")
	c, d := dupTxn("c", 4599, at.AddDate(0, 0, 1), ledger.Spending, "OUT"), dupTxn("d", 4599, at.AddDate(0, 0, 1).Add(2*time.Minute), ledger.Spending, "OUT")
	back := dupTxn("r", 4599, at.AddDate(0, 0, 3), ledger.Refund, "IN")
	got := FindUnusual([]ledger.Txn{a, b, c, d, back}, nil, Period{From: day(2026, 5, 1), To: day(2026, 6, 1)}, nil)
	if len(got) != 1 || got[0].Txn.UID != "d" {
		t.Fatalf("one refund should cover one pair: %v", kinds(got))
	}
	late := dupTxn("late", 4599, at.AddDate(0, 0, 90), ledger.Refund, "IN")
	if got := FindUnusual([]ledger.Txn{a, b, late}, nil, Period{From: day(2026, 5, 1), To: day(2026, 9, 1)}, nil); len(got) != 1 {
		t.Fatalf("refund after 60 days suppressed: %v", kinds(got))
	}
}

func TestSeverityOrdering(t *testing.T) {
	h := background()
	for i := 0; i < 6; i++ {
		h = append(h, spend("Bean Cafe", "EATING_OUT", 385, base.AddDate(0, 0, 20+i*7)))
		h = append(h, spend("Quiet Cafe", "EATING_OUT", 385, base.AddDate(0, 0, 21+i*7)))
	}
	d := day(2026, 4, 20)
	var cur []ledger.Txn
	add := func(x ledger.Txn) string { cur = append(cur, x); return x.UID }
	want := []string{
		add(spend("Mega Corp", "SHOPPING", 1000000, d)),
		add(spend("Unknown Ltd", "SHOPPING", 189900, d.AddDate(0, 0, 1))),
		add(spend("Bean Cafe", "EATING_OUT", 12000, d.AddDate(0, 0, 2))),
		add(spend("Quiet Cafe", "EATING_OUT", 8000, d.AddDate(0, 0, 3))),
	}
	for _, amt := range []int64{500, 100} {
		name := fmt.Sprintf("Dup %d", amt)
		add(spend(name, "SHOPPING", amt, d.AddDate(0, 0, 4)))
		want = append(want, add(spend(name, "SHOPPING", amt, d.AddDate(0, 0, 4).Add(3*time.Minute))))
	}
	got := FindUnusual(cur, h, aprilP, nil)
	var uids []string
	for _, f := range got {
		uids = append(uids, f.Txn.UID)
	}
	if fmt.Sprint(uids) != fmt.Sprint(want) {
		t.Fatalf("order %v, want %v (%v)", uids, want, got)
	}
}

func TestInBandNotLarge(t *testing.T) {
	h := background()
	for i := 0; i < 6; i++ {
		h = append(h, spend("Gym Club", "FITNESS", 1000, base.AddDate(0, 0, 20+i*7)))
	}
	rec := []Recurring{{Counterparty: "Gym Club", Typical: starling.Money{Currency: "GBP", MinorUnits: 6000}}}
	pay := spend("Gym Club", "FITNESS", 6000, day(2026, 4, 20))
	if got := FindUnusual([]ledger.Txn{pay}, h, aprilP, nil); len(got) != 1 || got[0].Kind != "large-for-merchant" {
		t.Fatalf("without the stream it is large: %v", kinds(got))
	}
	if got := FindUnusual([]ledger.Txn{pay}, h, aprilP, rec); len(got) != 0 {
		t.Fatalf("in-band payment flagged: %v", kinds(got))
	}
}
