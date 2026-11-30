package tools

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mattoddie/starling-mcp/internal/analysis"
	"github.com/mattoddie/starling-mcp/internal/ledger"
)

const (
	defaultTxnLimit = 100
	maxTxnLimit     = 1000
	maxExportBytes  = 1 << 20
	defaultPeriod   = "last-30-days"
)

var amountRe = regexp.MustCompile(`^(\d+|\d{1,3}(?:,\d{3})+)(?:\.(\d{1,2}))?$`)

var currencyOfSymbol = map[string]string{"£": "GBP", "€": "EUR"}

var (
	txnClasses  = []string{"spending", "income", "internal", "owner_pay", "refund", "ignored"}
	txnStatuses = []string{"SETTLED", "PENDING", "UPCOMING", "UPCOMING_CANCELLED", "DECLINED", "REVERSED", "ACCOUNT_CHECK", "RETRYING", "REFUNDED"}
)

// parseAmount reads a decimal amount in the account currency ("12.5", "£12.50",
// "1,234.50") into minor units, and the currency its symbol names ("" when it
// has none). Commas are accepted only as thousands separators. Negative amounts
// and anything else are refused: amounts are compared by size, and direction
// has its own filter.
func parseAmount(name, s string) (int64, string, error) {
	t := strings.TrimSpace(s)
	cur := ""
	for sym, c := range currencyOfSymbol {
		if strings.HasPrefix(t, sym) {
			t, cur = strings.TrimSpace(strings.TrimPrefix(t, sym)), c
		}
	}
	m := amountRe.FindStringSubmatch(t)
	if m == nil {
		return 0, "", fmt.Errorf("%s %q is not an amount: use a positive decimal such as 12.5 or £12.50", name, s)
	}
	whole, err := strconv.ParseInt(strings.ReplaceAll(m[1], ",", ""), 10, 64)
	if err != nil || whole > 1<<50 {
		return 0, "", fmt.Errorf("%s %q is too large", name, s)
	}
	frac := m[2] + strings.Repeat("0", 2-len(m[2]))
	f, _ := strconv.ParseInt(frac, 10, 64)
	return whole*100 + f, cur, nil
}

type listTxnsIn struct {
	HolderArgs
	Period       string   `json:"period,omitempty" jsonschema:"Period such as last-30-days (default), this-month, last-month, 2026-03, 2026, tax-year or 2026-01-01..2026-01-31"`
	Direction    string   `json:"direction,omitempty" jsonschema:"IN (money in) or OUT (money out)"`
	Status       string   `json:"status,omitempty" jsonschema:"Feed status such as SETTLED or PENDING"`
	Category     string   `json:"category,omitempty" jsonschema:"Spending category, by label (Eating out) or code (EATING_OUT)"`
	Counterparty string   `json:"counterparty,omitempty" jsonschema:"Text the counterparty name contains, ignoring case"`
	MinAmount    string   `json:"min_amount,omitempty" jsonschema:"Smallest amount, a decimal in the account currency such as 12.5 or £12.50"`
	MaxAmount    string   `json:"max_amount,omitempty" jsonschema:"Largest amount, a decimal in the account currency"`
	Space        string   `json:"space,omitempty" jsonschema:"Name of a spending space the transaction belongs to"`
	HasReceipt   *bool    `json:"has_receipt,omitempty" jsonschema:"Only transactions with (true) or without (false) a receipt"`
	Country      string   `json:"country,omitempty" jsonschema:"Two-letter country code of the transaction"`
	Class        string   `json:"class,omitempty" jsonschema:"How the ledger classes it: spending, income, internal, owner_pay, refund or ignored"`
	Fields       []string `json:"fields,omitempty" jsonschema:"Only these fields of each row, e.g. date, counterparty, amount"`
	Limit        int      `json:"limit,omitempty" jsonschema:"Rows to return (default 100, at most 1000)"`
	Offset       int      `json:"offset,omitempty" jsonschema:"Rows to skip, for paging"`
}

type getTxnIn struct {
	HolderArgs
	CategoryUID string `json:"category_uid" jsonschema:"The category UID the transaction is in (a transaction row's feed category; the account's default category for most)"`
	FeedItemUID string `json:"feed_item_uid" jsonschema:"The transaction's UID, from starling_list_transactions"`
}

