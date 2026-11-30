package tools

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mattoddie/starling-mcp/internal/analysis"
	"github.com/mattoddie/starling-mcp/internal/ledger"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

const (
	defaultHistoryDays = 548 // 18 months
	maxHistoryDays     = 6 * 365
	unusualHistoryDays = 365
	ownerPayHistory    = 12 // months of history before the period, for the kind inference
	defaultFindLimit   = 10
	maxFindLimit       = 50
	suspectHint        = "add it to STARLING_OWN_ACCOUNTS or STARLING_COMPANY_ACCOUNTS"
	dateLayout         = "2006-01-02"
)

var (
	summaryGroups = []string{"category", "merchant", "month", "week", "weekday", "country", "space"}
	nDaysRe       = regexp.MustCompile(`^(\d{1,4})-days?$`)
)

type summaryIn struct {
	HolderArgs
	Period          string `json:"period,omitempty" jsonschema:"Period such as last-month (default), this-month, last-30-days, 2026-03, 2026, tax-year or 2026-01-01..2026-01-31"`
	GroupBy         string `json:"group_by,omitempty" jsonschema:"How to break the totals down (default category)"`
	Compare         string `json:"compare,omitempty" jsonschema:"Compare with the previous period (previous) or the same period a year earlier (last-year)"`
	IncludeInternal bool   `json:"include_internal,omitempty" jsonschema:"Count moves between your own accounts and spaces as money in and out (default false: they are reported apart)"`
	Direction       string `json:"direction,omitempty" jsonschema:"out (spending, default), in (income) or both (signed)"`
	Top             int    `json:"top,omitempty" jsonschema:"Groups to show before the rest are lumped into Everything else (default 15, at most 100)"`
}

type recurringIn struct {
	HolderArgs
	Direction   string `json:"direction,omitempty" jsonschema:"out (payments, default) or in (regular money in)"`
	Status      string `json:"status,omitempty" jsonschema:"Only streams that are active, new or stopped (default: all)"`
	HistoryDays int    `json:"history_days,omitempty" jsonschema:"Days of history to look at (default 548, at most 2190)"`
}

type upcomingIn struct {
	HolderArgs
	Until string `json:"until,omitempty" jsonschema:"How far to look: payday (default, up to your next income), a date such as 2026-12-31, or N-days such as 14-days"`
}

type incomeIn struct {
	HolderArgs
	HistoryDays int `json:"history_days,omitempty" jsonschema:"Days of history to look at (default 548, at most 2190)"`
}

type ownerPayIn struct {
	HolderArgs
	Period string `json:"period,omitempty" jsonschema:"Period such as tax-year (default), last-tax-year, 2025-26, 2026 or accounting-year"`
}

type balanceIn struct {
	HolderArgs
	Period string `json:"period,omitempty" jsonschema:"Period such as last-90-days (default), last-30-days, this-year or 2026-01-01..2026-03-31"`
}

type unusualIn struct {
	HolderArgs
	Period string `json:"period,omitempty" jsonschema:"Period to check, such as last-30-days (default), last-month or 2026-03"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Findings to return, most serious first (default 10, at most 50)"`
}

func ukDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(london).Format(dateLayout)
}

// ukToday is midnight at the start of today, UK time.
func ukToday(now time.Time) time.Time {
	n := now.In(london)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, london)
}

func moneyPtr(m *starling.Money) any {
	if m == nil {
		return nil
	}
	return money(*m)
}

func localOf(t ledger.Txn) time.Time {
	if t.Local.IsZero() {
		return t.TransactionTime.In(london)
	}
	return t.Local
}

// monthsText says how long a history is: "18 months" or "30 days".
func monthsText(days int) string {
	if days < 60 {
		return fmt.Sprintf("%d days", days)
	}
	return fmt.Sprintf("%d months", int(math.Round(float64(days)/30.4)))
}

func historyDays(n int) (int, error) {
	switch {
	case n < 0:
		return 0, errors.New("history_days must not be negative")
	case n == 0:
		return defaultHistoryDays, nil
	case n > maxHistoryDays:
		return 0, fmt.Errorf("history_days is too long: ask for at most %d", maxHistoryDays)
	}
	return n, nil
}

// padFrom is where to start fetching for a period [from, to) that needs some
// history before it (padded, at or before from): as far back as padded, but
// not so far that the whole window exceeds the 6-year limit. A period that is
// itself too long is left for Txns to refuse.
func padFrom(padded, from, to time.Time) time.Time {
	limit := to.AddDate(-maxWindowYears, 0, 0)
	switch {
	case !padded.Before(limit):
		return padded
	case from.Before(limit):
		return from
	}
	return limit
}

// periodDates shows a half-open period as its first and last day.
func periodDates(p analysis.Period) map[string]any {
	return map[string]any{"label": p.Label, "from": ukDate(p.From), "to": ukDate(p.To.AddDate(0, 0, -1))}
}

