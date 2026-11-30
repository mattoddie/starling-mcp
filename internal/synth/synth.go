// Package synth generates realistic, fictional Starling histories together with
// an exact answer key (Truth) of everything planted in them. It is how the
// analysis detectors are tuned and scored; no real bank data is ever used.
//
// Conventions:
//   - The person is "J SMITH" and their company is "SMITH CONSULTING LTD".
//   - Feed is keyed by category UID. The main account's feed is
//     Accounts[0].DefaultCategory; each space has its own feed, keyed by the
//     space's UID, holding the other side of every move.
//   - Every feed is sorted by transaction time (oldest first), then UID.
//   - Times are UTC; days, direct debit shifting and salary dates follow
//     Europe/London and England and Wales bank holidays.
//   - Amounts are positive minor units, Direction carries the sign. An FX
//     purchase's Amount is the pounds debited including the fee.
//   - Card payments settle one or two working days later; those not yet settled
//     at the end of the history are PENDING with no settlement time.
//   - Annual streams need a history of at least a year to appear; the answer
//     key only lists what was actually generated inside [from, to).
package synth

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Europe/London must resolve in minimal containers

	"github.com/mattoddie/starling-mcp/internal/starling"
)

// Profile selects which kind of account holder to generate.
type Profile string

// The available profiles.
const (
	Personal Profile = "personal"
	Business Profile = "business"
)

// Truth is the answer key: everything the generator planted. Scoring rules:
//
//   - Recurring is authoritative and complete: a detector is right to report a
//     stream if and only if it matches an entry (counterparty after removing
//     processor decoration such as "SQ *", "PAYPAL *", store numbers and
//     "*1A2B3" suffixes). Everything not in Recurring is non-recurring.
//   - NotRecurring marks deliberate look-alikes (exact-interval FX purchases,
//     merchants hit only two or three times at roughly monthly spacing). They
//     must not be reported as recurring; reporting one is a decoy false positive.
//   - Ignored items (UPCOMING, UPCOMING_CANCELLED, REVERSED, RETRYING,
//     ACCOUNT_CHECK, DECLINED, REFUNDED, and FASTER_PAYMENTS_REVERSAL money-back
//     items) must contribute to no total, income, refund or recurring stream.
//   - Unusual lists only planted items: big one-offs (personal 500+, business
//     above any VAT payment), the second item of each duplicate pair, and
//     first-time merchants of 50.00 or more that appear exactly once. The
//     long tail of one-off merchants is below 50.00 and is deliberately not
//     listed; it is ordinary noise. UnusualKind says which kind each UID is.
//   - Refunds are money-back IN items. A partial refund's purchase stays
//     SETTLED; a full refund's purchase is REFUNDED and in Ignored.
type Truth struct {
	Recurring []TruthRecurring    // every recurring stream, in either direction
	Income    []TruthIncome       // money coming in from a source (regular or not)
	OwnerPay  []starling.FeedItem // items that are owner pay (salary and dividends)
	Internal  []string            // feed item UIDs that are internal moves (both sides, incl. transfers to the holder's own account elsewhere)
	Refunds   []string            // UIDs of the money-back items
	Unusual   []string            // UIDs planted as unusual (big one-off, duplicate charge, first-time merchant)

	// Additions beyond the minimal key.
	FX             []string          // foreign currency purchases (with a fee)
	Ignored        []string          // items that must not count (see above)
	PendingSettled []TruthPending    // pre-authorisations that settled at a lower amount
	NotRecurring   []string          // look-alike decoys that must not be reported as recurring
	UnusualKind    map[string]string // Unusual uid -> big_one_off | duplicate | first_time_merchant
}

// TruthRecurring is one recurring stream. Amounts and UIDs list every
// occurrence in chronological order. PriceChangedAt is the first occurrence at
// a new price (zero if the price never changed). Ended means the stream stopped
// before the end of the history.
type TruthRecurring struct {
	Counterparty, Interval string // interval is weekly|monthly|quarterly|annual
	Amounts                []int64
	PriceChangedAt         time.Time
	Ended                  bool

	Direction string   // IN or OUT
	UIDs      []string // the feed items, same order as Amounts
	Variable  bool     // the amount varies freely (card DD, energy, a florist); dates may drift too
}

// TruthIncome is a source of money in. Interval is weekly|monthly|quarterly|annual,
// or "irregular" for clients paying when they pay (Amount is then the mean).
type TruthIncome struct {
	Source   string
	Interval string
	Amount   int64
	UIDs     []string
}

// TruthPending records a pre-authorisation that settled for less.
type TruthPending struct {
	UID                             string
	AuthorisedAmount, SettledAmount int64
}

// Generated is a complete synthetic history.
type Generated struct {
	Accounts        []starling.Account
	SpaceCategories []string
	Feed            map[string][]starling.FeedItem
	Truth           Truth
	HolderName      string

	Spaces []starling.Space // the spaces behind SpaceCategories
}

var london = mustLoad("Europe/London")

func mustLoad(name string) *time.Location {
	l, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return l
}

type gen struct {
	seed             int64
	p                Profile
	from, to         time.Time
	firstDay, last   time.Time // London midnights of the first and last day
	mainCat          string
	accountName      string
	spaceName        map[string]string
	feed             map[string][]starling.FeedItem
	uids             map[string]bool
	out              Generated
	holder, employer string
}

// Generate builds a deterministic history of profile p covering [from, to).
func Generate(seed int64, p Profile, from, to time.Time) Generated {
	g := &gen{seed: seed, p: p, from: from, to: to, spaceName: map[string]string{},
		feed: map[string][]starling.FeedItem{}, uids: map[string]bool{}, employer: "SMITH CONSULTING LTD"}
	g.firstDay = g.day(from)
	g.last = g.day(to.Add(-time.Nanosecond))
	g.mainCat = g.uid("category:main")
	g.accountName = "Personal"
	g.holder = "J SMITH"
	if p == Business {
		g.accountName = "Business"
		g.holder = g.employer
	}
	g.out.HolderName = g.holder
	g.out.Accounts = []starling.Account{{UID: g.uid("account:main"), Name: g.accountName, Type: "PRIMARY", Currency: "GBP",
		DefaultCategory: g.mainCat, CreatedAt: from.AddDate(-1, 0, 0)}}

	if p == Business {
		g.space("Tax Pot", "savings")
		g.business()
	} else {
		g.space("Round-ups", "savings")
		g.space("Bills Pot", "spending")
		g.personal()
	}
	g.finish()
	return g.out
}

// ---- infrastructure --------------------------------------------------------

var (
	prefixRe = regexp.MustCompile(`^(SQ \*|PAYPAL \*|TST\* |SP \*|IZ \*)`)
	suffixRe = regexp.MustCompile(`( \*[0-9A-Z]{5}| \d{3,5})$`)
	legalRe  = regexp.MustCompile(` (LTD|LIMITED)$`)
)

