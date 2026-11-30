package tools

import (
	"context"
	"sort"

	"github.com/mattoddie/starling-mcp/internal/starling"
)

type spaceView struct {
	Name            string `json:"name"`
	Kind            string `json:"kind"`
	Balance         string `json:"balance"`
	Target          string `json:"target,omitempty"`
	SavedPercentage int    `json:"savedPercentage,omitempty"`
}

type accountView struct {
	UID         string            `json:"uid"`
	Name        string            `json:"name"`
	Type        string            `json:"type"`
	Currency    string            `json:"currency"`
	Cleared     string            `json:"clearedBalance"`
	Effective   string            `json:"effectiveBalance"`
	Pending     string            `json:"pendingTransactions"`
	Identifiers map[string]string `json:"identifiers,omitempty"`
	Spaces      []spaceView       `json:"spaces,omitempty"`
}

func (c *Context) spaceViews(sp []starling.Space) []spaceView {
	out := make([]spaceView, 0, len(sp))
	for _, s := range sp {
		v := spaceView{Name: s.Name, Kind: s.Kind, Balance: money(s.Balance), SavedPercentage: s.SavedPercentage}
		if s.Target.Currency != "" && s.Target.MinorUnits != 0 {
			v.Target = money(s.Target)
		}
		out = append(out, v)
	}
	return out
}

func (c *Context) accountView(ctx context.Context, h *Holder, a starling.Account, identifiers bool) (accountView, starling.Money, error) {
	b, err := h.Client().Balance(ctx, a.UID)
	if err != nil {
		return accountView{}, starling.Money{}, err
	}
	sp, err := h.Spaces(ctx, a.UID)
	if err != nil {
		return accountView{}, starling.Money{}, err
	}
	v := accountView{UID: a.UID, Name: a.Name, Type: a.Type, Currency: a.Currency,
		Cleared: money(b.Cleared), Effective: money(b.Effective), Pending: money(b.PendingTransactions), Spaces: c.spaceViews(sp)}
	if identifiers {
		id, err := h.Client().Identifiers(ctx, a.UID)
		if err != nil {
			return accountView{}, starling.Money{}, err
		}
		show := c.Holders.ShowIdentifiers()
		v.Identifiers = map[string]string{}
		for k, val := range map[string]string{"accountNumber": id.AccountNumber, "iban": id.IBAN, "bic": id.BIC} {
			if val != "" {
				v.Identifiers[k] = mask(val, show)
			}
		}
		if id.SortCode != "" {
			v.Identifiers["sortCode"] = id.SortCode
			if !show {
				v.Identifiers["sortCode"] = "••-••-••"
			}
		}
	}
	return v, b.Effective, nil
}

func registerAccounts(c *Context) {
	add(c, Def{Toolset: "accounts", Name: "starling_get_overview", Title: "Starling overview", Idempotent: true, Gate: Read,
		Description: "Start here. Lists a holder's accounts with their balances and Spaces (savings goals and spending spaces), and the other configured holders. Balances in different currencies are totalled separately."},
		func(ctx context.Context, in HolderArgs) (any, error) {
			h, err := c.Holders.Get(in.Holder)
			if err != nil {
				return nil, err
			}
			ah, name, err := h.Details(ctx)
			if err != nil {
				return nil, err
			}
			accts, err := h.Select(ctx, in.Account)
			if err != nil {
				return nil, err
			}
			views := make([]accountView, 0, len(accts))
			var eff []starling.Money
			for _, a := range accts {
				v, e, err := c.accountView(ctx, h, a, false)
				if err != nil {
					return nil, err
				}
				views = append(views, v)
				eff = append(eff, e)
			}
			others := []string{}
			for _, n := range c.Holders.Names() {
				if n != h.Name {
					others = append(others, n)
				}
			}
			sort.Strings(others)
			return map[string]any{"holder": h.Name, "holderName": name, "holderType": ah.Type, "accounts": views,
				"totalEffectiveBalance": totalsByCurrency(eff), "otherHolders": others}, nil
		})

	add(c, Def{Toolset: "accounts", Name: "starling_get_account", Title: "Starling account", Idempotent: true, Gate: Read,
		Description: "One account's balances, bank identifiers (masked unless the server shows them) and Spaces. Without an account, every account of the holder."},
		func(ctx context.Context, in HolderArgs) (any, error) {
			h, err := c.Holders.Get(in.Holder)
			if err != nil {
				return nil, err
			}
			accts, err := h.Select(ctx, in.Account)
			if err != nil {
				return nil, err
			}
			views := make([]accountView, 0, len(accts))
			for _, a := range accts {
				v, _, err := c.accountView(ctx, h, a, true)
				if err != nil {
					return nil, err
				}
				views = append(views, v)
			}
			return map[string]any{"holder": h.Name, "accounts": views}, nil
		})

	add(c, Def{Toolset: "accounts", Name: "starling_list_cards", Title: "Starling cards", Idempotent: true, Gate: Read,
		Description: "A holder's payment cards: the last four digits, whether each is enabled and which uses (contactless, online, ATM...) are switched on."},
		func(ctx context.Context, in HolderOnly) (any, error) {
			h, err := c.Holders.Get(in.Holder)
			if err != nil {
				return nil, err
			}
			cards, err := h.Client().Cards(ctx)
			if err != nil {
				return nil, err
			}
			type cardView struct {
				UID      string          `json:"uid"`
				Last4    string          `json:"last4"`
				Enabled  bool            `json:"enabled"`
				Controls map[string]bool `json:"controls,omitempty"`
			}
			out := make([]cardView, 0, len(cards))
			for _, cd := range cards {
				out = append(out, cardView{cd.UID, cd.Last4, cd.Enabled, cd.Controls})
			}
			return map[string]any{"holder": h.Name, "cards": out}, nil
		})

	add(c, Def{Toolset: "accounts", Name: "starling_get_token_info", Title: "Starling token info", Idempotent: true, Gate: Read,
		Description: "What a holder's access token is allowed to do (its scopes), when it expires, and a warning if it can do more than read. The token itself is never shown."},
		func(ctx context.Context, in HolderOnly) (any, error) {
			h, err := c.Holders.Get(in.Holder)
			if err != nil {
				return nil, err
			}
			id, err := h.Client().Identity(ctx)
			if err != nil {
				return nil, err
			}
			if id.Scopes == nil {
				id.Scopes = []string{}
			}
			out := map[string]any{"holder": h.Name, "accountHolderUid": id.AccountHolderUID, "scopes": id.Scopes, "expiresInSeconds": id.ExpiresInSeconds}
			if w := scopeWarning(h.Name, id.Scopes); w != "" {
				out["warning"] = w
			}
			return out, nil
		})
}
