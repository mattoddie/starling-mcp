package tools

import (
	"context"
	"sort"
	"time"

	"github.com/mattoddie/starling-mcp/internal/starling"
)

const (
	// directDebitHistory is how far back a mandate's payments are read, to show the last few amounts.
	directDebitHistory = 18 * 30 * 24 * time.Hour
	recentDDPayments   = 6
	upcomingDates      = 3
	payeePaymentsShown = 10
	payeeHistory       = 365 * 24 * time.Hour
)

type payeesIn struct {
	HolderArgs
	IncludePayments  bool `json:"include_payments,omitempty" jsonschema:"Also list the last payments made to each payee over the past year"`
	IncludeScheduled bool `json:"include_scheduled,omitempty" jsonschema:"Also list the payments scheduled to each payee"`
}

type paymentView struct {
	Date   string `json:"date"`
	Amount string `json:"amount"`
}

func (c *Context) directDebits(ctx context.Context, in HolderArgs) (any, error) {
	ins, err := c.insight(in)
	if err != nil {
		return nil, err
	}
	accts, err := ins.h.Select(ctx, in.Account)
	if err != nil {
		return nil, err
	}
	since := c.Holders.Now().Add(-directDebitHistory)
	out := []map[string]any{}
	for _, a := range accts {
		ms, err := ins.h.Client().Mandates(ctx, a.UID)
		if err != nil {
			ins.addWarnings("direct debit mandates could not be read for " + a.Name + ": " + ins.h.all.Redact(err.Error()))
			continue
		}
		for _, m := range ms {
			v := map[string]any{"account": a.Name, "originator": m.Originator, "reference": m.Reference, "status": m.Status,
				"created": ukDate(m.Created)}
			if !m.Cancelled.IsZero() {
				v["cancelled"] = ukDate(m.Cancelled)
			}
			if m.LastPayment != nil {
				v["lastPayment"] = paymentView{ukDate(m.LastPayment.Date), money(m.LastPayment.Amount)}
			}
			ps, err := ins.h.Client().MandatePayments(ctx, m.UID, since)
			if err != nil {
				ins.addWarnings("a mandate's payments could not be read: " + ins.h.all.Redact(err.Error()))
			} else {
				sort.SliceStable(ps, func(i, j int) bool { return ps[i].Date.After(ps[j].Date) })
				recent := []paymentView{}
				for _, p := range ps {
					if len(recent) == recentDDPayments {
						break
					}
					recent = append(recent, paymentView{ukDate(p.Date), money(p.Amount)})
				}
				v["recentPayments"] = recent
			}
			out = append(out, v)
		}
	}
	return ins.result(ctx, map[string]any{"directDebits": out}), nil
}

func (c *Context) standingOrders(ctx context.Context, in HolderArgs) (any, error) {
	ins, err := c.insight(in)
	if err != nil {
		return nil, err
	}
	accts, err := ins.h.Select(ctx, in.Account)
	if err != nil {
		return nil, err
	}
	var names map[string]string
	if payees, err := ins.h.Client().Payees(ctx); err != nil {
		ins.addWarnings("saved payees could not be read, so standing orders have no payee names: " + ins.h.all.Redact(err.Error()))
	} else {
		names = payeeNames(payees)
	}
	out := []map[string]any{}
	for _, a := range accts {
		type cat struct{ uid, space string }
		cats := []cat{{a.DefaultCategory, ""}}
		spaces, err := ins.h.Spaces(ctx, a.UID)
		if err != nil {
			ins.addWarnings("the spending spaces of " + a.Name + " could not be read, so only its main standing orders are listed: " + ins.h.all.Redact(err.Error()))
		}
		for _, sp := range spaces {
			if sp.Kind == "spending" {
				cats = append(cats, cat{sp.Category, sp.Name})
			}
		}
		for _, ct := range cats {
			sos, err := ins.h.Client().StandingOrders(ctx, a.UID, ct.uid)
			if err != nil {
				ins.addWarnings("standing orders could not be read for " + a.Name + ": " + ins.h.all.Redact(err.Error()))
				continue
			}
			for _, so := range sos {
				if so.PayeeName == "" {
					so.PayeeName = names[so.PayeeUID]
				}
				v := map[string]any{"account": a.Name, "payee": so.PayeeName, "reference": so.Reference, "amount": money(so.Amount),
					"frequency": so.Frequency, "nextDate": ukDate(so.NextDate)}
				if ct.space != "" {
					v["space"] = ct.space
				}
				dates := []string{}
				if ds, err := ins.h.Client().StandingOrderUpcoming(ctx, a.UID, ct.uid, so.UID, upcomingDates); err != nil {
					ins.addWarnings("a standing order's upcoming dates could not be read: " + ins.h.all.Redact(err.Error()))
				} else {
					for _, d := range ds {
						dates = append(dates, ukDate(d))
					}
				}
				v["nextDates"] = dates
				out = append(out, v)
			}
		}
	}
	return ins.result(ctx, map[string]any{"standingOrders": out}), nil
}

