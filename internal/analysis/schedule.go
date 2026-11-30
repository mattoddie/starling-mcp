package analysis

import (
	"math"
	"time"
)

// cadence is a schedule a stream can follow: a fixed number of days, or a
// number of calendar months on a day of the month (clamped to short months).
type cadence struct {
	name    string
	days    int   // fixed period in days, or 0
	months  int   // calendar period in months, or 0
	tol     int   // days either side of the scheduled date a payment may fall
	perYear int64 // payments a year
	min     int   // fewest payments that can establish the cadence
}

// cadences in order of preference when two fit equally well.
var cadences = []cadence{
	{"weekly", 7, 0, 1, 52, 3},
	{"fortnightly", 14, 0, 2, 26, 3},
	{"monthly", 0, 1, 5, 12, 3},
	{"four-weekly", 28, 0, 3, 13, 3},
	{"quarterly", 0, 3, 6, 4, 2},
	{"annual", 0, 12, 15, 1, 2},
}

func (c cadence) approxDays() float64 {
	if c.days > 0 {
		return float64(c.days)
	}
	return float64(c.months) * 30.44
}

func dayNum(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func fromDayNum(n int) time.Time {
	u := time.Unix(int64(n)*86400, 0).UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, london)
}

// fit is a cadence fitted to a sequence of payments.
type fit struct {
	c      cadence
	anchor int // day of month (calendar cadences) or day-number offset (fixed)
	phase  int // month index modulo c.months (calendar cadences)
	slots  []int
	resid  []int
	n      int
	within int     // payments within tolerance of their scheduled date
	onePer int     // consecutive payments exactly one period apart
	score  float64 // mean distance from the schedule, in tolerances
}

func (f fit) holds() bool {
	return f.n >= f.c.min && f.within*5 >= 4*f.n && f.onePer*5 >= 4*(f.n-1)
}

func daysIn(mi int) int {
	return time.Date(mi/12, time.Month(mi%12+1)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// scheduled is the scheduled day number of month index mi for a day of month.
func scheduled(mi, anchor int) int {
	return dayNum(time.Date(mi/12, time.Month(mi%12+1), min(anchor, daysIn(mi)), 0, 0, 0, 0, time.UTC))
}

func floorDiv(a, b int) int {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// place returns the slot (period number) and the signed distance in days of
// a payment from its nearest scheduled date.
func place(p payment, c cadence, anchor, phase int) (slot, r int) {
	if c.days > 0 {
		slot = floorDiv(p.day-anchor+c.days/2, c.days)
		return slot, p.day - (anchor + slot*c.days)
	}
	m := c.months
	k0 := p.mi - ((p.mi-phase)%m+m)%m
	best := 0
	for i, k := range []int{k0 - m, k0, k0 + m} {
		d := p.day - scheduled(k, anchor)
		if i == 0 || absInt(d) < absInt(r) {
			r, best = d, k
		}
	}
	return floorDiv(best-phase, m), r
}

// fitCadence finds the anchor (day of month and month phase, or day offset)
// that puts the payments closest to their schedule.
func fitCadence(ps []payment, c cadence) fit {
	type cand struct{ anchor, phase int }
	var cands []cand
	if c.days > 0 {
		for o := 0; o < c.days; o++ {
			cands = append(cands, cand{o, 0})
		}
	} else {
		seen := map[int]bool{}
		for _, p := range ps {
			ph := p.mi % c.months
			if seen[ph] {
				continue
			}
			seen[ph] = true
			for a := 1; a <= 31; a++ {
				cands = append(cands, cand{a, ph})
			}
		}
	}
	// Most payments on schedule first, then closest to it.
	best, bestCost := cand{}, math.Inf(1)
	for _, cd := range cands {
		cost := 0.0
		for _, p := range ps {
			_, r := place(p, c, cd.anchor, cd.phase)
			if absInt(r) <= c.tol {
				cost += float64(absInt(r))
			} else {
				cost += 1000
			}
			if cost >= bestCost {
				break
			}
		}
		if cost < bestCost {
			best, bestCost = cd, cost
		}
	}
	f := fit{c: c, anchor: best.anchor, phase: best.phase, n: len(ps)}
	sum := 0
	for i, p := range ps {
		s, r := place(p, c, best.anchor, best.phase)
		f.slots, f.resid = append(f.slots, s), append(f.resid, r)
		if absInt(r) <= c.tol {
			f.within++
		}
		sum += absInt(r)
		if i > 0 && s-f.slots[i-1] == 1 {
			f.onePer++
		}
	}
	f.score = float64(sum) / float64(len(ps)) / float64(c.tol)
	return f
}

// next is the scheduled day number after the last payment.
func (f fit) next() int {
	s := f.slots[len(f.slots)-1] + 1
	if f.c.days > 0 {
		return f.anchor + s*f.c.days
	}
	return scheduled(f.phase+s*f.c.months, f.anchor)
}