type exportIn struct {
	HolderArgs
	Period string `json:"period,omitempty" jsonschema:"Period such as last-30-days (default), last-month, 2026-03 or 2026-01-01..2026-01-31"`
}

var txnFields = []string{"uid", "account", "date", "counterparty", "amount", "direction", "status", "category", "class", "reason", "space", "note", "pending", "hasReceipt", "categoryUid"}

func txnRow(t ledger.Txn) map[string]any {
	return map[string]any{
		"uid": t.UID, "account": t.AccountName, "date": localTime(t.Local), "counterparty": t.CounterPartyName,
		"amount": money(t.Amount), "direction": t.Direction, "status": t.Status,
		"category": analysis.CategoryLabel(t.SpendingCategory), "class": string(t.Class), "reason": t.Reason,
		"space": t.Space, "note": t.UserNote, "pending": t.Pending, "hasReceipt": t.HasReceipt, "categoryUid": t.CategoryUID,
	}
}

// txnFilter holds the parsed filters of starling_list_transactions.
type txnFilter struct {
	in       listTxnsIn
	min, max int64
	hasMin   bool
	hasMax   bool
	cp       string // normalised counterparty filter
}

func newTxnFilter(in listTxnsIn, currencies map[string]bool) (*txnFilter, error) {
	f := &txnFilter{in: in, cp: ledger.NormName(in.Counterparty)}
	amount := func(name, v string) (int64, error) {
		n, cur, err := parseAmount(name, v)
		if err != nil {
			return 0, err
		}
		if cur != "" && (len(currencies) != 1 || !currencies[cur]) {
			return 0, fmt.Errorf("%s %q is in %s but the account currency is %s: give the amount without a symbol or with the right one", name, v, cur, strings.Join(sortedKeys(currencies), ", "))
		}
		return n, nil
	}
	var err error
	if in.MinAmount != "" {
		if f.min, err = amount("min_amount", in.MinAmount); err != nil {
			return nil, err
		}
		f.hasMin = true
	}
	if in.MaxAmount != "" {
		if f.max, err = amount("max_amount", in.MaxAmount); err != nil {
			return nil, err
		}
		f.hasMax = true
	}
	if in.Counterparty != "" && f.cp == "" {
		return nil, errors.New("counterparty needs letters or digits")
	}
	if in.Class != "" && !contains(txnClasses, strings.ToLower(in.Class)) {
		return nil, fmt.Errorf("class %q is not one of %s", in.Class, strings.Join(txnClasses, ", "))
	}
	if in.Status != "" && !contains(txnStatuses, strings.ToUpper(in.Status)) {
		return nil, fmt.Errorf("status %q is not one of %s", in.Status, strings.Join(txnStatuses, ", "))
	}
	if f.hasMin && f.hasMax && f.min > f.max {
		return nil, errors.New("min_amount is larger than max_amount")
	}
	if d := strings.ToUpper(in.Direction); d != "" && d != "IN" && d != "OUT" {
		return nil, fmt.Errorf("direction %q is not IN or OUT", in.Direction)
	}
	return f, nil
}

