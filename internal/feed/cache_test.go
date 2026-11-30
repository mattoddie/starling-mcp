package feed

import (
	"context"
	"errors"
	"fmt"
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
	// hook runs after the call is recorded and before it responds; n is the 1-based call number.
	hook func(ctx context.Context, n int, account, category string, from, to time.Time) error
}

func (f *fakeFetcher) Feed(ctx context.Context, a, c string, from, to time.Time) ([]starling.FeedItem, error) {
	f.mu.Lock()
	f.calls = append(f.calls, window{from, to})
	n := len(f.calls)
	f.mu.Unlock()
	if f.hook != nil {
		if err := f.hook(ctx, n, a, c, from, to); err != nil {
			return nil, err
		}
	}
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

	mustItems(t, c, f, "a", "c", day(2026, 1, 1), day(2026, 1, 4))
	got := mustItems(t, c, f, "a", "c", day(2026, 1, 2), day(2026, 1, 6))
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
	mustItems(t, c, f, "a", "c", day(2026, 1, 2), day(2026, 1, 6))
	if len(f.calls) != 2 {
		t.Errorf("covered window refetched: calls=%d", len(f.calls))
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
	from, to := day(2026, 11, 29), day(2026, 11, 30)

	if got := mustItems(t, c, f, "a", "c", from, to); len(got) != 1 || got[0].Amount.MinorUnits != 1000 || got[0].Status != "PENDING" {
		t.Fatalf("first = %+v", got)
	}
	phase = 1
	now = now.Add(time.Hour + time.Minute)
	got := mustItems(t, c, f, "a", "c", from, to)
	if len(got) != 1 || got[0].Amount.MinorUnits != 1250 || got[0].Status != "SETTLED" {
		t.Fatalf("after TTL = %+v, want one settled 1250", got)
	}
}

func TestRecentDaysRefreshSooner(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	f := &fakeFetcher{}
	recent := [2]time.Time{day(2026, 11, 29), day(2026, 11, 30)}
	old := [2]time.Time{day(2026, 6, 1), day(2026, 6, 2)}
	mustItems(t, c, f, "a", "c", recent[0], recent[1])
	mustItems(t, c, f, "a", "c", old[0], old[1])
	now = now.Add(15 * time.Minute) // > ttl/5, < ttl
	mustItems(t, c, f, "a", "c", old[0], old[1])
	if f.count() != 2 {
		t.Fatalf("old day refetched before ttl: calls=%d", f.count())
	}
	mustItems(t, c, f, "a", "c", recent[0], recent[1])
	if f.count() != 3 {
		t.Fatalf("recent day not refreshed after ttl/5: calls=%d", f.count())
	}
}

func TestTTLExpiry(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	f := &fakeFetcher{}
	from, to := day(2026, 3, 1), day(2026, 3, 3)
	mustItems(t, c, f, "a", "c", from, to)
	now = now.Add(59 * time.Minute)
	mustItems(t, c, f, "a", "c", from, to)
	if f.count() != 1 {
		t.Fatalf("refetched before ttl: %d", f.count())
	}
	now = now.Add(2 * time.Minute)
	mustItems(t, c, f, "a", "c", from, to)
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
	from, to := day(2026, 1, 1), day(2026, 1, 4) // 3 items per category

	mustItems(t, c, f, "a", "one", from, to)
	mustItems(t, c, f, "a", "two", from, to) // 6 > 5: evicts "one"
	if f.count() != 2 {
		t.Fatal("setup")
	}
	mustItems(t, c, f, "a", "two", from, to)
	if f.count() != 2 {
		t.Errorf("most recent category was evicted")
	}
	mustItems(t, c, f, "a", "one", from, to)
	if f.count() != 3 {
		t.Errorf("LRU category not evicted: calls=%d", f.count())
	}
}

func TestConcurrentItems(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}

	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			from := day(2026, 2, 1+i%5)
			to := day(2026, 2, 11)
			got, err := c.Items(context.Background(), f, "a", "c", from, to)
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
	// Concurrent calls share in-flight fetches, so each day (1-10 Feb) is fetched exactly once.
	days := 0
	for _, w := range f.calls {
		days += int(w.to.Sub(w.from).Round(24*time.Hour) / (24 * time.Hour))
	}
	if days != 10 {
		t.Errorf("fetched %d day-windows over %d calls, want 10 days total", days, f.count())
	}
}

