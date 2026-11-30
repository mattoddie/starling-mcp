package starling

import (
	"fmt"
	"strconv"
	"strings"
)

// Money is an amount in minor units (pence, cents) of one currency.
type Money struct {
	Currency   string `json:"currency"`
	MinorUnits int64  `json:"minorUnits"`
}

var currencySymbols = map[string]string{"GBP": "£", "EUR": "€"}

// String shows the amount as a decimal with its currency: "£1,234.56",
// "-€0.05", or "12.34 USD" for currencies without a known symbol.
func (m Money) String() string {
	neg := m.MinorUnits < 0
	abs := uint64(m.MinorUnits)
	if neg {
		abs = -abs
	}
	whole := group(strconv.FormatUint(abs/100, 10))
	s := fmt.Sprintf("%s.%02d", whole, abs%100)
	sign := ""
	if neg {
		sign = "-"
	}
	if sym, ok := currencySymbols[m.Currency]; ok {
		return sign + sym + s
	}
	return sign + s + " " + m.Currency
}

// group inserts thousands separators into a string of digits.
func group(d string) string {
	var b strings.Builder
	for i, c := range d {
		if i > 0 && (len(d)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// Add sums two amounts of the same currency; amounts are never added across currencies.
func (m Money) Add(o Money) (Money, error) {
	if m.Currency != o.Currency {
		return Money{}, fmt.Errorf("cannot add %s to %s", o.Currency, m.Currency)
	}
	return Money{Currency: m.Currency, MinorUnits: m.MinorUnits + o.MinorUnits}, nil
}