// insight is what every insights tool starts from: the holder, the account
// currency's balance is fetched by the tools that need it.
type insight struct {
	c        *Context
	h        *Holder
	warnings []string
	txns     []ledger.Txn // what suspected own accounts are looked for in
	own      bool         // the tool reports suspected own accounts itself
}

func (c *Context) insight(in HolderArgs) (*insight, error) {
	h, err := c.Holders.Get(in.Holder)
	if err != nil {
		return nil, err
	}
	return &insight{c: c, h: h}, nil
}

// txnsIn loads the classified transactions in [from, to) and keeps the warnings and the rows for the suspect check.
func (i *insight) txnsIn(ctx context.Context, account string, from, to time.Time) ([]ledger.Txn, error) {
	txns, w, err := i.h.Txns(ctx, account, from, to)
	if err != nil {
		return nil, err
	}
	i.addWarnings(w...)
	i.txns = append(i.txns, txns...)
	return txns, nil
}

func (i *insight) addWarnings(w ...string) {
	for _, s := range w {
		if !contains(i.warnings, s) {
			i.warnings = append(i.warnings, s)
		}
	}
}

func suspectRows(sus []ledger.Suspect) []map[string]any {
	out := make([]map[string]any, 0, len(sus))
	for _, s := range sus {
		out = append(out, map[string]any{"counterparty": s.Counterparty, "payments": s.Count, "total": money(s.Total), "exampleTransaction": s.Example})
	}
	return out
}

// result adds the holder, the warnings and the suspected own accounts to a tool's output.
func (i *insight) result(ctx context.Context, out map[string]any) map[string]any {
	out["holder"] = i.h.Name
	if len(i.warnings) > 0 {
		out["warnings"] = i.warnings
	}
	if !i.own && len(i.txns) > 0 {
		if _, name, err := i.h.Details(ctx); err == nil {
			if sus := ledger.SuspectOwn(i.txns, name); len(sus) > 0 {
				out["suspected_own_accounts"] = suspectRows(sus)
				out["suspected_own_accounts_hint"] = suspectHint
			}
		}
	}
	return out
}

func summaryNote(p analysis.Period, s analysis.Summary, dir string, any bool) string {
	if !any {
		return fmt.Sprintf("No transactions in %s: the account has no activity in that period.", p.Label)
	}
	for _, cs := range s.Currencies {
		if len(cs.Groups) > 0 {
			return ""
		}
	}
	what := map[string]string{"out": "spending", "in": "income", "both": "spending or income"}[dir]
	return fmt.Sprintf("No %s counted in %s: everything in it was left out or is of another kind (see excluded and the totals).", what, p.Label)
}

func (c *Context) spendingSummary(ctx context.Context, in summaryIn) (any, error) {
	group := strings.ToLower(in.GroupBy)
	if group == "" {
		group = "category"
	}
	if !contains(summaryGroups, group) {
		return nil, fmt.Errorf("group_by %q is not one of %s", in.GroupBy, strings.Join(summaryGroups, ", "))
	}
	compare := strings.ToLower(in.Compare)
	if compare == "none" {
		compare = ""
	}
	if compare != "" && compare != "previous" && compare != "last-year" {
		return nil, fmt.Errorf("compare %q is not previous or last-year", in.Compare)
	}
	dir := strings.ToLower(in.Direction)
	if dir == "" {
		dir = "out"
	}
	if dir != "out" && dir != "in" && dir != "both" {
		return nil, fmt.Errorf("direction %q is not out, in or both", in.Direction)
	}
	if in.Top < 0 || in.Top > 100 {
		return nil, errors.New("top must be between 1 and 100")
	}
	ps := in.Period
	if ps == "" {
		ps = "last-month"
	}
	p, err := c.period(ps)
	if err != nil {
		return nil, err
	}
	ins, err := c.insight(in.HolderArgs)
	if err != nil {
		return nil, err
	}
	txns, err := ins.txnsIn(ctx, in.Account, p.From, p.To)
	if err != nil {
		return nil, err
	}
	var prev []ledger.Txn
	var cmp analysis.Period
	switch compare {
	case "previous":
		cmp = analysis.Previous(p)
	case "last-year":
		cmp = analysis.SameLastYear(p)
	}
	if compare != "" {
		if prev, err = ins.txnsIn(ctx, in.Account, cmp.From, cmp.To); err != nil {
			return nil, err
		}
		ins.txns = txns // suspected own accounts are about this period, not the one compared with
	}
	s := analysis.Summarise(txns, prev, analysis.SummaryOptions{Period: p, GroupBy: group, Compare: compare,
		IncludeInternal: in.IncludeInternal, Direction: dir, Top: in.Top})

	cur := make([]map[string]any, 0, len(s.Currencies))
	for _, cs := range s.Currencies {
		groups := make([]map[string]any, 0, len(cs.Groups))
		for _, g := range cs.Groups {
			row := map[string]any{"key": g.Key, "label": g.Label, "total": money(g.Total), "count": g.Count}
			if g.Previous != nil {
				row["previous"] = money(*g.Previous)
			}
			if g.ChangePct != nil {
				row["changePercent"] = *g.ChangePct
			}
			groups = append(groups, row)
		}
		row := map[string]any{"currency": cs.Currency, "spending": money(cs.Out), "income": money(cs.In), "refunds": money(cs.Refunds),
			"net": money(cs.Net), "groups": groups}
		if cs.OwnerPayOut.MinorUnits != 0 {
			row["ownerPayOut"] = money(cs.OwnerPayOut)
		}
		if cs.OwnerPayIn.MinorUnits != 0 {
			row["ownerPayIn"] = money(cs.OwnerPayIn)
		}
		if cs.Internal.MinorUnits != 0 {
			row["internalMoves"] = money(cs.Internal)
		}
		cur = append(cur, row)
	}
	excluded := make([]map[string]any, 0, len(s.Excluded))
	for _, e := range s.Excluded {
		excluded = append(excluded, map[string]any{"what": e.What, "count": e.Count, "total": money(e.Total)})
	}
	out := map[string]any{"period": periodDates(p), "groupBy": group, "direction": dir, "currencies": cur, "excluded": excluded}
	if s.Compared != nil {
		out["comparedWith"] = periodDates(*s.Compared)
	}
	if s.Pending > 0 {
		out["pendingIncluded"] = s.Pending
	}
	if note := summaryNote(p, s, dir, len(txns) > 0); note != "" {
		out["note"] = note
	}
	return ins.result(ctx, out), nil
}