// Norm reduces a counterparty name to the form a detector should compare:
// upper case, without processor decoration, store numbers or a legal suffix.
func Norm(name string) string {
	n := strings.ToUpper(strings.TrimSpace(name))
	n = prefixRe.ReplaceAllString(n, "")
	n = suffixRe.ReplaceAllString(n, "")
	return legalRe.ReplaceAllString(strings.TrimSpace(n), "")
}

// decorate adds the kind of processor noise real card statements have.
func decorate(name string, r *rand.Rand) string {
	switch r.Intn(10) {
	case 0:
		return "SQ *" + strings.ToUpper(name)
	case 1:
		return "PAYPAL *" + strings.ToUpper(name)
	case 2:
		return fmt.Sprintf("%s %04d", name, 100+r.Intn(900))
	case 3:
		return fmt.Sprintf("%s *%s", name, strings.ToUpper(strconv.FormatInt(int64(r.Intn(60466176)+60466176), 36))[:5])
	case 4:
		return strings.ToUpper(name)
	}
	return name
}

// messyCat leaves a share of items uncategorised or mis-categorised, as the
// real app does. The truth never relies on SpendingCategory.
func messyCat(r *rand.Rand, cat string) string {
	switch u := r.Float64(); {
	case u < 0.07:
		return []string{"NONE", "OTHER", "GENERAL"}[r.Intn(3)]
	case u < 0.10:
		return []string{"SHOPPING", "PAYMENTS", "EXPENSES"}[r.Intn(3)]
	}
	return cat
}

// variant picks one of "a|b|c"; {MON} becomes the upper case month.
func variant(spec string, day time.Time, r *rand.Rand) string {
	parts := strings.Split(spec, "|")
	return strings.ReplaceAll(parts[r.Intn(len(parts))], "{MON}", strings.ToUpper(day.Format("Jan")))
}

func (g *gen) rng(key string) *rand.Rand {
	h := fnv.New64a()
	fmt.Fprintf(h, "%d/%s", g.seed, key)
	return rand.New(rand.NewSource(int64(h.Sum64())))
}

func (g *gen) uid(key string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d/%s", g.seed, key)))
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", binary.BigEndian.Uint32(sum[0:4]), binary.BigEndian.Uint16(sum[4:6]),
		binary.BigEndian.Uint16(sum[6:8]), binary.BigEndian.Uint16(sum[8:10]), binary.BigEndian.Uint64(sum[8:16])&0xffffffffffff)
}

func (g *gen) day(t time.Time) time.Time {
	t = t.In(london)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, london)
}

// frac is the London day a fraction of the way through the history.
func (g *gen) frac(f float64) time.Time {
	return g.day(g.from.Add(time.Duration(float64(g.to.Sub(g.from)) * f)))
}

func at(day time.Time, h, m int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, london).UTC()
}

func nextWD(d time.Time) time.Time { // first working day strictly after d
	for d = d.AddDate(0, 0, 1); !isWorkingDay(d); d = d.AddDate(0, 0, 1) {
	}
	return d
}

func onOrAfterWD(d time.Time) time.Time {
	for ; !isWorkingDay(d); d = d.AddDate(0, 0, 1) {
	}
	return d
}

func onOrBeforeWD(d time.Time) time.Time {
	for ; !isWorkingDay(d); d = d.AddDate(0, 0, -1) {
	}
	return d
}

func noShift(d time.Time) time.Time { return d }

func gbp(v int64) starling.Money { return starling.Money{Currency: "GBP", MinorUnits: v} }

func pct(v int64, f float64) int64 { return int64(math.Round(float64(v) * f)) }

func (g *gen) space(name, kind string) string {
	uid := g.uid("space:" + name)
	g.spaceName[uid] = name
	g.out.SpaceCategories = append(g.out.SpaceCategories, uid)
	g.out.Spaces = append(g.out.Spaces, starling.Space{UID: uid, Name: name, Kind: kind, Category: uid, Balance: gbp(0), Target: gbp(0)})
	return uid
}

func (g *gen) spaceUID(name string) string {
	for uid, n := range g.spaceName {
		if n == name {
			return uid
		}
	}
	panic("unknown space " + name)
}

// resolve sets the status and settlement time of an item that has not got
// them yet. Card payments settle in one to two working days.
func (g *gen) resolve(key string, it *starling.FeedItem) {
	switch it.Status {
	case "DECLINED", "PENDING", "UPCOMING", "UPCOMING_CANCELLED", "REVERSED", "RETRYING", "ACCOUNT_CHECK":
		return
	}
	if !it.SettlementTime.IsZero() {
		return
	}
	settle := it.TransactionTime
	if it.Source == "MASTER_CARD" {
		r := g.rng("settle:" + key)
		d := nextWD(g.day(it.TransactionTime))
		if r.Float64() < 0.25 {
			d = nextWD(d)
		}
		settle = at(d, 1+r.Intn(4), r.Intn(60))
	}
	if !settle.Before(g.to) {
		it.Status = "PENDING"
		return
	}
	if it.Status == "" {
		it.Status = "SETTLED"
	}
	it.SettlementTime = settle
}

// add completes an item, records it in its feed and returns the final item.
// It reports false (and records nothing) if the item falls outside the history.
// Moves to a space also create the space's side of the move.
func (g *gen) add(key string, it starling.FeedItem) (starling.FeedItem, bool) {
	future := it.Status == "UPCOMING" || it.Status == "UPCOMING_CANCELLED" // planned dates lie after the end
	if it.TransactionTime.Before(g.from) || (!future && !it.TransactionTime.Before(g.to)) {
		return it, false
	}
	it.UID = g.uid("item:" + key)
	if g.uids[it.UID] {
		panic("duplicate synth key " + key)
	}
	g.uids[it.UID] = true
	if it.CategoryUID == "" {
		it.CategoryUID = g.mainCat
	}
	if it.Amount.Currency == "" {
		it.Amount.Currency = "GBP"
	}
	if it.SourceAmount.Currency == "" {
		it.SourceAmount = it.Amount
	}
	if it.Country == "" {
		it.Country = "GB"
	}
	if it.CounterPartyUID == "" {
		it.CounterPartyUID = g.uid(strings.ToLower(it.CounterPartyType) + ":" + Norm(it.CounterPartyName))
	}
	g.resolve(key, &it)
	it.UpdatedAt = it.TransactionTime
	if !it.SettlementTime.IsZero() {
		it.UpdatedAt = it.SettlementTime
	}
	g.feed[it.CategoryUID] = append(g.feed[it.CategoryUID], it)

	if _, ok := g.spaceName[it.CounterPartyUID]; ok && it.Source == "INTERNAL_TRANSFER" && it.CounterPartyType == "CATEGORY" {
		m := it
		m.UID = g.uid("item:" + key + "#space")
		m.CategoryUID = it.CounterPartyUID
		m.CounterPartyUID = g.mainCat
		m.CounterPartyName = g.accountName
		m.Direction = "IN"
		if it.Direction == "IN" {
			m.Direction = "OUT"
		}
		g.feed[m.CategoryUID] = append(g.feed[m.CategoryUID], m)
		g.out.Truth.Internal = append(g.out.Truth.Internal, it.UID, m.UID)
	}
	return it, true
}