func (c *Context) payees(ctx context.Context, in payeesIn) (any, error) {
	ins, err := c.insight(in.HolderArgs)
	if err != nil {
		return nil, err
	}
	payees, err := ins.h.Client().Payees(ctx)
	if err != nil {
		return nil, err
	}
	show := c.Holders.ShowIdentifiers()
	var scheduled []starling.ScheduledPayment
	if in.IncludeScheduled {
		scheduled = ins.scheduledPayments(ctx, payees)
	}
	since := c.Holders.Now().Add(-payeeHistory)
	out := []map[string]any{}
	for _, p := range payees {
		accs := []map[string]any{}
		var recent []starling.FeedItem
		for _, pa := range p.Accounts {
			a := map[string]any{"description": pa.Description}
			if pa.SortCode != "" {
				a["sortCode"] = pa.SortCode
				if !show {
					a["sortCode"] = "••-••-••"
				}
			}
			if pa.AccountNumber != "" {
				a["accountNumber"] = mask(pa.AccountNumber, show)
			}
			accs = append(accs, a)
			if in.IncludePayments {
				items, err := ins.h.Client().PayeePayments(ctx, p.UID, pa.UID, since)
				if err != nil {
					ins.addWarnings("a payee's payments could not be read: " + ins.h.all.Redact(err.Error()))
					continue
				}
				recent = append(recent, items...)
			}
		}
		v := map[string]any{"name": p.Name, "type": p.Type, "accounts": accs}
		if in.IncludePayments {
			sort.SliceStable(recent, func(i, j int) bool { return recent[i].TransactionTime.After(recent[j].TransactionTime) })
			pays := []map[string]any{}
			for _, it := range recent {
				if len(pays) == payeePaymentsShown {
					break
				}
				pays = append(pays, map[string]any{"date": ukDate(it.TransactionTime), "amount": money(it.Amount), "reference": it.Reference})
			}
			v["recentPayments"] = pays
		}
		if in.IncludeScheduled {
			sch := []map[string]any{}
			for _, sp := range scheduled {
				if sp.PayeeUID == p.UID {
					sch = append(sch, map[string]any{"nextDate": ukDate(sp.NextDate), "amount": money(sp.Amount), "reference": sp.Reference, "recurring": sp.Recurring})
				}
			}
			v["scheduledPayments"] = sch
		}
		out = append(out, v)
	}
	return ins.result(ctx, map[string]any{"payees": out}), nil
}

func registerBills(c *Context) {
	add(c, Def{Toolset: "bills", Name: "starling_list_direct_debits", Title: "Starling direct debits", Idempotent: true, Gate: Read,
		Description: "Direct debit mandates: who collects, the reference, status, the last payment and the last six amounts, so a change in a bill stands out."},
		c.directDebits)
	add(c, Def{Toolset: "bills", Name: "starling_list_standing_orders", Title: "Starling standing orders", Idempotent: true, Gate: Read,
		Description: "Standing orders from the main account and each spending space (the space is named), with the payee, amount, frequency and the next three dates."},
		c.standingOrders)
	add(c, Def{Toolset: "bills", Name: "starling_list_payees", Title: "Starling payees", Idempotent: true, Gate: Read,
		Description: "Saved payees with their accounts (sort codes and account numbers masked unless the server shows them). include_payments adds the last payments to each payee; include_scheduled adds the payments scheduled to them."},
		c.payees)
}
