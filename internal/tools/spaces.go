package tools

import "context"

func registerSpaces(c *Context) {
	add(c, Def{Toolset: "spaces", Name: "starling_list_spaces", Title: "Starling Spaces", Idempotent: true, Gate: Read,
		Description: "Savings goals and spending spaces of each account, with balance, target and how much of the target is saved."},
		func(ctx context.Context, in HolderArgs) (any, error) {
			h, err := c.Holders.Get(in.Holder)
			if err != nil {
				return nil, err
			}
			accts, err := h.Select(ctx, in.Account)
			if err != nil {
				return nil, err
			}
			out := []map[string]any{}
			for _, a := range accts {
				sp, err := h.Spaces(ctx, a.UID)
				if err != nil {
					return nil, err
				}
				out = append(out, map[string]any{"account": a.Name, "uid": a.UID, "spaces": c.spaceViews(sp)})
			}
			return map[string]any{"holder": h.Name, "accounts": out}, nil
		})
}