func mustItems(t *testing.T, c *Cache, f Fetcher, a, cat string, from, to time.Time) []starling.FeedItem {
	t.Helper()
	got, err := c.Items(context.Background(), f, a, cat, from, to)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestDSTWindows(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	for _, tc := range []struct {
		name     string
		from, to time.Time
	}{
		{"spring forward 23h day", day(2026, 3, 29), day(2026, 3, 30)},
		{"autumn back 25h day", day(2026, 10, 25), day(2026, 10, 26)},
		{"spring span", day(2026, 3, 28), day(2026, 3, 31)},
		{"autumn span", day(2026, 10, 24), day(2026, 10, 27)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newCache(time.Hour, 0, &now)
			f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}
			got := mustItems(t, c, f, "a", "c", tc.from, tc.to)
			if len(f.calls) != 1 || !f.calls[0].from.Equal(tc.from) || !f.calls[0].to.Equal(tc.to) {
				t.Fatalf("calls = %v, want one %v..%v", f.calls, tc.from, tc.to)
			}
			want := 0
			for d := tc.from; d.Before(tc.to); d = d.AddDate(0, 0, 1) {
				want++
			}
			if len(got) != want {
				t.Errorf("items = %d, want %d", len(got), want)
			}
			mustItems(t, c, f, "a", "c", tc.from, tc.to)
			if len(f.calls) != 1 {
				t.Errorf("covered window refetched")
			}
		})
	}
}

func TestWindowStartingLateUTCDuringBST(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	before := time.Date(2026, 6, 10, 23, 10, 0, 0, time.UTC) // 00:10 BST on 11 Jun
	after := time.Date(2026, 6, 10, 23, 45, 0, 0, time.UTC)  // 00:45 BST on 11 Jun
	f := &fakeFetcher{respond: func(_, _ string, _, _ time.Time) []starling.FeedItem {
		return []starling.FeedItem{item("early", before, 1, "SETTLED", before), item("late", after, 2, "SETTLED", after)}
	}}
	from := time.Date(2026, 6, 10, 23, 30, 0, 0, time.UTC)
	got := mustItems(t, c, f, "a", "c", from, day(2026, 6, 12))
	if len(f.calls) != 1 || !f.calls[0].from.Equal(day(2026, 6, 11)) || !f.calls[0].to.Equal(day(2026, 6, 12)) {
		t.Fatalf("calls = %v, want 11 Jun..12 Jun UK days", f.calls)
	}
	if len(got) != 1 || got[0].UID != "late" {
		t.Errorf("got %+v, want only item after the window start", got)
	}
}

func TestDisjointRuns(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}
	mustItems(t, c, f, "a", "c", day(2026, 1, 3), day(2026, 1, 4))
	got := mustItems(t, c, f, "a", "c", day(2026, 1, 1), day(2026, 1, 6))
	if len(f.calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(f.calls))
	}
	if w := f.calls[1]; !w.from.Equal(day(2026, 1, 1)) || !w.to.Equal(day(2026, 1, 3)) {
		t.Errorf("run 1 = %v", w)
	}
	if w := f.calls[2]; !w.from.Equal(day(2026, 1, 4)) || !w.to.Equal(day(2026, 1, 6)) {
		t.Errorf("run 2 = %v", w)
	}
	if len(got) != 5 {
		t.Errorf("items = %d, want 5", len(got))
	}
}

func TestFetchErrorKeepsEarlierRuns(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	fail := true
	f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}
	f.hook = func(_ context.Context, n int, _, _ string, _, _ time.Time) error {
		if fail && n == 3 { // call 1 warms 3 Jan, call 2 is run [1,3), call 3 is run [4,6)
			return errors.New("boom")
		}
		return nil
	}
	mustItems(t, c, f, "a", "c", day(2026, 1, 3), day(2026, 1, 4))
	if _, err := c.Items(context.Background(), f, "a", "c", day(2026, 1, 1), day(2026, 1, 6)); err == nil {
		t.Fatal("want error")
	}
	fail = false
	got := mustItems(t, c, f, "a", "c", day(2026, 1, 1), day(2026, 1, 6))
	if len(f.calls) != 4 {
		t.Fatalf("calls = %d, want 4 (earlier run kept, only later run retried)", len(f.calls))
	}
	if w := f.calls[3]; !w.from.Equal(day(2026, 1, 4)) || !w.to.Equal(day(2026, 1, 6)) {
		t.Errorf("retry = %v, want 4 Jan..6 Jan", w)
	}
	if len(got) != 5 {
		t.Errorf("items = %d, want 5", len(got))
	}
}