func (g *gen) finish() {
	for cat := range g.feed {
		items := g.feed[cat]
		sort.SliceStable(items, func(i, j int) bool {
			if !items[i].TransactionTime.Equal(items[j].TransactionTime) {
				return items[i].TransactionTime.Before(items[j].TransactionTime)
			}
			return items[i].UID < items[j].UID
		})
	}
	g.out.Feed = g.feed
	for i := range g.out.Spaces {
		var bal int64
		for _, it := range g.feed[g.out.Spaces[i].UID] {
			if it.Direction == "IN" {
				bal += it.Amount.MinorUnits
			} else {
				bal -= it.Amount.MinorUnits
			}
		}
		g.out.Spaces[i].Balance = gbp(bal)
	}
}

// ---- item builders ---------------------------------------------------------

type builder func(day time.Time, amt int64, r *rand.Rand) starling.FeedItem

func ddBuilder(name, ref, cat string) builder {
	return func(day time.Time, amt int64, r *rand.Rand) starling.FeedItem {
		return starling.FeedItem{Direction: "OUT", Source: "DIRECT_DEBIT", SourceSubType: "NOT_APPLICABLE", CounterPartyType: "MERCHANT",
			CounterPartyName: name, Reference: ref, SpendingCategory: cat, Amount: gbp(amt), TransactionTime: at(day, 2, r.Intn(50))}
	}
}

func cardBuilder(name, cat, sub string, online bool) builder {
	return func(day time.Time, amt int64, r *rand.Rand) starling.FeedItem {
		return starling.FeedItem{Direction: "OUT", Source: "MASTER_CARD", SourceSubType: sub, CounterPartyType: "MERCHANT",
			CounterPartyName: decorate(name, r), SpendingCategory: messyCat(r, cat), Amount: gbp(amt), TransactionTime: at(day, 1+r.Intn(4), r.Intn(60))}
	}
}

func fpOut(name, sort, acct, ref, cat string) builder {
	return func(day time.Time, amt int64, r *rand.Rand) starling.FeedItem {
		return starling.FeedItem{Direction: "OUT", Source: "FASTER_PAYMENTS_OUT", SourceSubType: "NOT_APPLICABLE", CounterPartyType: "PAYEE",
			CounterPartyName: variant(name, day, r), CounterPartySortCode: sort, CounterPartyAccountNumber: acct, Reference: variant(ref, day, r),
			SpendingCategory: cat, Amount: gbp(amt), TransactionTime: at(day, 9, r.Intn(30))}
	}
}

func fpIn(name, sort, acct, ref, cat string) builder {
	return func(day time.Time, amt int64, r *rand.Rand) starling.FeedItem {
		return starling.FeedItem{Direction: "IN", Source: "FASTER_PAYMENTS_IN", SourceSubType: "NOT_APPLICABLE", CounterPartyType: "SENDER",
			CounterPartyName: variant(name, day, r), CounterPartySortCode: sort, CounterPartyAccountNumber: acct, Reference: variant(ref, day, r),
			SpendingCategory: cat, Amount: gbp(amt), TransactionTime: at(day, 7+r.Intn(2), r.Intn(60))}
	}
}

func (g *gen) spaceMove(name, ref, cat string) builder {
	uid := g.spaceUID(name)
	return func(day time.Time, amt int64, r *rand.Rand) starling.FeedItem {
		return starling.FeedItem{Direction: "OUT", Source: "INTERNAL_TRANSFER", SourceSubType: "TRANSFER_SAME_CURRENCY", CounterPartyType: "CATEGORY",
			CounterPartyUID: uid, CounterPartyName: name, Reference: ref, SpendingCategory: cat, Amount: gbp(amt),
			TransactionTime: at(day, 6, r.Intn(60))}
	}
}

// ---- recurring streams -----------------------------------------------------

type stream struct {
	name     string // unique key
	interval string
	dates    []time.Time
	amount   func(i int, d time.Time, r *rand.Rand) int64
	build    builder
	track    bool    // record PriceChangedAt
	ended    bool    // the stream stopped before the end
	skipProb float64 // chance an occurrence is silently skipped
	owner    bool    // owner pay
	income   bool    // also an income source
	internal bool    // an own-account transfer outside Starling

	variable  bool                      // amount varies freely
	drift     int                       // card dates wander by up to this many days either way
	retryAt   int                       // occurrence whose first attempt is DECLINED and retried 3 days later
	catchUpAt int                       // occurrence skipped, then collected double the next time
	upDay     int                       // day of month of the next, still UPCOMING, payment
	upShift   func(time.Time) time.Time // working-day shift for that payment
	cp        string                    // canonical counterparty for the key, if the names vary
}

// nextMonthly is the first monthly date (shifted) on or after the end of the history.
func (g *gen) nextMonthly(day int, shift func(time.Time) time.Time) time.Time {
	f := g.last
	for m := time.Date(f.Year(), f.Month(), 1, 0, 0, 0, 0, london); ; m = m.AddDate(0, 1, 0) {
		if d := shift(time.Date(m.Year(), m.Month(), day, 0, 0, 0, 0, london)); !d.Before(g.to) {
			return d
		}
	}
}

func constant(v int64) func(int, time.Time, *rand.Rand) int64 {
	return func(int, time.Time, *rand.Rand) int64 { return v }
}

func (g *gen) monthly(day int, lo, hi time.Time, skip func(time.Month) bool, shift func(time.Time) time.Time) []time.Time {
	var out []time.Time
	f := g.firstDay
	for m := time.Date(f.Year(), f.Month(), 1, 0, 0, 0, 0, london); !m.After(g.last); m = m.AddDate(0, 1, 0) {
		if skip != nil && skip(m.Month()) {
			continue
		}
		d := shift(time.Date(m.Year(), m.Month(), day, 0, 0, 0, 0, london))
		if d.Before(lo) || !d.Before(hi) {
			continue
		}
		out = append(out, d)
	}
	return out
}

func (g *gen) allMonthly(day int, shift func(time.Time) time.Time) []time.Time {
	return g.monthly(day, g.firstDay, g.to, nil, shift)
}

func (g *gen) quarterly(day int, months []time.Month, shift func(time.Time) time.Time) []time.Time {
	skip := func(m time.Month) bool {
		for _, q := range months {
			if q == m {
				return false
			}
		}
		return true
	}
	return g.monthly(day, g.firstDay, g.to, skip, shift)
}

