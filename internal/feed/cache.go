// Package feed caches Starling feed items in memory, tracking coverage by UK day
// so repeated and overlapping queries only fetch the days they are missing.
package feed

import (
	"context"
	"errors"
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

var errPanicked = errors.New("feed: fetch panicked")

type key struct{ account, category string }

type entry struct {
	days  map[string]time.Time // UK day (2006-01-02) -> when it was fetched
	items map[string]starling.FeedItem
	seq   uint64 // last use; lowest is evicted first
	pins  int    // active Items calls; pinned entries are not evicted
}

// flight is one in-flight upstream fetch of a run of days.
type flight struct {
	done chan struct{}
	err  error // set before done is closed
}

type flightKey struct {
	k   key
	day string
}

// Cache holds feed items per (account, category). It is safe for concurrent
// use. The mutex only guards the maps; upstream fetches run unlocked, and
// concurrent calls needing the same day wait for the one fetch in flight, so
// each day is fetched once.
type Cache struct {
	ttl      time.Duration
	maxItems int
	now      func() time.Time
	loc      *time.Location

	mu       sync.Mutex
	seq      uint64
	entries  map[key]*entry
	inflight map[flightKey]*flight
}

// New returns a Cache whose days expire after ttl and which holds at most
// maxItems items (DefaultMaxItems when maxItems <= 0).
func New(ttl time.Duration, maxItems int) *Cache {
	if maxItems <= 0 {
		maxItems = DefaultMaxItems
	}
	loc, err := time.LoadLocation("Europe/London")
	if err != nil {
		panic("feed: Europe/London unavailable: " + err.Error()) // time/tzdata is embedded
	}
	return &Cache{ttl: ttl, maxItems: maxItems, now: time.Now, loc: loc,
		entries: map[key]*entry{}, inflight: map[flightKey]*flight{}}
}

const dayLayout = "2006-01-02"

type run struct {
	from, to time.Time // [from, to)
	fl       *flight
}

// Items returns the items with TransactionTime in [from, to), fetching only the
// UK days that are missing or expired, sorted by TransactionTime then UID.
func (c *Cache) Items(ctx context.Context, f Fetcher, accountUID, categoryUID string, from, to time.Time) ([]starling.FeedItem, error) {
	if !to.After(from) {
		return nil, nil
	}
	k := key{accountUID, categoryUID}

	c.mu.Lock()
	c.entryLocked(k).pins++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.entryLocked(k).pins--
		c.evictLocked(k)
		c.mu.Unlock()
	}()

	// Days covered by [from, to), as UK-local midnights.
	first := c.dayStart(from)
	last := c.dayStart(to.Add(-time.Nanosecond))

	for {
		own, wait := c.plan(k, first, last)
		var retry bool
		if err := c.fetchRuns(ctx, f, k, own); err != nil {
			return nil, err
		}
		for _, fl := range wait {
			select {
			case <-fl.done:
				if fl.err != nil {
					retry = true // the fetcher's call failed: try the day ourselves
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if !retry {
			break
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entryLocked(k)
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
	return out, nil
}

// fetchRuns fetches and commits the runs this call owns. Whatever happens,
// including a panic in the Fetcher, every run is committed or released so no
// in-flight marker is left behind for later callers to wait on.
func (c *Cache) fetchRuns(ctx context.Context, f Fetcher, k key, own []run) error {
	next := 0 // first run not yet committed
	defer func() {
		if p := recover(); p != nil {
			for _, r := range own[next:] {
				c.commit(k, r, nil, errPanicked)
			}
			panic(p)
		}
	}()
	for ; next < len(own); next++ {
		r := own[next]
		got, err := f.Feed(ctx, k.account, k.category, r.from, r.to)
		c.commit(k, r, got, err)
		if err != nil {
			for _, rest := range own[next+1:] { // release the runs we will not fetch
				c.commit(k, rest, nil, err)
			}
			next = len(own)
			return err
		}
	}
	return nil
}

// plan finds the stale days in [first, last]. Contiguous stale days nobody is
// fetching become runs this call owns (with in-flight markers registered);
// stale days already in flight are returned to wait on.
func (c *Cache) plan(k key, first, last time.Time) (own []run, wait []*flight) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	e := c.entryLocked(k)
	seen := map[*flight]bool{}
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		if !c.stale(e, d, now) {
			continue
		}
		fk := flightKey{k, d.Format(dayLayout)}
		if fl, ok := c.inflight[fk]; ok {
			if !seen[fl] {
				seen[fl] = true
				wait = append(wait, fl)
			}
			continue
		}
		next := d.AddDate(0, 0, 1)
		if n := len(own); n > 0 && own[n-1].to.Equal(d) {
			own[n-1].to = next
			c.inflight[fk] = own[n-1].fl
		} else {
			fl := &flight{done: make(chan struct{})}
			own = append(own, run{d, next, fl})
			c.inflight[fk] = fl
		}
	}
	return own, wait
}

// commit stores a fetched run (or its failure), clears its in-flight markers
// and wakes any waiters.
func (c *Cache) commit(k key, r run, got []starling.FeedItem, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		e := c.entryLocked(k)
		// Replace the run: drop what we hold inside it (a pending item may have
		// changed or gone), then add what the fetch returned.
		for uid, it := range e.items {
			if !it.TransactionTime.Before(r.from) && it.TransactionTime.Before(r.to) {
				delete(e.items, uid)
			}
		}
		for _, it := range got {
			e.items[it.UID] = it
		}
		now := c.now()
		for d := r.from; d.Before(r.to); d = d.AddDate(0, 0, 1) {
			e.days[d.Format(dayLayout)] = now
		}
	}
	for d := r.from; d.Before(r.to); d = d.AddDate(0, 0, 1) {
		delete(c.inflight, flightKey{k, d.Format(dayLayout)})
	}
	r.fl.err = err
	close(r.fl.done)
}

// entryLocked returns k's entry, creating it, and marks it most recently used.
func (c *Cache) entryLocked(k key) *entry {
	e := c.entries[k]
	if e == nil {
		e = &entry{days: map[string]time.Time{}, items: map[string]starling.FeedItem{}}
		c.entries[k] = e
	}
	c.seq++
	e.seq = c.seq
	return e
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

// evictLocked drops least recently used unpinned entries (never keep) while over maxItems.
func (c *Cache) evictLocked(keep key) {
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
			if k == keep || e.pins > 0 {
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