func TestEvictionAcrossAccounts(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 5, &now)
	f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}
	from, to := day(2026, 1, 1), day(2026, 1, 4)
	mustItems(t, c, f, "acc1", "cat", from, to)
	mustItems(t, c, f, "acc2", "cat", from, to) // evicts acc1
	mustItems(t, c, f, "acc2", "cat", from, to)
	if f.count() != 2 {
		t.Errorf("acc2 evicted: calls=%d", f.count())
	}
	mustItems(t, c, f, "acc1", "cat", from, to)
	if f.count() != 3 {
		t.Errorf("acc1 not evicted: calls=%d", f.count())
	}
}

// blockingFetcher blocks calls for category "slow" until release is closed.
func blockingFetcher(entered chan<- struct{}, release <-chan struct{}) *fakeFetcher {
	f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}
	f.hook = func(_ context.Context, _ int, _, cat string, _, _ time.Time) error {
		if cat == "slow" {
			entered <- struct{}{}
			<-release
		}
		return nil
	}
	return f
}

func TestCacheHitNotBlockedBySlowFetch(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	f := blockingFetcher(entered, release)
	from, to := day(2026, 1, 1), day(2026, 1, 4)
	mustItems(t, c, f, "a", "fast", from, to)

	done := make(chan error, 1)
	go func() { _, err := c.Items(context.Background(), f, "a", "slow", from, to); done <- err }()
	<-entered

	hit := make(chan error, 1)
	go func() {
		got, err := c.Items(context.Background(), f, "a", "fast", from, to)
		if err == nil && len(got) != 3 {
			err = fmt.Errorf("hit items = %d, want 3", len(got))
		}
		hit <- err
	}()
	select {
	case err := <-hit:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cache hit blocked behind a slow fetch on another key")
	}
	other := make(chan error, 1)
	go func() { _, err := c.Items(context.Background(), f, "b", "fast", from, to); other <- err }()
	select {
	case err := <-other:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Fatal("fetch on another key blocked behind a slow fetch")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestCancelledWaiterReturnsPromptly(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	entered, release := make(chan struct{}, 2), make(chan struct{})
	f := blockingFetcher(entered, release)
	from, to := day(2026, 1, 1), day(2026, 1, 4)

	done := make(chan error, 1)
	go func() { _, err := c.Items(context.Background(), f, "a", "slow", from, to); done <- err }()
	<-entered

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	res := make(chan error, 1)
	go func() { _, err := c.Items(ctx, f, "a", "slow", from, to); res <- err }()
	select {
	case err := <-res:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v, want deadline exceeded", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled call kept waiting for another call's fetch")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f.count() != 1 {
		t.Errorf("calls = %d, want 1 (waiter must not refetch)", f.count())
	}
}

func TestPanickingFetcherReleasesInflight(t *testing.T) {
	now := day(2026, 11, 30).Add(10 * time.Hour)
	c := newCache(time.Hour, 0, &now)
	f := &fakeFetcher{respond: func(_, _ string, from, to time.Time) []starling.FeedItem { return itemsIn(from, to) }}
	panicking := true
	f.hook = func(_ context.Context, n int, _, _ string, _, _ time.Time) error {
		if panicking && n == 2 { // call 1 warms 3 Jan; call 2 is run [1,3)
			panic("boom")
		}
		return nil
	}
	mustItems(t, c, f, "a", "c", day(2026, 1, 3), day(2026, 1, 4))
	func() {
		defer func() {
			if recover() == nil {
				t.Error("panic was swallowed")
			}
		}()
		c.Items(context.Background(), f, "a", "c", day(2026, 1, 1), day(2026, 1, 6))
	}()
	panicking = false

	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() {
		got, err := c.Items(context.Background(), f, "a", "c", day(2026, 1, 1), day(2026, 1, 6))
		done <- result{len(got), err}
	}()
	select {
	case r := <-done:
		if r.err != nil || r.n != 5 {
			t.Errorf("items = %d err = %v, want 5 items", r.n, r.err)
		}
	case <-time.After(time.Second):
		t.Fatal("later call blocked on a leaked in-flight marker")
	}
}
