package ledger

import (
	"strings"
	"time"
	"unicode"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

var london = func() *time.Location {
	l, err := time.LoadLocation("Europe/London")
	if err != nil {
		return time.UTC
	}
	return l
}()

// ignoredStatuses never count towards any total.
var ignoredStatuses = map[string]bool{
	"UPCOMING": true, "UPCOMING_CANCELLED": true, "DECLINED": true, "REVERSED": true,
	"ACCOUNT_CHECK": true, "RETRYING": true, "REFUNDED": true,
}

var ownerPayCategories = map[string]string{
	"DIRECTORS_WAGES":      "salary",
	"DIVIDENDS":            "dividend",
	"PERSONAL_WITHDRAWALS": "drawings",
}

func isBusiness(t string) bool { return t == "BUSINESS" || t == "SOLE_TRADER" }

// normName compares names case-insensitively, ignoring punctuation and
// repeated spaces, and treating LIMITED as LTD.
func normName(s string) string {
	words := strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToUpper(r)
		}
		if r == '\'' || r == '’' || r == '.' {
			return -1
		}
		return ' '
	}, s))
	for i, w := range words {
		if w == "LIMITED" {
			words[i] = "LTD"
		}
	}
	return strings.Join(words, " ")
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// matches reports whether the item's counterparty is one of the accounts.
func matches(it starling.FeedItem, ms []config.AccountMatch) bool {
	name := normName(it.CounterPartyName)
	sc, an := digits(it.CounterPartySortCode), digits(it.CounterPartyAccountNumber)
	for _, m := range ms {
		if m.SortCode != "" || m.AccountNumber != "" {
			if sc != "" && an != "" && sc == digits(m.SortCode) && an == digits(m.AccountNumber) {
				return true
			}
			continue
		}
		if n := normName(m.Name); n != "" && n == name {
			return true
		}
	}
	return false
}

func matchesHolder(it starling.FeedItem, ms []OtherHolder, pred func(OtherHolder) bool) bool {
	for _, h := range ms {
		if pred(h) && (matches(it, h.Matches) || (h.Name != "" && normName(h.Name) == normName(it.CounterPartyName))) {
			return true
		}
	}
	return false
}

func ownerPayKind(it starling.FeedItem) string {
	if k, ok := ownerPayCategories[it.SpendingCategory]; ok {
		return k
	}
	ref := strings.ToLower(it.Reference)
	switch {
	case strings.Contains(ref, "salary"), strings.Contains(ref, "wage"), strings.Contains(ref, "payroll"):
		return "salary"
	case strings.Contains(ref, "div"):
		return "dividend"
	}
	return "drawings"
}

func isRoundUp(it starling.FeedItem) bool {
	return strings.Contains(it.Source, "ROUND_UP") || strings.Contains(it.SourceSubType, "ROUND_UP")
}

// Classify classifies each item. accounts maps an account UID (or its default
// category UID) to the account's name; it labels the items of that category.
// With a single account, every item (spaces included) is labelled with it.
func Classify(items []starling.FeedItem, accounts map[string]string, r Rules) []Txn {
	out := make([]Txn, 0, len(items))
	for _, it := range items {
		t := Txn{FeedItem: it, Pending: it.Status == "PENDING", Local: it.TransactionTime.In(london), Space: r.Spaces[it.CategoryUID]}
		if name, ok := accounts[it.CategoryUID]; ok {
			t.Account, t.AccountName = it.CategoryUID, name
		} else if len(accounts) == 1 {
			for uid, name := range accounts {
				t.Account, t.AccountName = uid, name
			}
		}
		t.Class, t.Reason, t.OwnerPayKind = classify(it, r)
		out = append(out, t)
	}
	return out
}

func classify(it starling.FeedItem, r Rules) (Class, string, string) {
	// 1. Status and reversals.
	if ignoredStatuses[it.Status] {
		return Ignored, "status " + it.Status, ""
	}
	if it.Source == "FASTER_PAYMENTS_REVERSAL" {
		return Ignored, "payment reversal", ""
	}
	// 2. Moves within the holder's own Starling accounts and spaces.
	switch {
	case it.CounterPartyType == "CATEGORY":
		if name := r.Spaces[it.CounterPartyUID]; name != "" {
			return Internal, "transfer with your space '" + name + "'", ""
		}
		return Internal, "transfer between your own categories", ""
	case it.Source == "INTERNAL_TRANSFER":
		return Internal, "internal transfer", ""
	case isRoundUp(it):
		return Internal, "round-up", ""
	case it.CounterPartyUID != "" && r.OwnAccountUIDs[it.CounterPartyUID]:
		return Internal, "transfer to your Starling account", ""
	}
	// 3. Owner pay.
	holderBusiness := isBusiness(r.HolderType)
	var why string
	switch {
	case matches(it, r.CompanyAccounts):
		why = "listed in STARLING_COMPANY_ACCOUNTS"
	case !holderBusiness && matchesHolder(it, r.OtherHolders, func(h OtherHolder) bool { return isBusiness(h.Type) }):
		why = "company account of another holder"
	case holderBusiness && matches(it, r.OwnAccounts):
		why = "listed in STARLING_OWN_ACCOUNTS (owner)"
	case holderBusiness && matchesHolder(it, r.OtherHolders, func(h OtherHolder) bool { return !isBusiness(h.Type) }):
		why = "personal account of another holder"
	default:
		if _, ok := ownerPayCategories[it.SpendingCategory]; ok {
			why = "spending category " + it.SpendingCategory
		}
	}
	if why != "" {
		return OwnerPay, why, ownerPayKind(it)
	}
	// 4. Own accounts elsewhere.
	if matches(it, r.OwnAccounts) {
		return Internal, "listed in STARLING_OWN_ACCOUNTS", ""
	}
	// 5. Refunds.
	if it.Direction == "IN" {
		switch {
		case it.Source == "MASTER_CARD" || it.Source == "MASTERCARD_CHARGEBACK" || it.Source == "FASTER_PAYMENTS_REFUND":
			return Refund, "money back (" + it.Source + ")", ""
		case it.CounterPartyType == "MERCHANT":
			return Refund, "money back from a merchant", ""
		}
		return Income, "money in", ""
	}
	return Spending, "money out", ""
}
