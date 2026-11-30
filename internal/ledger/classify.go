package ledger

import (
	"regexp"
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
	"ACCOUNT_CHECK": true, "RETRYING": true,
}

var ownerPayCategories = map[string]string{
	"DIRECTORS_WAGES":      "salary",
	"DIVIDENDS":            "dividend",
	"PERSONAL_WITHDRAWALS": "drawings",
}

func isBusiness(t string) bool { return t == "BUSINESS" || t == "SOLE_TRADER" }

// NormName compares names case-insensitively, ignoring punctuation and
// repeated spaces, and treating LIMITED as LTD.
func NormName(s string) string {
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

// matches reports whether the item's counterparty is one of the accounts and
// how: "account" for a sort code and account number match, "name" for a
// name-only match. Name-only entries never match merchants (card payees).
func matches(it starling.FeedItem, ms []config.AccountMatch) (bool, string) {
	name := NormName(it.CounterPartyName)
	sc, an := digits(it.CounterPartySortCode), digits(it.CounterPartyAccountNumber)
	for _, m := range ms {
		if m.SortCode != "" || m.AccountNumber != "" {
			if sc != "" && an != "" && sc == digits(m.SortCode) && an == digits(m.AccountNumber) {
				return true, "account"
			}
			continue
		}
		if it.CounterPartyType == "MERCHANT" {
			continue
		}
		if n := NormName(m.Name); n != "" && n == name {
			return true, "name"
		}
	}
	return false, ""
}

func matchesHolder(it starling.FeedItem, hs []OtherHolder, pred func(OtherHolder) bool) (bool, string) {
	for _, h := range hs {
		if !pred(h) {
			continue
		}
		if ok, how := matches(it, h.Matches); ok {
			return true, how
		}
		if h.Name != "" && it.CounterPartyType != "MERCHANT" && NormName(h.Name) == NormName(it.CounterPartyName) {
			return true, "name"
		}
	}
	return false, ""
}

func byName(how string) string {
	if how == "name" {
		return " (matched by name only)"
	}
	return ""
}

func ownerPayKind(it starling.FeedItem) string {
	if k, ok := ownerPayCategories[it.SpendingCategory]; ok {
		return k
	}
	// Whole words only, so "individual" is not a dividend and "withdrawing" not drawings.
	words := strings.FieldsFunc(strings.ToLower(it.Reference), func(r rune) bool { return !unicode.IsLetter(r) })
	has := func(match func(string) bool) bool {
		for _, w := range words {
			if match(w) {
				return true
			}
		}
		return false
	}
	switch {
	case has(func(w string) bool {
		return w == "salary" || w == "salaries" || w == "wage" || w == "wages" || w == "payroll"
	}):
		return "salary"
	case has(func(w string) bool {
		return w == "div" || w == "divs" || w == "divi" || strings.HasPrefix(w, "dividend")
	}):
		return "dividend"
	case has(func(w string) bool { return w == "drawing" || w == "drawings" }):
		return "drawings"
	}
	return "" // no signal: unlabelled, not drawings
}

// Account is the Starling account a fetched feed belongs to.
type Account struct{ UID, Name string }

// Classify classifies the items of one feed (an account's main feed or one of
// its spaces' feeds) that belong to acct. Round-ups need no special case: they
// are INTERNAL_TRANSFER items to a CATEGORY.
func Classify(items []starling.FeedItem, acct Account, r Rules) []Txn {
	out := make([]Txn, 0, len(items))
	for _, it := range items {
		t := Txn{FeedItem: it, Account: acct.UID, AccountName: acct.Name, Pending: it.Status == "PENDING", Local: it.TransactionTime.In(london), Space: r.Spaces[it.CategoryUID]}
		t.Class, t.Reason, t.OwnerPayKind = classify(it, r)
		out = append(out, t)
	}
	return out
}

func classify(it starling.FeedItem, r Rules) (Class, string, string) {
	// 1. Status and reversals. A REFUNDED purchase was real spending; its
	// money-back item is the refund that nets against it.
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
	case it.CounterPartyUID != "" && r.OwnAccountUIDs[it.CounterPartyUID]:
		return Internal, "transfer to your Starling account", ""
	}
	// 3. Owner pay. On a business holder STARLING_COMPANY_ACCOUNTS are the
	// company's own accounts elsewhere (internal) and STARLING_OWN_ACCOUNTS the
	// owner's personal accounts (owner pay); on a personal holder it is the other
	// way round.
	holderBusiness := isBusiness(r.HolderType)
	if holderBusiness {
		if ok, how := matches(it, r.CompanyAccounts); ok {
			return Internal, "listed in STARLING_COMPANY_ACCOUNTS (the company's own account elsewhere)" + byName(how), ""
		}
	}
	var why string
	if ok, how := matches(it, r.CompanyAccounts); ok && !holderBusiness {
		why = "listed in STARLING_COMPANY_ACCOUNTS" + byName(how)
	} else if ok, how := matchesHolder(it, r.OtherHolders, func(h OtherHolder) bool { return isBusiness(h.Type) }); ok && !holderBusiness {
		why = "company account of another holder" + byName(how)
	} else if ok, how := matches(it, r.OwnAccounts); ok && holderBusiness {
		why = "listed in STARLING_OWN_ACCOUNTS (owner)" + byName(how)
	} else if ok, how := matchesHolder(it, r.OtherHolders, func(h OtherHolder) bool { return !isBusiness(h.Type) }); ok && holderBusiness {
		why = "personal account of another holder" + byName(how)
	} else if _, ok := ownerPayCategories[it.SpendingCategory]; ok {
		why = "spending category " + it.SpendingCategory
	}
	if why != "" {
		return OwnerPay, why, ownerPayKind(it)
	}
	// 4. Own accounts elsewhere.
	if ok, how := matches(it, r.OwnAccounts); ok {
		return Internal, "listed in STARLING_OWN_ACCOUNTS" + byName(how), ""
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

var (
	decoratedPrefixRe = regexp.MustCompile(`(?i)^(SQ|PAYPAL|TST|SP|IZ|SUMUP)\s*\*\s*`)
	starSuffixRe      = regexp.MustCompile(`\s*\*\s*\S+$`)
)

// referenceLike says whether a trailing token is a processor reference or
// store number rather than part of a name: letters mixed with digits, or four
// or more digits. Short numbers ("Studio 54", "Channel 4", "24/7") are kept.
func referenceLike(tok string) bool {
	letters, digits := 0, 0
	for _, r := range tok {
		switch {
		case unicode.IsLetter(r):
			letters++
		case unicode.IsDigit(r):
			digits++
		}
	}
	return (letters > 0 && digits > 0) || digits >= 4
}

// MerchantKey reduces a counterparty name to the form used to group one
// merchant's transactions: NormName without a decorated processor prefix
// ("SQ *", "PAYPAL *") and without a trailing reference ("*1A2B3", "0421").
func MerchantKey(s string) string {
	s = strings.TrimSpace(s)
	s = decoratedPrefixRe.ReplaceAllString(s, "")
	s = starSuffixRe.ReplaceAllString(s, "")
	f := strings.Fields(s)
	if n := len(f); n > 1 && referenceLike(f[n-1]) {
		f = f[:n-1]
	}
	return NormName(strings.Join(f, " "))
}