func streamRow(r analysis.Recurring) map[string]any {
	row := map[string]any{"counterparty": r.Counterparty, "interval": r.Interval, "typical": money(r.Typical), "last": money(r.Last),
		"lastDate": ukDate(r.LastDate), "yearlyCost": money(r.YearlyCost), "payments": r.Count, "kind": r.Kind, "class": string(r.Class),
		"status": r.Status, "confidence": r.Confidence, "evidence": r.Evidence}
	if !r.NextExpected.IsZero() && r.Status != "stopped" {
		row["nextExpected"] = ukDate(r.NextExpected)
	}
	if r.Category != "" {
		row["category"] = analysis.CategoryLabel(r.Category)
	}
	if len(r.PriceChanges) > 0 {
		pc := make([]map[string]any, 0, len(r.PriceChanges))
		for _, c := range r.PriceChanges {
			pc = append(pc, map[string]any{"date": ukDate(c.Date), "from": money(c.From), "to": money(c.To), "changePercent": c.ChangePct})
		}
		row["priceChanges"] = pc
	}
	return row
}

func (c *Context) findRecurring(ctx context.Context, in recurringIn) (any, error) {
	dir := strings.ToLower(in.Direction)
	if dir == "" {
		dir = "out"
	}
	if dir != "out" && dir != "in" {
		return nil, fmt.Errorf("direction %q is not out or in", in.Direction)
	}
	status := strings.ToLower(in.Status)
	if status != "" && status != "active" && status != "new" && status != "stopped" {
		return nil, fmt.Errorf("status %q is not active, new or stopped", in.Status)
	}
	days, err := historyDays(in.HistoryDays)
	if err != nil {
		return nil, err
	}
	ins, err := c.insight(in.HolderArgs)
	if err != nil {
		return nil, err
	}
	now := c.Holders.Now()
	txns, err := ins.txnsIn(ctx, in.Account, ukToday(now).AddDate(0, 0, -days), ukToday(now).AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	all := analysis.FindRecurring(txns, now, dir)
	rows := make([]map[string]any, 0, len(all))
	// Moves to your own accounts and owner pay are not costs: they are totalled apart.
	yearly, internal, owner := []starling.Money{}, []starling.Money{}, []starling.Money{}
	nInternal, nOwner := 0, 0
	hidden := 0
	for _, r := range all {
		if status != "" && r.Status != status {
			hidden++
			continue
		}
		rows = append(rows, streamRow(r))
		if r.Status == "stopped" {
			continue
		}
		switch r.Class {
		case ledger.Internal:
			internal = append(internal, r.YearlyCost)
			nInternal++
		case ledger.OwnerPay:
			owner = append(owner, r.YearlyCost)
			nOwner++
		default:
			yearly = append(yearly, r.YearlyCost)
		}
	}
	out := map[string]any{"direction": dir, "historyDays": days, "streams": rows, "yearlyTotalActive": totalsByCurrency(yearly)}
	excluded := []map[string]any{}
	if nInternal > 0 {
		out["yearlyInternalActive"] = totalsByCurrency(internal)
		excluded = append(excluded, map[string]any{"what": "Active streams moving money between your own accounts (class internal), not in yearlyTotalActive: see yearlyInternalActive", "count": nInternal})
	}
	if nOwner > 0 {
		out["yearlyOwnerPayActive"] = totalsByCurrency(owner)
		excluded = append(excluded, map[string]any{"what": "Active owner pay streams (salary, dividends or drawings; class owner_pay), not in yearlyTotalActive: see yearlyOwnerPayActive", "count": nOwner})
	}
	if hidden > 0 {
		excluded = append(excluded, map[string]any{"what": fmt.Sprintf("Streams whose status is not %s", status), "count": hidden})
	}
	if len(excluded) > 0 {
		out["excluded"] = excluded
	}
	switch {
	case len(all) == 0:
		out["note"] = fmt.Sprintf("No recurring payments found in %s of history. Recurring payments need at least 3 occurrences (2 for quarterly or annual).", monthsText(days))
	case len(rows) == 0:
		out["note"] = fmt.Sprintf("%d recurring streams were found but none is %s.", len(all), status)
	}
	return ins.result(ctx, out), nil
}

// until works out the end (inclusive) of the upcoming window.
func untilDate(arg string, today time.Time, next *time.Time) (to time.Time, note string, err error) {
	arg = strings.ToLower(strings.TrimSpace(arg))
	switch {
	case arg == "" || arg == "payday":
		if next != nil {
			return *next, "", nil
		}
		return today.AddDate(0, 0, 31), "no regular income was found, so this looks 31 days ahead instead of to payday", nil
	case nDaysRe.MatchString(arg):
		n, _ := strconv.Atoi(nDaysRe.FindStringSubmatch(arg)[1])
		if n < 1 || n > 366 {
			return time.Time{}, "", errors.New("until: N-days must be between 1 and 366")
		}
		return today.AddDate(0, 0, n), "", nil
	}
	d, perr := time.ParseInLocation(dateLayout, arg, london)
	if perr != nil {
		return time.Time{}, "", fmt.Errorf("until %q is not payday, a date such as 2026-12-31, or N-days such as 14-days", arg)
	}
	if d.Before(today) {
		return time.Time{}, "", errors.New("until is in the past")
	}
	if d.After(today.AddDate(0, 0, 366)) {
		return time.Time{}, "", errors.New("until is too far ahead: at most 366 days")
	}
	return d, "", nil
}

// ukMidnight is the UK day of t at midnight.
func ukMidnight(t time.Time) time.Time { return ukToday(t) }

// knownPayments gathers what Starling itself says is coming out of the account's main
// balance: standing orders (named from the payees list) and their upcoming dates, and direct
// debit mandates, both of the main category; spending spaces' own bills are not forecast.
func (i *insight) knownPayments(ctx context.Context, a starling.Account, payees []starling.Payee, scheduled []starling.ScheduledPayment) analysis.KnownPayments {
	cl := i.h.Client()
	known := analysis.KnownPayments{Upcoming: map[string][]time.Time{}, Scheduled: scheduled}
	names := payeeNames(payees)
	if sos, err := cl.StandingOrders(ctx, a.UID, a.DefaultCategory); err != nil {
		i.addWarnings("standing orders could not be read: " + i.h.all.Redact(err.Error()))
	} else {
		for _, so := range sos {
			if so.PayeeName == "" {
				so.PayeeName = names[so.PayeeUID]
			}
			known.StandingOrders = append(known.StandingOrders, so)
			if dates, err := cl.StandingOrderUpcoming(ctx, a.UID, so.CategoryUID, so.UID, 100); err == nil {
				known.Upcoming[so.UID] = dates
			} else {
				i.addWarnings("a standing order's upcoming dates could not be read, so they are projected from its next date: " + i.h.all.Redact(err.Error()))
			}
		}
	}
	if ms, err := cl.Mandates(ctx, a.UID); err != nil {
		i.addWarnings("direct debit mandates could not be read: " + i.h.all.Redact(err.Error()))
	} else {
		for _, m := range ms {
			if m.CategoryUID == "" || m.CategoryUID == a.DefaultCategory {
				known.Mandates = append(known.Mandates, m)
			}
		}
	}
	return known
}

// payeeNames maps payee UIDs to their names, to name standing orders, which carry only the UID.
func payeeNames(payees []starling.Payee) map[string]string {
	names := map[string]string{}
	for _, p := range payees {
		names[p.UID] = p.Name
	}
	return names
}

// scheduledPayments lists the scheduled payments of every saved payee, once.
func (i *insight) scheduledPayments(ctx context.Context, payees []starling.Payee) []starling.ScheduledPayment {
	type key struct {
		payee, ref, date string
		amount           starling.Money
	}
	seen := map[key]bool{}
	var out []starling.ScheduledPayment
	for _, p := range payees {
		for _, pa := range p.Accounts {
			sps, err := i.h.Client().ScheduledPayments(ctx, p.UID, pa.UID)
			if err != nil {
				i.addWarnings("scheduled payments could not be read for every payee: " + i.h.all.Redact(err.Error()))
				continue
			}
			for _, sp := range sps {
				k := key{sp.PayeeUID, sp.Reference, ukDate(sp.NextDate), sp.Amount}
				if seen[k] {
					continue
				}
				seen[k] = true
				if sp.PayeeName == "" {
					sp.PayeeName = p.Name
				}
				out = append(out, sp)
			}
		}
	}
	return out
}

// scheduledFor picks the scheduled payments paid from account a: those whose source category is
// its main one or, when the API gives none, whose currency is the account's (the first account of
// that currency among accts). Payments from a spending space are not forecast.
func scheduledFor(all []starling.ScheduledPayment, a starling.Account, accts []starling.Account) []starling.ScheduledPayment {
	first := true
	for _, o := range accts {
		if o.Currency == a.Currency {
			first = o.UID == a.UID
			break
		}
	}
	var out []starling.ScheduledPayment
	for _, sp := range all {
		switch {
		case sp.CategoryUID != "":
			if sp.CategoryUID == a.DefaultCategory {
				out = append(out, sp)
			}
		case sp.Amount.Currency == a.Currency && first:
			out = append(out, sp)
		}
	}
	return out
}

func mainFeed(txns []ledger.Txn) []ledger.Txn {
	out := make([]ledger.Txn, 0, len(txns))
	for _, t := range txns {
		if t.Space == "" {
			out = append(out, t)
		}
	}
	return out
}

func (c *Context) upcomingPayments(ctx context.Context, in upcomingIn) (any, error) {
	ins, err := c.insight(in.HolderArgs)
	if err != nil {
		return nil, err
	}
	accts, err := ins.h.Select(ctx, in.Account)
	if err != nil {
		return nil, err
	}
	now := c.Holders.Now()
	today := ukToday(now)
	type acct struct {
		a         starling.Account
		rec       []analysis.Recurring
		inc       []analysis.IncomeStream
		bal       starling.Balance
		scheduled []starling.ScheduledPayment
	}
	var all []analysis.IncomeStream
	list := make([]acct, 0, len(accts))
	for _, a := range accts {
		bal, err := ins.h.Client().Balance(ctx, a.UID)
		if err != nil {
			return nil, err
		}
		txns, err := ins.txnsIn(ctx, a.UID, today.AddDate(0, 0, -defaultHistoryDays), today.AddDate(0, 0, 1))
		if err != nil {
			return nil, err
		}
		main := mainFeed(txns) // spending spaces' own payments are not paid from the main balance
		x := acct{a: a, bal: bal, rec: analysis.FindRecurring(main, now, "out"), inc: analysis.FindIncome(main, now)}
		all = append(all, x.inc...)
		list = append(list, x)
	}
	// One payday for the holder, from the income on every main feed.
	var next *time.Time
	if p := analysis.NextPayday(all, today); p != nil {
		d := ukMidnight(p.NextExpected)
		next = &d
	}
	to, fallback, err := untilDate(in.Until, today, next)
	if err != nil {
		return nil, err
	}
	payees, perr := ins.h.Client().Payees(ctx)
	var scheduled []starling.ScheduledPayment
	if perr != nil {
		ins.addWarnings("saved payees could not be read, so scheduled payments and standing order payee names are missing: " + ins.h.all.Redact(perr.Error()))
	} else {
		scheduled = ins.scheduledPayments(ctx, payees)
	}
	var views []map[string]any
	empty := true
	for _, x := range list {
		a := x.a
		known := ins.knownPayments(ctx, a, payees, scheduledFor(scheduled, a, accts))
		res := analysis.UpcomingPayments(known, x.rec, x.inc, x.bal.Effective, today, to) // as the app shows it: cleared less pending card payments
		items := make([]map[string]any, 0, len(res.Items))
		for _, it := range res.Items {
			row := map[string]any{"date": ukDate(it.Date), "counterparty": it.Counterparty, "amount": money(it.Amount), "kind": it.Kind, "basis": it.Basis}
			if it.Estimate {
				row["estimate"] = true
			}
			items = append(items, row)
		}
		v := map[string]any{"account": a.Name, "from": ukDate(res.From), "to": ukDate(res.To), "balanceNow": money(res.BalanceNow),
			"totalOut": money(res.Total), "balanceAfter": money(res.BalanceAfter), "payments": items}
		if len(res.Excluded) > 0 {
			ex := make([]map[string]any, 0, len(res.Excluded))
			for _, m := range res.Excluded {
				ex = append(ex, map[string]any{"what": "Payments in another currency, not in the total or balanceAfter", "total": money(m)})
			}
			v["excluded"] = ex
		}
		if res.NextIncome != nil {
			v["nextIncome"] = map[string]any{"source": res.NextIncome.Source, "expected": ukDate(res.NextIncome.NextExpected), "typical": money(res.NextIncome.Typical)}
		}
		if len(items) == 0 {
			v["note"] = fmt.Sprintf("Nothing is expected to go out of the main balance between %s and %s: no standing orders, scheduled payments or direct debits fall in it, and no recurring payments are detected in %s of history.",
				ukDate(res.From), ukDate(res.To), monthsText(defaultHistoryDays))
		}
		if len(items) > 0 {
			empty = false
		}
		views = append(views, v)
	}
	notes := []string{}
	if fallback != "" {
		notes = append(notes, fallback)
	}
	notes = append(notes, "This forecasts the main balance only: spending spaces' own bills are not included. balanceNow is the effective balance (the cleared balance less pending card payments, as the Starling app shows it), so pending payments are already taken off. Detected payments are estimates from past payments; standing orders, scheduled payments and direct debit mandates are as Starling reports them.")
	out := map[string]any{"accounts": views, "note": strings.Join(notes, "; ")}
	if empty {
		out["empty"] = true
	}
	return ins.result(ctx, out), nil
}

func (c *Context) income(ctx context.Context, in incomeIn) (any, error) {
	days, err := historyDays(in.HistoryDays)
	if err != nil {
		return nil, err
	}
	ins, err := c.insight(in.HolderArgs)
	if err != nil {
		return nil, err
	}
	now := c.Holders.Now()
	txns, err := ins.txnsIn(ctx, in.Account, ukToday(now).AddDate(0, 0, -days), ukToday(now).AddDate(0, 0, 1))
	if err != nil {
		return nil, err
	}
	streams := analysis.FindIncome(txns, now)
	rows := make([]map[string]any, 0, len(streams))
	for _, s := range streams {
		row := map[string]any{"source": s.Source, "interval": s.Interval, "typical": money(s.Typical), "lastDate": ukDate(s.LastDate),
			"kind": s.Kind, "confidence": s.Confidence, "evidence": s.Evidence}
		if !s.NextExpected.IsZero() {
			row["nextExpected"] = ukDate(s.NextExpected)
		}
		if s.PaydayRule != "" {
			row["paydayRule"] = s.PaydayRule
		}
		rows = append(rows, row)
	}
	out := map[string]any{"historyDays": days, "streams": rows}
	if next := analysis.NextPayday(streams, ukToday(now)); next != nil {
		out["nextPayday"] = ukDate(next.NextExpected)
	}
	if len(rows) == 0 {
		out["note"] = fmt.Sprintf("No regular income found in %s of history. A regular source needs at least 3 payments (2 for quarterly or annual); one-off payments in are not shown.", monthsText(days))
	}
	return ins.result(ctx, out), nil
}

func ownerPayRow(r analysis.OwnerPayRow) map[string]any {
	row := map[string]any{"label": r.Label, "total": money(r.Total), "payments": r.Count}
	for k, m := range map[string]starling.Money{"salary": r.Salary, "dividends": r.Dividends, "drawings": r.Drawings, "unlabelled": r.Unlabelled} {
		if m.MinorUnits != 0 {
			row[k] = money(m)
		}
	}
	if r.Returned.MinorUnits != 0 || r.ReturnedCount > 0 {
		row["returned"] = money(r.Returned)
		row["returnedPayments"] = r.ReturnedCount
	}
	if r.Inferred > 0 {
		row["kindInferred"] = r.Inferred
	}
	if r.Pending > 0 {
		row["pending"] = r.Pending
	}
	if r.Partial {
		row["partial"] = true
	}
	return row
}

func (c *Context) ownerPay(ctx context.Context, in ownerPayIn) (any, error) {
	ps := in.Period
	if ps == "" {
		ps = "tax-year"
	}
	p, err := c.period(ps)
	if err != nil {
		return nil, err
	}
	ins, err := c.insight(in.HolderArgs)
	if err != nil {
		return nil, err
	}
	ins.own = true
	ah, name, err := ins.h.Details(ctx)
	if err != nil {
		return nil, err
	}
	side := "personal"
	if ah.Type == "BUSINESS" || ah.Type == "SOLE_TRADER" {
		side = "business"
	}
	txns, err := ins.txnsIn(ctx, in.Account, padFrom(p.From.AddDate(0, -ownerPayHistory, 0), p.From, p.To), p.To)
	if err != nil {
		return nil, err
	}
	s := analysis.SummariseOwnerPay(txns, p, side, name)
	months, years := make([]map[string]any, 0, len(s.ByMonth)), make([]map[string]any, 0, len(s.ByTaxYear))
	for _, r := range s.ByMonth {
		months = append(months, ownerPayRow(r))
	}
	for _, r := range s.ByTaxYear {
		years = append(years, ownerPayRow(r))
	}
	out := map[string]any{"period": periodDates(p), "side": s.Side, "byTaxYear": years, "byMonth": months}
	if len(s.Unclassified) > 0 {
		out["suspected_own_accounts"] = suspectRows(s.Unclassified)
		out["suspected_own_accounts_hint"] = suspectHint
	}
	if len(months) == 0 {
		out["note"] = fmt.Sprintf("No owner pay (salary, dividends or drawings between you and your company) found in %s. Pay between a personal and a business holder is recognised when both are configured, or when the account is in STARLING_OWN_ACCOUNTS or STARLING_COMPANY_ACCOUNTS.", p.Label)
	}
	return ins.result(ctx, out), nil
}

// thin thins points to at most max evenly spaced ones, always keeping the last.
func thin(days []analysis.DayBalance, max int) []analysis.DayBalance {
	if len(days) <= max {
		return days
	}
	step := (len(days) + max - 1) / max
	var out []analysis.DayBalance
	for i := 0; i < len(days); i += step {
		out = append(out, days[i])
	}
	if last := days[len(days)-1]; !out[len(out)-1].Date.Equal(last.Date) {
		out = append(out, last)
	}
	return out
}

func (c *Context) balanceHistory(ctx context.Context, in balanceIn) (any, error) {
	ps := in.Period
	if ps == "" {
		ps = "last-90-days"
	}
	p, err := c.period(ps)
	if err != nil {
		return nil, err
	}
	now := c.Holders.Now()
	today := ukToday(now)
	if !p.From.Before(today.AddDate(0, 0, 1)) {
		return nil, errors.New("the period is in the future: balances can only be rebuilt for days up to today")
	}
	if p.From.Before(today.AddDate(-maxWindowYears, 0, 1)) {
		return nil, fmt.Errorf("the period starts too long ago: balances are rebuilt back from today, so they go back at most %d years", maxWindowYears)
	}
	last := p.To.AddDate(0, 0, -1)
	if last.After(today) {
		last = today
	}
	ins, err := c.insight(in.HolderArgs)
	if err != nil {
		return nil, err
	}
	accts, err := ins.h.Select(ctx, in.Account)
	if err != nil {
		return nil, err
	}
	var views []map[string]any
	for _, a := range accts {
		b, err := ins.h.Client().Balance(ctx, a.UID)
		if err != nil {
			return nil, err
		}
		// Everything settled from the start of the period to now: the balance is walked back from today.
		txns, err := ins.txnsIn(ctx, a.UID, padFrom(p.From.AddDate(0, 0, -7), p.From, today.AddDate(0, 0, 1)), today.AddDate(0, 0, 1))
		if err != nil {
			return nil, err
		}
		h := analysis.ReconstructBalance(b.Cleared, txns, p.From, last)
		pts := make([]map[string]any, 0)
		for _, d := range thin(h.Days, 100) {
			pts = append(pts, map[string]any{"date": ukDate(d.Date), "balance": money(d.Balance)})
		}
		v := map[string]any{"account": a.Name, "currency": b.Cleared.Currency, "clearedBalanceNow": money(b.Cleared), "days": len(h.Days),
			"lowest":  map[string]any{"date": ukDate(h.Min.Date), "balance": money(h.Min.Balance)},
			"highest": map[string]any{"date": ukDate(h.Max.Date), "balance": money(h.Max.Balance)},
			"average": money(h.Average), "lowestDayOfMonth": h.LowestDayOfMonth, "points": pts}
		if len(h.Days) > len(pts) {
			v["pointsNote"] = fmt.Sprintf("%d daily balances thinned to %d evenly spaced points; lowest, highest and average use every day", len(h.Days), len(pts))
		}
		views = append(views, v)
	}
	out := map[string]any{"period": periodDates(p), "accounts": views,
		"note": "Rebuilt by walking back from today's cleared balance over settled transactions, so it is an end-of-day cleared balance; money held in spending spaces is not in it, and pending payments are not yet in it."}
	if len(ins.txns) == 0 {
		out["note"] = "No transactions since the start of the period, so the cleared balance has not changed: every day shows today's balance."
	}
	return ins.result(ctx, out), nil
}

func (c *Context) findUnusual(ctx context.Context, in unusualIn) (any, error) {
	limit := in.Limit
	switch {
	case limit < 0:
		return nil, errors.New("limit must not be negative")
	case limit == 0:
		limit = defaultFindLimit
	case limit > maxFindLimit:
		limit = maxFindLimit
	}
	p, err := c.period(in.Period)
	if err != nil {
		return nil, err
	}
	ins, err := c.insight(in.HolderArgs)
	if err != nil {
		return nil, err
	}
	all, err := ins.txnsIn(ctx, in.Account, padFrom(p.From.AddDate(0, 0, -unusualHistoryDays), p.From, p.To), p.To)
	if err != nil {
		return nil, err
	}
	var hist, cur []ledger.Txn
	for _, t := range all {
		if localOf(t).Before(p.From) {
			hist = append(hist, t)
		} else {
			cur = append(cur, t)
		}
	}
	ins.txns = cur // suspected own accounts are about the period, not the year before it
	now := c.Holders.Now()
	rec := analysis.FindRecurring(all, now, "out")
	found := analysis.FindUnusual(cur, hist, p, rec)
	shown := found
	if len(shown) > limit {
		shown = shown[:limit]
	}
	rows := make([]map[string]any, 0, len(shown))
	for _, f := range shown {
		row := map[string]any{"kind": f.Kind, "date": localTime(f.Txn.TransactionTime), "counterparty": f.Txn.CounterPartyName,
			"amount": money(f.Txn.Amount), "account": f.Txn.AccountName, "uid": f.Txn.UID, "detail": f.Detail, "severity": math.Round(f.Severity*10) / 10}
		if len(f.Related) > 0 {
			row["related"] = f.Related
		}
		rows = append(rows, row)
	}
	out := map[string]any{"period": periodDates(p), "historyDays": unusualHistoryDays, "findings": rows, "found": len(found)}
	if more := len(found) - len(shown); more > 0 {
		out["more"] = more
		out["moreNote"] = fmt.Sprintf("%d more findings, less serious than these; raise limit (at most %d) to see more", more, maxFindLimit)
	}
	if len(found) == 0 {
		switch {
		case len(cur) == 0:
			out["note"] = fmt.Sprintf("No transactions in %s, so there is nothing to check.", p.Label)
		case len(hist) == 0:
			out["note"] = fmt.Sprintf("Nothing unusual found in %s, but there is no earlier history to compare with, so large and first-time payments cannot be judged.", p.Label)
		default:
			out["note"] = fmt.Sprintf("Nothing unusual found in %s, judged against the %d days before it.", p.Label, unusualHistoryDays)
		}
	}
	return ins.result(ctx, out), nil
}

func registerInsights(c *Context) {
	add(c, Def{Toolset: "insights", Name: "starling_spending_summary", Title: "Starling spending summary", Idempotent: true, Gate: Read,
		Description: "Use for questions like \"where did my money go last month?\" or \"how does this month compare with last?\". Where the money went (or came from) in a period, grouped by category, merchant, month, week, weekday, country or space, optionally compared with the previous period or the same period last year. Totals are per currency, never mixed. Spending is net of refunds; internal moves between your own accounts and spaces and owner pay (salary, dividends, drawings) are left out of the totals and reported in `excluded` with what they came to. Pending payments are counted and flagged."},
		c.spendingSummary)

	add(c, Def{Toolset: "insights", Name: "starling_find_recurring", Title: "Starling recurring payments", Idempotent: true, Gate: Read,
		Description: "Use for questions like \"what subscriptions am I paying?\" or \"has anything gone up in price?\". Finds subscriptions, bills, standing orders and other regular payments from the transaction history: how often, how much, when next, the yearly cost, and any price rises (prices in the currency they are set in). Each stream has a status (active, new or stopped), a class and a confidence. yearlyTotalActive adds up the active streams' yearly cost, leaving out moves to your own accounts (class internal, such as an ISA) and owner pay, which are totalled apart in yearlyInternalActive and yearlyOwnerPayActive. A stream needs at least 3 payments (2 for quarterly or annual)."},
		c.findRecurring)

	add(c, Def{Toolset: "insights", Name: "starling_upcoming_payments", Title: "Starling upcoming payments", Idempotent: true, Gate: Read,
		Description: "Use for questions like \"what's coming out before payday?\" or \"will I have enough this month?\". It forecasts the main balance only: spending spaces' own bills are not included. What is due to go out from today until your next payday (default), a date or N days: standing orders, scheduled payments and direct debits as Starling knows them, plus detected recurring payments as estimates, with the balance now and after. The balance now is the effective balance (cleared less pending card payments, as the Starling app shows it). Payments in another currency are listed but not added to the total."},
		c.upcomingPayments)

	add(c, Def{Toolset: "insights", Name: "starling_income", Title: "Starling income", Idempotent: true, Gate: Read,
		Description: "Use for questions like \"when do I get paid?\" or \"what regular income do I have?\". Regular sources of money in: salary, owner pay from your own company, retainers and regular transfers, with how often, how much, the payday rule (such as 25th, or the working day before) and when the next payment is expected."},
		c.income)

	add(c, Def{Toolset: "insights", Name: "starling_owner_pay", Title: "Starling owner pay", Idempotent: true, Gate: Read,
		Description: "Use for questions like \"what salary and dividends have I taken this tax year?\". What a company owner was paid (salary, dividends and drawings) by month and by UK tax year, for reconciling a director's pay. From a business holder it is money out to the owner; from a personal holder, money in from the company. A payment with no label takes the kind of its recurring stream (counted in kindInferred), otherwise it is unlabelled. Money moving back to the company is reported as returned. Own accounts not yet recognised are listed in suspected_own_accounts."},
		c.ownerPay)

	add(c, Def{Toolset: "insights", Name: "starling_balance_history", Title: "Starling balance history", Idempotent: true, Gate: Read,
		Description: "Use for questions like \"how low did my balance get?\" or \"what's my usual balance?\". The end-of-day cleared balance over a period, rebuilt from today's balance and the settled transactions: lowest, highest and average balance, the day of the month it is usually lowest, and evenly spaced daily points. One entry per account."},
		c.balanceHistory)

	add(c, Def{Toolset: "insights", Name: "starling_find_unusual", Title: "Starling unusual payments", Idempotent: true, Gate: Read,
		Description: "Use for questions like \"anything odd on my account?\" or \"have I been charged twice?\". Payments in a period that look wrong: much larger than usual for the merchant or category, a first sizeable payment to a new merchant, a possible duplicate charge, a foreign currency fee or a recurring price rise. Each payment is judged only against earlier ones (the year before the period). Most serious first, capped by limit (default 10), with how many more there were."},
		c.findUnusual)
}
