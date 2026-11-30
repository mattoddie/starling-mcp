// Package feed caches Starling feed items in memory, tracking coverage by UK day
// so repeated and overlapping queries only fetch the days they are missing.
package feed

import (
	"context"
	"sort"
	"sync"
	"time"
	_ "time/tzdata" // Europe/London must resolve in minimal containers

	"github.com/mattoddie/starling-mcp/internal/starling"
)

// DefaultMaxItems is the item cap used when New is given a non-positive maxItems.
const DefaultMaxItems = 200_000

// recentDays is how far back a day counts as recent: pending items may still
// settle, so those days refresh after ttl/5 instead of ttl.
const recentDays = 7

// Fetcher is the part of *starling.Client the cache needs.
type Fetcher interface {
	Feed(ctx context.Context, accountUID, categoryUID string, from, to time.Time) ([]starling.FeedItem, error)
}

type key struct{ account, category string }

type entry struct {
	days     map[string]time.Time // UK day (2006-01-02) -> when it was fetched
	items    map[string]starling.FeedItem
	lastUsed time.Time
	seq      uint64
}

// Cache holds feed items per (account, category). It is safe for concurrent
// use; fetches are serialised so concurrent callers never fetch the same day twice.
type Cache struct {
	ttl      time.Duration
	maxItems int
	now      func() time.Time
	loc      *time.Location

	mu      sync.Mutex
	seq     uint64
	entries map[key]*entry
}

// New returns a Cache whose days expire after ttl and which holds at most
// maxItems items (DefaultMaxItems when maxItems <= 0).
func New(ttl time.Duration, maxItems int) *Cache {
	if maxItems <= 0 {
		maxItems = DefaultMaxItems
	}
	loc, err := time.LoadLocation("Europe/London")
	if err != nil {
		loc = time.UTC
	}
	return &Cache{ttl: ttl, maxItems: maxItems, now: time.Now, loc: loc, entries: map[key]*entry{}}
}

const dayLayout = "2006-01-02"

// Items returns the items with TransactionTime in [from, to), fetching only the
// UK days that are missing or expired, sorted by TransactionTime then UID.
func (c *Cache) Items(ctx context.Context, f Fetcher, accountUID, categoryUID string, from, to time.Time) ([]starling.FeedItem, error) {
	if !to.After(from) {
		return nil, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	k := key{accountUID, categoryUID}
	e := c.entries[k]
	if e == nil {
		e = &entry{days: map[string]time.Time{}, items: map[string]starling.FeedItem{}}
		c.entries[k] = e
	}
	c.seq++
	e.seq, e.lastUsed = c.seq, now

	// Days covered by [from, to), as UK-local midnights.
	first := c.dayStart(from)
	last := c.dayStart(to.Add(-time.Nanosecond))
	var runs [][2]time.Time // contiguous missing/expired runs, [start, end)
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		if !c.stale(e, d, now) {
			continue
		}
		next := d.AddDate(0, 0, 1)
		if n := len(runs); n > 0 && runs[n-1][1].Equal(d) {
			runs[n-1][1] = next
		} else {
			runs = append(runs, [2]time.Time{d, next})
		}
	}

	for _, r := range runs {
		got, err := f.Feed(ctx, accountUID, categoryUID, r[0], r[1])
		if err != nil {
			return nil, err
		}
		// Replace the run: drop what we hold inside it (a pending item may have
		// changed or gone), then merge by UID keeping the latest UpdatedAt.
		for uid, it := range e.items {
			if !it.TransactionTime.Before(r[0]) && it.TransactionTime.Before(r[1]) {
				delete(e.items, uid)
			}
		}
		for _, it := range got {
			if old, ok := e.items[it.UID]; ok && old.UpdatedAt.After(it.UpdatedAt) {
				continue
			}
			e.items[it.UID] = it
		}
		for d := r[0]; d.Before(r[1]); d = d.AddDate(0, 0, 1) {
			e.days[d.Format(dayLayout)] = now
		}
	}

	var out []starling.FeedItem
	for _, it := range e.items {
		if !it.TransactionTime.Before(from) && it.TransactionTime.Before(to) {
			out = append(out, it)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].TransactionTime.Equal(out[j].TransactionTime) {
			return out[i].TransactionTime.Before(out[j].TransactionTime)
		}
		return out[i].UID < out[j].UID
	})

	c.evict(k)
	return out, nil
}

func (c *Cache) dayStart(t time.Time) time.Time {
	y, m, d := t.In(c.loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, c.loc)
}

func (c *Cache) stale(e *entry, day, now time.Time) bool {
	fetched, ok := e.days[day.Format(dayLayout)]
	if !ok {
		return true
	}
	age := now.Sub(fetched)
	if age > c.ttl {
		return true
	}
	recent := !day.Before(c.dayStart(now).AddDate(0, 0, -recentDays))
	return recent && age > c.ttl/5
}

// evict drops least recently used entries (never keep) while over maxItems.
func (c *Cache) evict(keep key) {
	for {
		total := 0
		for _, e := range c.entries {
			total += len(e.items)
		}
		if total <= c.maxItems {
			return
		}
		var victim *key
		for k, e := range c.entries {
			if k == keep {
				continue
			}
			if victim == nil || e.seq < c.entries[*victim].seq {
				kk := k
				victim = &kk
			}
		}
		if victim == nil {
			return
		}
		delete(c.entries, *victim)
	}
}