func (g *gen) weekly(wd time.Weekday) []time.Time {
	var out []time.Time
	d := g.firstDay
	for d.Weekday() != wd {
		d = d.AddDate(0, 0, 1)
	}
	for ; d.Before(g.to); d = d.AddDate(0, 0, 7) {
		out = append(out, d)
	}
	return out
}

func (g *gen) annual(anchor time.Time) []time.Time {
	var out []time.Time
	for d := anchor; d.Before(g.to); d = d.AddDate(1, 0, 0) {
		out = append(out, d)
	}
	return out
}

func (g *gen) recurring(s stream) {
	r := g.rng("stream:" + s.name)
	tr := TruthRecurring{Interval: s.interval, Ended: s.ended, Variable: s.variable}
	for i, d := range s.dates {
		if s.skipProb > 0 && r.Float64() < s.skipProb {
			continue
		}
		if s.catchUpAt > 0 && i == s.catchUpAt {
			continue
		}
		key := s.name + "#" + d.Format("2006-01-02")
		amt := s.amount(i, d, r)
		if s.catchUpAt > 0 && i == s.catchUpAt+1 {
			amt *= 2
		}
		if s.drift > 0 {
			d = d.AddDate(0, 0, r.Intn(2*s.drift+1)-s.drift)
		}
		if s.retryAt > 0 && i == s.retryAt {
			fail := s.build(d, amt, r)
			fail.Status = "DECLINED"
			if got, ok := g.add(key+"#declined", fail); ok {
				g.out.Truth.Ignored = append(g.out.Truth.Ignored, got.UID)
			}
			d = d.AddDate(0, 0, 3)
		}
		it, ok := g.add(key, s.build(d, amt, r))
		if !ok {
			continue
		}
		if tr.Counterparty == "" {
			tr.Counterparty, tr.Direction = it.CounterPartyName, it.Direction
			if it.Source == "MASTER_CARD" {
				tr.Counterparty = s.name // card names are decorated; the key holds the clean one
			}
			if s.cp != "" {
				tr.Counterparty = s.cp
			}
		}
		if s.track && tr.PriceChangedAt.IsZero() && len(tr.Amounts) > 0 && amt != tr.Amounts[0] {
			tr.PriceChangedAt = it.TransactionTime
		}
		tr.Amounts = append(tr.Amounts, amt)
		tr.UIDs = append(tr.UIDs, it.UID)
		if s.owner {
			g.out.Truth.OwnerPay = append(g.out.Truth.OwnerPay, it)
		}
		if s.internal {
			g.out.Truth.Internal = append(g.out.Truth.Internal, it.UID)
		}
	}
	if len(tr.UIDs) == 0 {
		return
	}
	if s.upDay > 0 {
		if d := g.nextMonthly(s.upDay, s.upShift); d.Sub(g.to) <= 10*24*time.Hour {
			up := s.build(d, s.amount(len(s.dates), d, r), r)
			up.Status = "UPCOMING"
			if got, ok := g.add(s.name+"#upcoming", up); ok {
				g.out.Truth.Ignored = append(g.out.Truth.Ignored, got.UID)
			}
		}
	}
	g.out.Truth.Recurring = append(g.out.Truth.Recurring, tr)
	if s.income {
		g.out.Truth.Income = append(g.out.Truth.Income, TruthIncome{Source: tr.Counterparty, Interval: s.interval,
			Amount: tr.Amounts[len(tr.Amounts)-1], UIDs: tr.UIDs})
	}
}

// stepAt returns an amount function that is before until the date from on, then after.
func stepAt(from time.Time, before, after int64) func(int, time.Time, *rand.Rand) int64 {
	return func(_ int, d time.Time, _ *rand.Rand) int64 {
		if d.Before(from) {
			return before
		}
		return after
	}
}

// ---- noise and planted events ----------------------------------------------

func poisson(r *rand.Rand, mean float64) int {
	l, k, p := math.Exp(-mean), 0, 1.0
	for p > l {
		k++
		p *= r.Float64()
	}
	return k - 1
}

// tailMerchants expands prefixes x types into a long tail of one-off shops.
func tailMerchants(prefixes []string, types [][2]string) []merchant {
	var out []merchant
	for _, p := range prefixes {
		for _, t := range types {
			out = append(out, merchant{p + " " + t[0], t[1], 120, 4900, 1, false, [2]int{9, 21}, 0})
		}
	}
	return out
}

func (g *gen) noise(table, tail []merchant, tailProb, weekday, weekend float64, receiptProb float64, roundUps bool) {
	total := 0
	for _, m := range table {
		total += m.weight
	}
	used := map[string]bool{}
	for d := g.firstDay; !d.After(g.last); d = d.AddDate(0, 0, 1) {
		ds := d.Format("2006-01-02")
		mean := weekday
		if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
			mean = weekend
		}
		n := poisson(g.rng("noisecount:"+ds), mean)
		for i := 0; i < n; i++ {
			key := fmt.Sprintf("noise:%s:%d", ds, i)
			r := g.rng(key)
			var m merchant
			picked := false
			if len(tail) > 0 && r.Float64() < tailProb { // each tail merchant is used once
				start := r.Intn(len(tail))
				for k := 0; k < len(tail); k++ {
					if c := tail[(start+k)%len(tail)]; !used[c.name] {
						m, picked, used[c.name] = c, true, true
						m.online = r.Intn(4) == 0
						break
					}
				}
			}
			if !picked {
				pick := r.Intn(total)
				for _, m = range table {
					if pick -= m.weight; pick < 0 {
						break
					}
				}
			}
			u := r.Float64()
			amt := m.lo + int64(float64(m.hi-m.lo)*u*u)
			if prices := fixedPrices[m.name]; len(prices) > 0 && r.Float64() < 0.8 {
				amt = prices[r.Intn(len(prices))]
			}
			sub := "ONLINE"
			if !m.online {
				sub = []string{"CONTACTLESS", "CONTACTLESS", "APPLE_PAY", "APPLE_PAY", "APPLE_PAY", "CHIP_AND_PIN"}[r.Intn(6)]
			}
			h := m.hours[0] + r.Intn(m.hours[1]-m.hours[0])
			it := starling.FeedItem{Direction: "OUT", Source: "MASTER_CARD", SourceSubType: sub, CounterPartyType: "MERCHANT",
				CounterPartyName: decorate(m.name, r), SpendingCategory: messyCat(r, m.cat), Amount: gbp(amt), TransactionTime: at(d, h, r.Intn(60)),
				HasReceipt: r.Float64() < receiptProb}
			g.resolve(key, &it)
			if m.preauth > 0 && it.Status == "PENDING" {
				it.Amount = gbp(m.preauth) // still showing the hold
			}
			it, ok := g.add(key, it)
			if !ok {
				continue
			}
			if m.preauth > 0 && it.Status == "SETTLED" {
				g.out.Truth.PendingSettled = append(g.out.Truth.PendingSettled, TruthPending{UID: it.UID, AuthorisedAmount: m.preauth, SettledAmount: amt})
			}
			if roundUps && it.Status == "SETTLED" && amt%100 != 0 {
				g.add("roundup:"+key, starling.FeedItem{Direction: "OUT", Source: "INTERNAL_TRANSFER", SourceSubType: "TRANSFER_SAME_CURRENCY",
					CounterPartyType: "CATEGORY", CounterPartyUID: g.spaceUID("Round-ups"), CounterPartyName: "Round-ups", Reference: "Round-up",
					SpendingCategory: "SAVING", Amount: gbp(100 - amt%100), TransactionTime: it.SettlementTime})
			}
		}
	}
}

