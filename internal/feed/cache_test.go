package feed

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/starling"
)

var _ Fetcher = (*starling.Client)(nil)

type window struct{ from, to time.Time }

type fakeFetcher struct {
	mu      sync.Mutex
	calls   []window
	respond func(account, category string, from, to time.Time) []starling.FeedItem
}

func (f *fakeFetcher) Feed(_ context.Context, a, c string, from, to time.Time) ([]starling.FeedItem, error) {
	f.mu.Lock()
	f.calls = append(f.calls, window{from, to})
	f.mu.Unlock()
	if f.respond == nil {
		return nil, nil
	}
	return f.respond(a, c, from, to), nil
}

func (f *fakeFetcher) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

var london, _ = time.LoadLocation("Europe/London")

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, london) }

func item(uid string, at time.Time, amount int64, status string, updated time.Time) starling.FeedItem {
	return starling.FeedItem{UID: uid, TransactionTime: at, Status: status, UpdatedAt: updated,
		Amount: starling.Money{Currency: "GBP", MinorUnits: amount}}
}

// itemsIn serves one item per UK day inside [from, to).
func itemsIn(from, to time.Time) []starling.FeedItem {
	var out []starling.FeedItem
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		out = append(out, item("u"+d.Format("0102"), d.Add(12*time.Hour), 100, "SETTLED", d))
	}
	return out
}

func newCache(ttl time.Duration, max int, now *time.Time) *Cache {
	c := New(ttl, max)
	c.now = func() time.Time { return *now }
	return c
}

func TestFetchesOnlyMissingDays(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}
	ctx := context.Background()

	if _, err := c.Items(ctx, f, "a", "c", day(2026, 1, 1), day(2026, 1, 4)); err != nil {
		t.Fatal(err)
	}
	got, err := c.Items(ctx, f, "a", "c", day(2026, 1, 2), day(2026, 1, 6))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(f.calls))
	}
	if w := f.calls[1]; !w.from.Equal(day(2026, 1, 4)) || !w.to.Equal(day(2026, 1, 6)) {
		t.Errorf("second fetch = %v..%v, want 4 Jan..6 Jan", w.from, w.to)
	}
	if len(got) != 4 {
		t.Errorf("items = %d, want 4 (2-5 Jan)", len(got))
	}
	// Fully covered window: no further fetch.
	if _, err := c.Items(ctx, f, "a", "c", day(2026, 1, 2), day(2026, 1, 6)); err != nil || len(f.calls) != 2 {
		t.Errorf("covered window refetched: calls=%d err=%v", len(f.calls), err)
	}
}

func TestPendingSettlesAtNewAmount(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	at := day(2026, 11, 29).Add(15 * time.Hour)
	phase := 0
	f := &fakeFetcher{respond: func(_, _ string, _, _ time.Time) []starling.FeedItem {
		if phase == 0 {
			return []starling.FeedItem{item("tx1", at, 1000, "PENDING", at)}
		}
		return []starling.FeedItem{item("tx1", at, 1250, "SETTLED", at.Add(time.Hour))}
	}}
	ctx := context.Background()
	from, to := day(2026, 11, 29), day(2026, 11, 30)

	if got, _ := c.Items(ctx, f, "a", "c", from, to); len(got) != 1 || got[0].Amount.MinorUnits != 1000 || got[0].Status != "PENDING" {
		t.Fatalf("first = %+v", got)
	}
	phase = 1
	now = now.Add(time.Hour + time.Minute)
	got, err := c.Items(ctx, f, "a", "c", from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Amount.MinorUnits != 1250 || got[0].Status != "SETTLED" {
		t.Fatalf("after TTL = %+v, want one settled 1250", got)
	}
}

func TestRecentDaysRefreshSooner(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	f := &fakeFetcher{}
	ctx := context.Background()
	recent := [2]time.Time{day(2026, 11, 29), day(2026, 11, 30)}
	old := [2]time.Time{day(2026, 6, 1), day(2026, 6, 2)}
	c.Items(ctx, f, "a", "c", recent[0], recent[1])
	c.Items(ctx, f, "a", "c", old[0], old[1])
	now = now.Add(15 * time.Minute) // > ttl/5, < ttl
	c.Items(ctx, f, "a", "c", old[0], old[1])
	if f.count() != 2 {
		t.Fatalf("old day refetched before ttl: calls=%d", f.count())
	}
	c.Items(ctx, f, "a", "c", recent[0], recent[1])
	if f.count() != 3 {
		t.Fatalf("recent day not refreshed after ttl/5: calls=%d", f.count())
	}
}

func TestTTLExpiry(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	f := &fakeFetcher{}
	ctx := context.Background()
	from, to := day(2026, 3, 1), day(2026, 3, 3)
	c.Items(ctx, f, "a", "c", from, to)
	now = now.Add(59 * time.Minute)
	c.Items(ctx, f, "a", "c", from, to)
	if f.count() != 1 {
		t.Fatalf("refetched before ttl: %d", f.count())
	}
	now = now.Add(2 * time.Minute)
	c.Items(ctx, f, "a", "c", from, to)
	if f.count() != 2 {
		t.Fatalf("not refetched after ttl: %d", f.count())
	}
	if w := f.calls[1]; !w.from.Equal(from) || !w.to.Equal(to) {
		t.Errorf("refetch window = %v..%v", w.from, w.to)
	}
}

func TestEviction(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 5, &now)
	f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}
	ctx := context.Background()
	from, to := day(2026, 1, 1), day(2026, 1, 4) // 3 items per category

	c.Items(ctx, f, "a", "one", from, to)
	c.Items(ctx, f, "a", "two", from, to) // 6 > 5: evicts "one"
	if f.count() != 2 {
		t.Fatal("setup")
	}
	c.Items(ctx, f, "a", "two", from, to)
	if f.count() != 2 {
		t.Errorf("most recent category was evicted")
	}
	c.Items(ctx, f, "a", "one", from, to)
	if f.count() != 3 {
		t.Errorf("LRU category not evicted: calls=%d", f.count())
	}
}

func TestConcurrentItems(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			from := day(2026, 2, 1+i%5)
			to := day(2026, 2, 11)
			got, err := c.Items(ctx, f, "a", "c", from, to)
			if err != nil {
				errs <- err.Error()
				return
			}
			if want := 10 - i%5; len(got) != want {
				errs <- "wrong item count"
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	// Fetches are serialised, so each day (1-10 Feb) is fetched exactly once.
	days := 0
	for _, w := range f.calls {
		days += int(w.to.Sub(w.from).Round(24*time.Hour) / (24 * time.Hour))
	}
	if days != 10 {
		t.Errorf("fetched %d day-windows over %d calls, want 10 days total", days, f.count())
	}
}