func (f *txnFilter) match(t ledger.Txn) bool {
	in := f.in
	abs := t.Amount.MinorUnits
	if abs < 0 {
		abs = -abs
	}
	// Ignored rows (declined, upcoming, reversed...) are left out unless asked for.
	if t.Class == ledger.Ignored && !strings.EqualFold(in.Class, "ignored") && in.Status == "" {
		return false
	}
	switch {
	case in.Direction != "" && !strings.EqualFold(t.Direction, in.Direction),
		in.Status != "" && !strings.EqualFold(t.Status, in.Status),
		in.Category != "" && !strings.EqualFold(analysis.CategoryLabel(t.SpendingCategory), in.Category) && !strings.EqualFold(t.SpendingCategory, in.Category),
		f.cp != "" && !strings.Contains(ledger.NormName(t.CounterPartyName), f.cp),
		f.hasMin && abs < f.min,
		f.hasMax && abs > f.max,
		in.Space != "" && !strings.EqualFold(t.Space, in.Space),
		in.HasReceipt != nil && t.HasReceipt != *in.HasReceipt,
		in.Country != "" && !strings.EqualFold(t.Country, in.Country),
		in.Class != "" && !strings.EqualFold(string(t.Class), in.Class):
		return false
	}
	return true
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func selectFields(row map[string]any, fields []string) map[string]any {
	out := make(map[string]any, len(fields))
	for _, f := range fields {
		out[f] = row[f]
	}
	return out
}

func (c *Context) period(s string) (analysis.Period, error) {
	if s == "" {
		s = defaultPeriod
	}
	return analysis.ParsePeriod(s, time.Now(), c.Holders.cfg.YearEnd)
}

func registerTransactions(c *Context) {
	add(c, Def{Toolset: "transactions", Name: "starling_list_transactions", Title: "Starling transactions", Idempotent: true, Gate: Read,
		Description: "Lists transactions of a holder's accounts (main account and spending spaces) for a period, newest first, with filters. Each row has its class (spending, income, internal, owner_pay, refund or ignored) and the reason for it, which explain what totals count. Rows classed ignored (declined, upcoming, reversed and the like) are left out unless class is ignored or a status is given. Output is {total, returned, items}; page with limit and offset. Amounts are in the account currency; amount filters compare size, not sign."},
		func(ctx context.Context, in listTxnsIn) (any, error) {
			for _, name := range in.Fields {
				if !contains(txnFields, name) {
					return nil, fmt.Errorf("unknown field %q: fields are %s", name, strings.Join(txnFields, ", "))
				}
			}
			if in.Limit < 0 || in.Offset < 0 {
				return nil, errors.New("limit and offset must not be negative")
			}
			limit := in.Limit
			switch {
			case limit == 0:
				limit = defaultTxnLimit
			case limit > maxTxnLimit:
				limit = maxTxnLimit
			}
			p, err := c.period(in.Period)
			if err != nil {
				return nil, err
			}
			h, err := c.Holders.Get(in.Holder)
			if err != nil {
				return nil, err
			}
			accts, err := h.Select(ctx, in.Account)
			if err != nil {
				return nil, err
			}
			currencies := map[string]bool{}
			for _, a := range accts {
				currencies[a.Currency] = true
			}
			f, err := newTxnFilter(in, currencies)
			if err != nil {
				return nil, err
			}
			txns, warnings, err := h.Txns(ctx, in.Account, p.From, p.To)
			if err != nil {
				return nil, err
			}
			var rows []ledger.Txn
			for _, t := range txns {
				if f.match(t) {
					rows = append(rows, t)
				}
			}
			sort.SliceStable(rows, func(i, j int) bool { return rows[i].TransactionTime.After(rows[j].TransactionTime) })
			total := len(rows)
			if in.Offset >= len(rows) {
				rows = nil
			} else {
				rows = rows[in.Offset:]
			}
			if len(rows) > limit {
				rows = rows[:limit]
			}
			items := make([]map[string]any, 0, len(rows))
			for _, t := range rows {
				r := txnRow(t)
				if len(in.Fields) > 0 {
					r = selectFields(r, in.Fields)
				}
				items = append(items, r)
			}
			out := map[string]any{"holder": h.Name, "period": p.Label, "total": total, "returned": len(items), "items": items}
			if len(warnings) > 0 {
				out["warnings"] = warnings
			}
			return out, nil
		})

	add(c, Def{Toolset: "transactions", Name: "starling_get_transaction", Title: "Starling transaction", Idempotent: true, Gate: Read,
		Description: "One transaction in full: its fields and classification, plus card payment (Mastercard) details and attachments where the token's scopes allow, otherwise a note saying what is missing. Receipts are not fetched; has_receipt says whether one exists."},
		func(ctx context.Context, in getTxnIn) (any, error) {
			if in.Account == "" || in.CategoryUID == "" || in.FeedItemUID == "" {
				return nil, errors.New("account, category_uid and feed_item_uid are required")
			}
			h, err := c.Holders.Get(in.Holder)
			if err != nil {
				return nil, err
			}
			accts, err := h.Select(ctx, in.Account)
			if err != nil {
				return nil, err
			}
			a := accts[0]
			cl := h.Client()
			item, err := cl.FeedItem(ctx, a.UID, in.CategoryUID, in.FeedItemUID)
			if err != nil {
				return nil, err
			}
			out := map[string]any{"holder": h.Name, "account": a.Name}
			var notes []string
			row := map[string]any{"uid": item.UID, "account": a.Name, "date": localTime(item.TransactionTime),
				"counterparty": item.CounterPartyName, "amount": money(item.Amount), "direction": item.Direction, "status": item.Status,
				"category": analysis.CategoryLabel(item.SpendingCategory), "note": item.UserNote, "hasReceipt": item.HasReceipt}
			if item.SourceAmount.Currency != "" && item.SourceAmount != item.Amount {
				row["sourceAmount"] = money(item.SourceAmount)
			}
			for k, v := range map[string]string{"source": item.Source, "sourceSubType": item.SourceSubType, "reference": item.Reference,
				"country": item.Country, "counterpartyType": item.CounterPartyType} {
				if v != "" {
					row[k] = v
				}
			}
			if item.TotalFees.MinorUnits != 0 {
				row["fees"] = money(item.TotalFees)
			}
			if !item.SettlementTime.IsZero() {
				row["settled"] = localTime(item.SettlementTime)
			}
			// Classification comes from the ledger over the days around the item.
			t0 := item.TransactionTime
			if txns, warnings, err := h.Txns(ctx, a.UID, t0.AddDate(0, 0, -1), t0.AddDate(0, 0, 2)); err == nil {
				for _, t := range txns {
					if t.UID == item.UID {
						row["class"], row["reason"] = string(t.Class), t.Reason
						if t.Space != "" {
							row["space"] = t.Space
						}
					}
				}
				notes = append(notes, warnings...)
			} else {
				notes = append(notes, "classification unavailable: "+h.all.Redact(err.Error()))
			}
			out["transaction"] = row
			if strings.EqualFold(item.Source, "MASTER_CARD") {
				if mc, err := cl.MastercardDetails(ctx, a.UID, in.CategoryUID, in.FeedItemUID); err != nil {
					notes = append(notes, "card payment details not available (the token may lack the transaction:read scope): "+h.all.Redact(err.Error()))
				} else {
					out["mastercard"] = mc
				}
			}
			if item.HasAttachment {
				if at, err := cl.Attachments(ctx, a.UID, in.CategoryUID, in.FeedItemUID); err != nil {
					notes = append(notes, "attachments not available (the token may lack the attachment scope): "+h.all.Redact(err.Error()))
				} else {
					out["attachments"] = at
				}
			}
			if item.HasReceipt {
				notes = append(notes, "this transaction has a receipt; starling-mcp does not fetch receipts")
			}
			if len(notes) > 0 {
				out["notes"] = notes
			}
			return out, nil
		})

	add(c, Def{Toolset: "transactions", Name: "starling_export_transactions", Title: "Starling statement export", Idempotent: true, Gate: Read,
		Description: "Exports one account's statement for a period as CSV text, as Starling produces it. Output over 1 MiB is cut at a line boundary with a note."},
		func(ctx context.Context, in exportIn) (any, error) {
			p, err := c.period(in.Period)
			if err != nil {
				return nil, err
			}
			if p.To.After(p.From.AddDate(maxWindowYears, 0, 0)) {
				return nil, errors.New("the period is too long: ask for at most 6 years at a time")
			}
			h, err := c.Holders.Get(in.Holder)
			if err != nil {
				return nil, err
			}
			accts, err := h.Select(ctx, in.Account)
			if err != nil {
				return nil, err
			}
			if len(accts) != 1 {
				return nil, errors.New("an export covers one account: name it with account")
			}
			csv, err := h.Client().FeedExport(ctx, accts[0].UID, p.From, p.To.AddDate(0, 0, -1))
			if err != nil {
				return nil, err
			}
			out := map[string]any{"holder": h.Name, "account": accts[0].Name, "period": p.Label}
			csv = h.all.Redact(csv)
			if len(csv) > maxExportBytes {
				cut := csv[:maxExportBytes]
				if i := strings.LastIndexByte(cut, '\n'); i > 0 {
					cut = cut[:i+1]
				}
				out["note"] = fmt.Sprintf("truncated: the statement is %d bytes and only the first %d are shown; ask for a shorter period", len(csv), len(cut))
				csv = cut
			}
			out["csv"] = csv
			return out, nil
		})
}