// fx plants foreign currency purchases with a fee, every `every` days.
func (g *gen) fx(name string, startDay, every int) {
	for n, d := 0, g.firstDay.AddDate(0, 0, startDay); d.Before(g.to); n, d = n+1, d.AddDate(0, 0, every) {
		key := fmt.Sprintf("fx:%s:%d", name, n)
		r := g.rng(key)
		usd := int64(1500 + r.Intn(4500))
		rate := 1.22 + 0.04*math.Sin(float64(n)/3)
		conv := pct(usd, 1/rate)
		fee := pct(conv, 0.0275)
		it := starling.FeedItem{Direction: "OUT", Source: "MASTER_CARD", SourceSubType: "ONLINE", CounterPartyType: "MERCHANT",
			CounterPartyName: name, SpendingCategory: "SUBSCRIPTIONS", Country: "US", Amount: gbp(conv + fee),
			SourceAmount: starling.Money{Currency: "USD", MinorUnits: usd}, TotalFees: gbp(fee), TransactionTime: at(d, 9+r.Intn(12), r.Intn(60))}
		if g.p == Business {
			it.SpendingCategory = "SOFTWARE_AND_SUBSCRIPTIONS"
		}
		if it, ok := g.add(key, it); ok {
			g.out.Truth.FX = append(g.out.Truth.FX, it.UID)
			g.out.Truth.NotRecurring = append(g.out.Truth.NotRecurring, it.UID) // exact intervals, but not a subscription
		}
	}
}

// declined plants declined card attempts, which must never count.
func (g *gen) declined(prob float64) {
	f := g.firstDay
	for m := time.Date(f.Year(), f.Month(), 1, 0, 0, 0, 0, london); !m.After(g.last); m = m.AddDate(0, 1, 0) {
		key := "declined:" + m.Format("2006-01")
		r := g.rng(key)
		if r.Float64() >= prob {
			continue
		}
		it := starling.FeedItem{Direction: "OUT", Source: "MASTER_CARD", SourceSubType: "ONLINE", CounterPartyType: "MERCHANT",
			CounterPartyName: "Brightpath Marketplace", SpendingCategory: "SHOPPING", Status: "DECLINED", Amount: gbp(int64(2000 + r.Intn(18000))),
			TransactionTime: at(m.AddDate(0, 0, r.Intn(27)), 10+r.Intn(10), r.Intn(60))}
		if g.p == Business {
			it.SpendingCategory = "OTHER"
		}
		if it, ok := g.add(key, it); ok {
			g.out.Truth.Ignored = append(g.out.Truth.Ignored, it.UID)
		}
	}
}

type ev struct {
	f         float64
	name, cat string
	amt, back int64 // back: refunded amount (refunds only)
	fp        bool  // refund of a bank transfer rather than a card payment
}

func cardItem(name, cat string, amt int64, t time.Time) starling.FeedItem {
	return starling.FeedItem{Direction: "OUT", Source: "MASTER_CARD", SourceSubType: "CHIP_AND_PIN", CounterPartyType: "MERCHANT",
		CounterPartyName: name, SpendingCategory: cat, Amount: gbp(amt), TransactionTime: t}
}

func fpItem(dir, source, name, cat string, amt int64, t time.Time) starling.FeedItem {
	cp := "PAYEE"
	if dir == "IN" {
		cp = "SENDER"
	}
	return starling.FeedItem{Direction: dir, Source: source, SourceSubType: "NOT_APPLICABLE", CounterPartyType: cp, CounterPartyName: name,
		CounterPartySortCode: "404040", CounterPartyAccountNumber: "70112233", Reference: "INV", SpendingCategory: cat, Amount: gbp(amt), TransactionTime: t}
}

// events plants the one-offs: big payments, first-time merchants, duplicate
// charges and refunds (full, partial and by bank transfer).
func (g *gen) events(bigs, firsts, dups, refunds []ev) {
	unusual := func(kind, key string, it starling.FeedItem) {
		if it, ok := g.add(key, it); ok {
			g.out.Truth.Unusual = append(g.out.Truth.Unusual, it.UID)
			if g.out.Truth.UnusualKind == nil {
				g.out.Truth.UnusualKind = map[string]string{}
			}
			g.out.Truth.UnusualKind[it.UID] = kind
		}
	}
	for i, e := range bigs {
		unusual("big_one_off", fmt.Sprintf("event:big:%d", i), cardItem(e.name, e.cat, e.amt, at(g.frac(e.f), 12+i, 12+i)))
	}
	for i, e := range firsts {
		unusual("first_time_merchant", fmt.Sprintf("event:first:%d", i), cardItem(e.name, e.cat, e.amt, at(g.frac(e.f), 10+i, 41)))
	}
	for i, e := range dups {
		d := g.frac(e.f)
		gap := []int{3, 1, 7, 2}[i%4]
		g.add(fmt.Sprintf("event:dup:%d:a", i), cardItem(e.name, e.cat, e.amt, at(d, 16, 20)))
		unusual("duplicate", fmt.Sprintf("event:dup:%d:b", i), cardItem(e.name, e.cat, e.amt, at(d, 16, 20+gap)))
	}
	for i, e := range refunds {
		rd := g.frac(e.f)
		buy := cardItem(e.name, e.cat, e.amt, at(rd, 13, 5))
		back := cardItem(e.name, e.cat, e.back, at(rd.AddDate(0, 0, 6), 10, 30))
		back.Direction = "IN"
		if e.fp {
			buy = fpItem("OUT", "FASTER_PAYMENTS_OUT", e.name, e.cat, e.amt, at(rd, 13, 5))
			back = fpItem("IN", "FASTER_PAYMENTS_REFUND", e.name, e.cat, e.back, at(rd.AddDate(0, 0, 6), 10, 30))
		}
		if got, ok := g.add(fmt.Sprintf("event:refund:%d", i), back); ok {
			g.out.Truth.Refunds = append(g.out.Truth.Refunds, got.UID)
			if e.back == e.amt {
				buy.Status = "REFUNDED"
			}
		}
		if got, ok := g.add(fmt.Sprintf("event:refunded:%d", i), buy); ok && got.Status == "REFUNDED" {
			g.out.Truth.Ignored = append(g.out.Truth.Ignored, got.UID)
		}
	}
}

