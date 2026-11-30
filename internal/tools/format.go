package tools

import (
	"sort"
	"time"

	"github.com/mattoddie/starling-mcp/internal/starling"
)

var london = func() *time.Location {
	l, err := time.LoadLocation("Europe/London")
	if err != nil {
		return time.UTC
	}
	return l
}()

// mask hides all but the last four characters of an identifier, such as an
// account number or IBAN: "12345678" becomes "••••5678". An identifier of four
// characters or fewer is hidden entirely. show leaves it as it is.
func mask(s string, show bool) string {
	r := []rune(s)
	switch {
	case s == "" || show:
		return s
	case len(r) <= 4:
		return "••••"
	}
	return "••••" + string(r[len(r)-4:])
}

// money shows an amount as a decimal with its currency.
func money(m starling.Money) string { return m.String() }

// localTime shows a time in UK local time.
func localTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(london).Format("2006-01-02 15:04")
}

// totalsByCurrency sums amounts per currency; currencies are never added together.
func totalsByCurrency(amounts []starling.Money) map[string]string {
	sums := map[string]int64{}
	for _, m := range amounts {
		sums[m.Currency] += m.MinorUnits
	}
	cur := make([]string, 0, len(sums))
	for c := range sums {
		cur = append(cur, c)
	}
	sort.Strings(cur)
	out := make(map[string]string, len(cur))
	for _, c := range cur {
		out[c] = money(starling.Money{Currency: c, MinorUnits: sums[c]})
	}
	return out
}
