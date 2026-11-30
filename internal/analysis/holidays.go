package analysis

import "time"

// bankHolidays are the bank holidays in England and Wales for 2020 to 2030,
// including the one-off days (the 2020 VE Day move, the 2022 Jubilee and state
// funeral, the 2023 coronation) and substitute days. Outside those years only
// weekends count as non-working days.
var bankHolidays = func() map[string]bool {
	m := map[string]bool{}
	add := func(y int, mo time.Month, d int) {
		m[time.Date(y, mo, d, 0, 0, 0, 0, time.UTC).Format("2006-01-02")] = true
	}
	firstMonday := func(y int, mo time.Month) int {
		d := time.Date(y, mo, 1, 0, 0, 0, 0, time.UTC)
		for d.Weekday() != time.Monday {
			d = d.AddDate(0, 0, 1)
		}
		return d.Day()
	}
	lastMonday := func(y int, mo time.Month) int {
		d := time.Date(y, mo+1, 0, 0, 0, 0, 0, time.UTC) // the last day of the month
		for d.Weekday() != time.Monday {
			d = d.AddDate(0, 0, -1)
		}
		return d.Day()
	}
	for y := 2020; y <= 2030; y++ {
		switch time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).Weekday() {
		case time.Saturday:
			add(y, 1, 3)
		case time.Sunday:
			add(y, 1, 2)
		default:
			add(y, 1, 1)
		}
		em, ed := easter(y)
		e := time.Date(y, em, ed, 0, 0, 0, 0, time.UTC)
		for _, d := range []time.Time{e.AddDate(0, 0, -2), e.AddDate(0, 0, 1)} {
			add(y, d.Month(), d.Day())
		}
		switch y {
		case 2020:
			add(y, 5, 8) // the early May bank holiday moved for VE Day
		case 2023:
			add(y, 5, 1)
			add(y, 5, 8) // the coronation
		default:
			add(y, 5, firstMonday(y, 5))
		}
		if y == 2022 {
			add(y, 6, 2) // the spring bank holiday moved for the Platinum Jubilee
			add(y, 6, 3)
			add(y, 9, 19) // the Queen's funeral
		} else {
			add(y, 5, lastMonday(y, 5))
		}
		add(y, 8, lastMonday(y, 8))
		switch time.Date(y, 12, 25, 0, 0, 0, 0, time.UTC).Weekday() {
		case time.Saturday:
			add(y, 12, 27)
			add(y, 12, 28)
		case time.Sunday:
			add(y, 12, 26)
			add(y, 12, 27)
		case time.Friday:
			add(y, 12, 25)
			add(y, 12, 28)
		default:
			add(y, 12, 25)
			add(y, 12, 26)
		}
	}
	return m
}()

// easter returns the month and day of Easter Sunday (Meeus/Jones/Butcher).
func easter(y int) (time.Month, int) {
	a, b, c := y%19, y/100, y%100
	d, e := b/4, b%4
	f := (b + 8) / 25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	return time.Month((h + l - 7*m + 114) / 31), (h+l-7*m+114)%31 + 1
}

// isWorkingDay says whether d is neither a weekend day nor a bank holiday in
// England and Wales. Bank holidays are known only for 2020 to 2030; outside
// those years only weekends are non-working.
func isWorkingDay(d time.Time) bool {
	if wd := d.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return false
	}
	y, m, dd := d.Date()
	return !bankHolidays[time.Date(y, m, dd, 0, 0, 0, 0, time.UTC).Format("2006-01-02")]
}

// onOrBeforeWorkingDay moves d back to the nearest working day.
func onOrBeforeWorkingDay(d time.Time) time.Time {
	for !isWorkingDay(d) {
		d = d.AddDate(0, 0, -1)
	}
	return d
}