// decoys plants merchants that look recurring but are not: two or three hits
// at roughly monthly spacing with varying amounts.
func (g *gen) decoys(name, cat string, base int64, f float64, gaps []int) {
	d := g.frac(f)
	for i := 0; i <= len(gaps); i++ {
		key := fmt.Sprintf("decoy:%s:%d", name, i)
		r := g.rng(key)
		amt := base + int64(float64(base)*(r.Float64()-0.5)*0.24)
		it := cardItem(name, cat, amt, at(d, 10+r.Intn(8), r.Intn(60)))
		it.SourceSubType = "CONTACTLESS"
		if it, ok := g.add(key, it); ok {
			g.out.Truth.NotRecurring = append(g.out.Truth.NotRecurring, it.UID)
		}
		if i < len(gaps) {
			d = d.AddDate(0, 0, gaps[i]+r.Intn(5)-2)
		}
	}
}

// oddStatuses plants items whose status means they must not count: a payment
// reversed by the bank, one being retried, one awaiting a payee check and a
// cancelled upcoming payment.
func (g *gen) oddStatuses(reversed, retrying, check, cancelled string, cat string) {
	ignore := func(it starling.FeedItem, ok bool) {
		if ok {
			g.out.Truth.Ignored = append(g.out.Truth.Ignored, it.UID)
		}
	}
	rd := g.frac(0.33)
	pay := fpItem("OUT", "FASTER_PAYMENTS_OUT", reversed, cat, 18000, at(rd, 11, 2))
	pay.Status = "REVERSED"
	ignore(g.add("status:reversed", pay))
	ignore(g.add("status:reversal", fpItem("IN", "FASTER_PAYMENTS_REVERSAL", reversed, cat, 18000, at(rd.AddDate(0, 0, 2), 8, 40))))
	r := fpItem("OUT", "FASTER_PAYMENTS_OUT", retrying, cat, 42000, at(g.frac(0.94), 14, 5))
	r.Status = "RETRYING"
	ignore(g.add("status:retrying", r))
	c := fpItem("OUT", "FASTER_PAYMENTS_OUT", check, cat, 9500, at(g.frac(0.96), 9, 50))
	c.Status = "ACCOUNT_CHECK"
	ignore(g.add("status:check", c))
	x := fpItem("OUT", "FASTER_PAYMENTS_OUT", cancelled, cat, 30000, at(g.day(g.to).AddDate(0, 0, 3), 9, 0))
	x.Status = "UPCOMING_CANCELLED"
	ignore(g.add("status:cancelled", x))
}

// ---- profiles --------------------------------------------------------------

const (
	salaryPence   = 104800
	raisedSalary  = 112500
	dividendPence = 840000
)

var dividendMonths = []time.Month{time.January, time.April, time.July, time.October}

func (g *gen) span(f float64) time.Time { return g.frac(f) }

