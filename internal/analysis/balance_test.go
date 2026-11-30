package analysis

import (
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

func settledTxn(day time.Time, dir string, pence int64) ledger.Txn {
	at := day.Add(14 * time.Hour)
	return ledger.Txn{FeedItem: starling.FeedItem{Amount: gbp(pence), Direction: dir, Status: "SETTLED", TransactionTime: at, SettlementTime: at}, Local: at}
}

func TestReconstructBalance(t *testing.T) {
	d := func(n int) time.Time { return ukd(2026, 12, n) }
	txns := []ledger.Txn{
		settledTxn(d(2), "OUT", 1000),
		settledTxn(d(3), "IN", 5000),
		settledTxn(d(3), "OUT", 200),
		settledTxn(d(5), "OUT", 700), // an internal move to a space leaves the main balance too
		settledTxn(d(5), "OUT", 100),
	}
	txns[3].Class = ledger.Internal
	pending := settledTxn(d(4), "OUT", 99999)
	pending.Status, pending.Pending = "PENDING", true
	space := settledTxn(d(4), "OUT", 88888)
	space.Space = "Holiday"
	txns = append(txns, pending, space)

	// Balance at the end of 5 Dec is 10000.00p; walk back to 1 Dec.
	h := ReconstructBalance(gbp(10000), txns, d(1), d(5))
	// 1 Dec: before the 2nd's payment; 2 Dec after it; 3 Dec after +4800; 4 Dec: no change; 5 Dec current.
	want := []int64{10000 + 800 - 4800 + 1000, 10000 + 800 - 4800, 10000 + 800, 10000 + 800, 10000}
	if len(h.Days) != 5 {
		t.Fatalf("days = %d", len(h.Days))
	}
	for i, w := range want {
		if h.Days[i].Balance != gbp(w) || !h.Days[i].Date.Equal(d(i+1)) {
			t.Errorf("day %d = %v %v, want %d", i+1, h.Days[i].Date, h.Days[i].Balance, w)
		}
	}
	if h.Min.Balance != gbp(6000) || !h.Min.Date.Equal(d(2)) {
		t.Errorf("min = %+v", h.Min)
	}
	if h.Max.Balance != gbp(10800) || !h.Max.Date.Equal(d(3)) {
		t.Errorf("max = %+v", h.Max)
	}
	if h.Average != gbp(8920) {
		t.Errorf("average = %v", h.Average)
	}
	if h.LowestDayOfMonth != 2 {
		t.Errorf("lowest day of month = %d", h.LowestDayOfMonth)
	}
}
