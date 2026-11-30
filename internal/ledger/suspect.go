package ledger

import (
	"sort"
	"strings"

	"github.com/mattoddie/starling-mcp/internal/starling"
)

// Suspect is an unlisted counterparty that looks like the holder's own account.
type Suspect struct {
	Counterparty string
	Count        int
	Total        starling.Money // sum of absolute amounts, in one currency
	Example      string         // UID of one transaction
}

// SuspectOwn finds counterparties not classed as internal or owner pay whose
// name contains the holder's surname and first initial (or full name), seen at
// least twice. They are likely accounts the user forgot to list.
func SuspectOwn(txns []Txn, holderName string) []Suspect {
	toks := strings.Fields(NormName(holderName))
	if len(toks) == 0 {
		return nil
	}
	first, sur := toks[0], toks[len(toks)-1]
	full := strings.Join(toks, " ")
	looksOwn := func(name string) bool {
		n := NormName(name)
		if n == "" {
			return false
		}
		if strings.Contains(" "+n+" ", " "+full+" ") {
			return true
		}
		if len(toks) < 2 {
			return false
		}
		hasSur, hasFirst := false, false
		for _, w := range strings.Fields(n) {
			if w == sur {
				hasSur = true
			} else if strings.HasPrefix(w, first[:1]) {
				hasFirst = true
			}
		}
		return hasSur && hasFirst
	}
	type key struct{ name, cur string }
	byKey := map[key]*Suspect{}
	var order []key
	for _, t := range txns {
		switch t.Class {
		case Internal, OwnerPay, Ignored:
			continue
		}
		if !looksOwn(t.CounterPartyName) {
			continue
		}
		k := key{NormName(t.CounterPartyName), t.Amount.Currency}
		s := byKey[k]
		if s == nil {
			s = &Suspect{Counterparty: t.CounterPartyName, Total: starling.Money{Currency: t.Amount.Currency}, Example: t.UID}
			byKey[k] = s
			order = append(order, k)
		}
		s.Count++
		a := t.Amount.MinorUnits
		if a < 0 {
			a = -a
		}
		s.Total.MinorUnits += a
	}
	var out []Suspect
	for _, k := range order {
		if byKey[k].Count >= 2 {
			out = append(out, *byKey[k])
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Total.MinorUnits > out[j].Total.MinorUnits })
	return out
}