func (g *gen) personal() {
	from, to := g.firstDay, g.to
	g.recurring(stream{name: "salary", interval: "monthly", dates: g.allMonthly(25, onOrBeforeWD), amount: stepAt(g.span(0.6), salaryPence, raisedSalary),
		build: fpIn("SMITH CONSULTING LTD|SMITH CONSULTING LTD|SMITH CONSULTING LTD|SMITH CONSULTING", "010203", "04050607", "SALARY|SALARY|J SMITH {MON}|SMITH CONS|", "INCOME"),
		owner: true, income: true, track: true, cp: g.employer})
	g.recurring(stream{name: "dividend", interval: "quarterly", dates: g.quarterly(12, dividendMonths, onOrAfterWD), amount: constant(dividendPence),
		build: fpIn("SMITH CONSULTING LTD|SMITH CONSULTING LTD|SMITH CONSULTING", "010203", "04050607", "DIVIDEND|DIV|J SMITH|", "INCOME"),
		owner: true, income: true, cp: g.employer})

	g.recurring(stream{name: "StreamFlix", interval: "monthly", dates: g.allMonthly(6, noShift), track: true, drift: 2,
		amount: stepAt(g.span(0.5), 1099, 1299), build: cardBuilder("StreamFlix", "SUBSCRIPTIONS", "CARD_SUBSCRIPTION", true)})
	g.recurring(stream{name: "TuneBox", interval: "monthly", dates: g.allMonthly(18, noShift), amount: constant(1199), drift: 1, retryAt: 7,
		build: cardBuilder("TuneBox", "SUBSCRIPTIONS", "CARD_SUBSCRIPTION", true)})
	endAt := g.span(0.55)
	g.recurring(stream{name: "Brightlearn Languages", interval: "monthly", dates: g.monthly(9, from, endAt, nil, noShift), amount: constant(999), drift: 2,
		build: cardBuilder("Brightlearn Languages", "EDUCATION", "CARD_SUBSCRIPTION", true), ended: endAt.Before(to)})
	g.recurring(stream{name: "CloudVault Storage", interval: "monthly", dates: g.monthly(21, g.span(0.4), to, nil, noShift), amount: constant(299), drift: 3,
		build: cardBuilder("CloudVault Storage", "SUBSCRIPTIONS", "CARD_SUBSCRIPTION", true)})
	g.recurring(stream{name: "Peakfit Gyms", interval: "monthly", dates: g.allMonthly(3, onOrAfterWD), amount: constant(3499), catchUpAt: 9,
		build: ddBuilder("Peakfit Gyms", "PF-20481", "FITNESS"), upDay: 3, upShift: onOrAfterWD})
	g.recurring(stream{name: "Wexbury Borough Council", interval: "monthly", track: true, amount: func(_ int, d time.Time, _ *rand.Rand) int64 {
		y := d.Year() // tax years start in April
		if d.Month() < time.April {
			y--
		}
		return pct(15400, math.Pow(1.05, float64(y-2024)))
	}, dates: g.monthly(15, from, to, func(m time.Month) bool { return m == time.February || m == time.March }, onOrAfterWD),
		build: ddBuilder("Wexbury Borough Council", "CT-77310", "COUNCIL_TAX_PAID_BY_YOU")})
	g.recurring(stream{name: "Hollin Building Society", interval: "monthly", dates: g.allMonthly(1, onOrAfterWD), amount: constant(114237),
		build: ddBuilder("Hollin Building Society", "MTG-5530921", "MORTGAGE"), upDay: 1, upShift: onOrAfterWD})
	g.recurring(stream{name: "Brightvale Energy", interval: "monthly", dates: g.allMonthly(20, onOrAfterWD), track: true,
		amount: stepAt(g.span(0.7), 9800, 13100), build: ddBuilder("Brightvale Energy", "BV-904417", "UTILITIES")})
	g.recurring(stream{name: "Marlow Card Services", interval: "monthly", dates: g.allMonthly(22, onOrAfterWD), variable: true,
		amount: func(_ int, _ time.Time, r *rand.Rand) int64 { return 12000 + r.Int63n(66000) },
		build:  ddBuilder("Marlow Card Services", "MCS-4471", "CREDIT_CARD_REPAYMENTS")})
	g.recurring(stream{name: "Kestrel Mobile", interval: "monthly", dates: g.allMonthly(14, onOrAfterWD), amount: constant(2800),
		build: ddBuilder("Kestrel Mobile", "KM-118830", "BILLS_AND_SERVICES")})
	g.recurring(stream{name: "Nettle & Fern Florist", interval: "monthly", dates: g.allMonthly(12, noShift), variable: true, drift: 5,
		amount: func(_ int, _ time.Time, r *rand.Rand) int64 { return 2200 + r.Int63n(1900) },
		build:  cardBuilder("Nettle & Fern Florist", "GIFTS", "CONTACTLESS", false)})
	g.recurring(stream{name: "Corvane Home Insurance", interval: "annual", dates: g.annual(g.firstDay.AddDate(0, 0, 45)), track: true,
		amount: func(i int, _ time.Time, _ *rand.Rand) int64 { return pct(38640, math.Pow(1.07, float64(i))) },
		build:  cardBuilder("Corvane Home Insurance", "INSURANCE", "ONLINE", true)})
	g.recurring(stream{name: "Greenfield Veg Box", interval: "weekly", dates: g.weekly(time.Thursday), amount: constant(1850), skipProb: 0.05,
		build: cardBuilder("Greenfield Veg Box", "GROCERIES", "ONLINE", true)})
	g.recurring(stream{name: "ISA", interval: "monthly", dates: g.allMonthly(26, onOrAfterWD), amount: constant(50000), internal: true,
		build: fpOut("J SMITH", "090909", "12121212", "ISA", "SAVING")})
	g.recurring(stream{name: "Bills Pot", interval: "monthly", dates: g.allMonthly(27, noShift), amount: constant(25000),
		build: g.spaceMove("Bills Pot", "Monthly bills", "PERSONAL_TRANSFERS")})

	g.noise(personalMerchants, tailMerchants(personalTailPrefixes, personalTailTypes), 0.2, 1.8, 2.4, 0, true)
	g.fx("Pinecone Cloud Tools", 20, 45)
	g.declined(0.35)
	g.events(
		[]ev{{f: 0.12, name: "Hartley Home Appliances", cat: "HOME", amt: 234900}, {f: 0.41, name: "Oakridge Furniture Showroom", cat: "HOME", amt: 89900},
			{f: 0.77, name: "Norland Cycles", cat: "BIKE", amt: 142000}},
		[]ev{{f: 0.08, name: "Kestrel Outdoor Gear", cat: "SHOPPING", amt: 38999}, {f: 0.27, name: "Foxbury Estate Winery", cat: "DRINKS", amt: 6400},
			{f: 0.52, name: "Lindqvist Lighting", cat: "HOME", amt: 12750}, {f: 0.66, name: "Tarragon Cookery School", cat: "EDUCATION", amt: 8500},
			{f: 0.9, name: "Wyndham Spa Retreat", cat: "PERSONAL_CARE", amt: 21500}},
		[]ev{{f: 0.23, name: "Ravensdale Garden Centre", cat: "GARDEN", amt: 6480}, {f: 0.49, name: "Cobble Lane Tyres", cat: "CAR", amt: 11900},
			{f: 0.85, name: "Mintlake Bookshop", cat: "SHOPPING", amt: 2350}},
		[]ev{{f: 0.35, name: "Linden & Co Home", cat: "SHOPPING", amt: 12900, back: 12900}, {f: 0.58, name: "Outerwear Outlet", cat: "CLOTHES", amt: 8700, back: 3500},
			{f: 0.72, name: "Redwater Lettings", cat: "RENT", amt: 25000, back: 25000, fp: true}})
	g.decoys("Orrin Tyres & Exhaust", "CAR", 8200, 0.20, []int{31, 30})
	g.decoys("Pellam Dental Practice", "MEDICAL", 6500, 0.15, []int{183})
	g.decoys("Fennick Locksmiths", "HOME", 3500, 0.60, []int{29})
	g.oddStatuses("Redmoor Plumbing", "Halden Joinery", "Wexford Removals", "Brindle Storage", "HOME")
}

