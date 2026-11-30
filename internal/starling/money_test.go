package starling_test

import (
	"testing"

	"github.com/mattoddie/starling-mcp/internal/starling"
)

func TestMoneyString(t *testing.T) {
	for _, c := range []struct {
		m    starling.Money
		want string
	}{
		{starling.Money{Currency: "GBP", MinorUnits: 123456}, "£1,234.56"},
		{starling.Money{Currency: "EUR", MinorUnits: 5}, "€0.05"},
		{starling.Money{Currency: "GBP", MinorUnits: -300}, "-£3.00"},
		{starling.Money{Currency: "USD", MinorUnits: 1234}, "12.34 USD"},
		{starling.Money{Currency: "GBP", MinorUnits: 100000000}, "£1,000,000.00"},
	} {
		if got := c.m.String(); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.m, got, c.want)
		}
	}
}

func TestMoneyAdd(t *testing.T) {
	got, err := starling.Money{Currency: "GBP", MinorUnits: 150}.Add(starling.Money{Currency: "GBP", MinorUnits: 250})
	if err != nil || got.MinorUnits != 400 || got.Currency != "GBP" {
		t.Errorf("%+v %v", got, err)
	}
}

func TestMoneyAddCurrencyMismatch(t *testing.T) {
	if _, err := (starling.Money{Currency: "GBP", MinorUnits: 1}).Add(starling.Money{Currency: "EUR", MinorUnits: 1}); err == nil {
		t.Error("expected an error adding across currencies")
	}
}