func (g *gen) business() {
	from, to := g.firstDay, g.to
	g.recurring(stream{name: "owner salary", interval: "monthly", dates: g.allMonthly(25, onOrBeforeWD), amount: stepAt(g.span(0.6), salaryPence, raisedSalary), owner: true,
		track: true, build: fpOut("J SMITH", "090909", "12121212", "SALARY|SALARY|J SMITH {MON}|", "DIRECTORS_WAGES"), cp: "J SMITH"})
	g.recurring(stream{name: "owner dividend", interval: "quarterly", dates: g.quarterly(12, dividendMonths, onOrAfterWD), amount: constant(dividendPence), owner: true,
		build: fpOut("J SMITH", "090909", "12121212", "DIVIDEND|DIV|", "DIVIDENDS"), cp: "J SMITH"})
	g.recurring(stream{name: "HMRC VAT", interval: "quarterly", dates: g.quarterly(7, []time.Month{2, 5, 8, 11}, onOrAfterWD), variable: true,
		amount: func(_ int, _ time.Time, r *rand.Rand) int64 { return int64(190000 + r.Intn(150000)) },
		build:  fpOut("HMRC VAT", "080001", "30012345", "VAT 123456789", "VAT")})
	g.recurring(stream{name: "Starling Bank", interval: "monthly", dates: g.allMonthly(1, noShift), amount: constant(700),
		build: func(day time.Time, amt int64, r *rand.Rand) starling.FeedItem {
			return starling.FeedItem{Direction: "OUT", Source: "SUBSCRIPTION_CHARGE", SourceSubType: "NOT_APPLICABLE", CounterPartyType: "STARLING",
				CounterPartyName: "Starling Bank", Reference: "Account fee", SpendingCategory: "BANK_CHARGES", Amount: gbp(amt), TransactionTime: at(day, 0, 5+r.Intn(20))}
		}})
	sw := func(name string) builder {
		return cardBuilder(name, "SOFTWARE_AND_SUBSCRIPTIONS", "CARD_SUBSCRIPTION", true)
	}
	g.recurring(stream{name: "Ledgerly Accounting Software", interval: "monthly", dates: g.allMonthly(4, noShift), track: true, drift: 1,
		amount: stepAt(g.span(0.5), 2600, 2900), build: sw("Ledgerly Accounting Software")})
	endAt := g.span(0.6)
	g.recurring(stream{name: "MailPilot", interval: "monthly", dates: g.monthly(11, from, endAt, nil, noShift), amount: constant(1200), drift: 2,
		build: sw("MailPilot"), ended: endAt.Before(to)})
	g.recurring(stream{name: "TimeLedger Tracker", interval: "monthly", dates: g.monthly(19, g.span(0.35), to, nil, noShift), amount: constant(800), drift: 1,
		build: sw("TimeLedger Tracker")})
	g.recurring(stream{name: "Codehaven Hosting", interval: "monthly", dates: g.allMonthly(15, noShift), amount: constant(4850), retryAt: 9, drift: 1,
		build: sw("Codehaven Hosting")})
	g.recurring(stream{name: "DesignDeck Pro", interval: "annual", dates: g.annual(g.firstDay.AddDate(0, 0, 80)), amount: constant(23988), drift: 2,
		build: sw("DesignDeck Pro")})
	g.recurring(stream{name: "Tillbrook Accountants", interval: "monthly", dates: g.allMonthly(5, onOrAfterWD), amount: constant(18000),
		build: ddBuilder("Tillbrook Accountants", "TA-3302", "ACCOUNTANCY_FEES"), upDay: 5, upShift: onOrAfterWD})
	g.recurring(stream{name: "Voxline Mobile", interval: "monthly", dates: g.allMonthly(14, onOrAfterWD), amount: constant(2200),
		build: ddBuilder("Voxline Mobile", "VX-60417", "PHONE_AND_INTERNET")})
	g.recurring(stream{name: "Northfield Utilities", interval: "monthly", dates: g.allMonthly(21, onOrAfterWD), variable: true,
		amount: func(_ int, _ time.Time, r *rand.Rand) int64 { return 14000 + r.Int63n(12000) },
		build:  ddBuilder("Northfield Utilities", "NU-77120", "UTILITIES")})
	g.recurring(stream{name: "Brewhouse Catering Co", interval: "monthly", dates: g.allMonthly(9, noShift), variable: true, drift: 4,
		amount: func(_ int, _ time.Time, r *rand.Rand) int64 { return 6000 + r.Int63n(12000) },
		build:  cardBuilder("Brewhouse Catering Co", "BUSINESS_ENTERTAINMENT", "ONLINE", true)})
	g.recurring(stream{name: "Tax Pot", interval: "monthly", dates: g.allMonthly(26, noShift), amount: constant(140000),
		build: g.spaceMove("Tax Pot", "Tax pot", "TAX_POT_SAVINGS")})
	g.recurring(stream{name: "Orchard Health Trust", interval: "monthly", dates: g.allMonthly(28, onOrBeforeWD), amount: constant(240000), income: true,
		build: fpIn("ORCHARD HEALTH TRUST", "202020", "31415926", "RETAINER", "REVENUE")})
	g.clients()

	g.noise(businessMerchants, tailMerchants(businessTailPrefixes, businessTailTypes), 0.15, 0.65, 0.1, 0.45, false)
	g.fx("Cobalt API Services Inc", 10, 38)
	g.declined(0.15)
	g.events(
		// every big one-off is above the largest VAT payment (339,999p)
		[]ev{{f: 0.12, name: "Bramwell Computers", cat: "COMPUTER_HARDWARE", amt: 389000}, {f: 0.41, name: "Stanhope Office Fit-out", cat: "FURNITURE_AND_EQUIPMENT", amt: 465000},
			{f: 0.77, name: "Corvid Workstations", cat: "EQUIPMENT", amt: 612000}},
		[]ev{{f: 0.2, name: "Tidewater Conference Centre", cat: "TRAINING", amt: 39500}, {f: 0.38, name: "Larkspur Print & Design", cat: "MARKETING", amt: 7800},
			{f: 0.6, name: "Ashgrove Legal Services", cat: "PROFESSIONAL_SERVICES", amt: 18000}, {f: 0.88, name: "Penhallow Events", cat: "BUSINESS_ENTERTAINMENT", amt: 9400}},
		[]ev{{f: 0.3, name: "Ironbridge Print Services", cat: "OFFICE_AND_POSTAGE_COSTS", amt: 8640}, {f: 0.55, name: "Calder Couriers", cat: "OFFICE_AND_POSTAGE_COSTS", amt: 4200},
			{f: 0.83, name: "Brookside Hosting Co", cat: "SOFTWARE_AND_SUBSCRIPTIONS", amt: 2900}},
		[]ev{{f: 0.45, name: "Pixelforge Fonts", cat: "SOFTWARE_AND_SUBSCRIPTIONS", amt: 7900, back: 7900}, {f: 0.62, name: "Pixelgrid Components", cat: "EQUIPMENT", amt: 15600, back: 6000},
			{f: 0.75, name: "Dunmore Office Supplies", cat: "OFFICE_AND_POSTAGE_COSTS", amt: 21000, back: 21000, fp: true}})
	g.decoys("Hexley Courier", "TRAVEL", 5400, 0.22, []int{30, 33})
	g.decoys("Avonlea Signage", "MARKETING", 22000, 0.50, []int{62})
	g.oddStatuses("Wick & Sons Ltd", "Carrow Joinery", "Eskdale Services", "Harlow Fixings Ltd", "OTHER")
}

// clients plants irregular client receipts: one to three a month, paid on
// working days, invoice amounts including VAT.
func (g *gen) clients() {
	type tally struct {
		sum  int64
		uids []string
	}
	got := make([]tally, len(irregularClients))
	inv := 100
	f := g.firstDay
	for m := time.Date(f.Year(), f.Month(), 1, 0, 0, 0, 0, london); !m.After(g.last); m = m.AddDate(0, 1, 0) {
		r := g.rng("clients:" + m.Format("2006-01"))
		for i, n := 0, 1+r.Intn(3); i < n; i++ {
			ci := r.Intn(len(irregularClients))
			c := irregularClients[ci]
			net := c.lo + r.Int63n(c.hi-c.lo)
			amt := (net - net%5000) * 6 / 5
			inv++
			d := onOrAfterWD(m.AddDate(0, 0, r.Intn(28)))
			it := fpIn(c.name, "303030", fmt.Sprintf("%08d", 20000000+ci*1111), fmt.Sprintf("INV-%04d", inv), "REVENUE")(d, amt, r)
			if it, ok := g.add(fmt.Sprintf("client:%s:%d", m.Format("2006-01"), i), it); ok {
				got[ci].sum += amt
				got[ci].uids = append(got[ci].uids, it.UID)
			}
		}
	}
	for i, t := range got {
		if len(t.uids) > 0 {
			g.out.Truth.Income = append(g.out.Truth.Income, TruthIncome{Source: irregularClients[i].name, Interval: "irregular",
				Amount: t.sum / int64(len(t.uids)), UIDs: t.uids})
		}
	}
}
