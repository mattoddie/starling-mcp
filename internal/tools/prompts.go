package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type prompt struct {
	name, title, description string
	args                     []*mcp.PromptArgument
	text                     func(args map[string]string) string
}

// prompts are the ready-made requests; they arrive with the tools they refer to.
func or(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

const closing = ` State every total with what was left out (owner pay, moves between my own accounts, pending items) and repeat any warnings or notes the tools return. This server is read-only, so don't suggest it can move money or change anything; if I need to act, tell me what to do in the Starling app.`

var prompts = []prompt{
	{
		name: "monthly_review", title: "Monthly review",
		description: "A plain-English review of a month: income, spending by category, the biggest items, what changed since last month and anything unusual.",
		args: []*mcp.PromptArgument{
			{Name: "month", Description: "Month to review (YYYY-MM; default last month)"},
		},
		text: func(a map[string]string) string {
			m := or(a["month"], "last-month")
			return fmt.Sprintf(`Review my Starling account for %[1]s.
1. starling_get_overview: accounts, balances and Spaces.
2. starling_spending_summary with period %[1]s, group_by category, compare previous; then group_by merchant for the biggest payees.
3. starling_income with period %[1]s.
4. starling_find_unusual with period %[1]s.
Report: money in, money out and the net; spending by category with the change from the month before; the top merchants; unusual payments; and two or three practical observations.`+closing, m)
		},
	},
	{
		name: "subscription_audit", title: "Subscription audit",
		description: "List recurring payments and subscriptions, with price rises, new or stopped ones and what they cost over a year.",
		text: func(map[string]string) string {
			return `Audit my recurring payments.
1. starling_find_recurring for the last 12 months or more.
2. starling_list_direct_debits and starling_list_standing_orders for what is set up with the bank.
3. starling_upcoming_payments to see what is due next.
Report a table of each recurring payment with who, how often, the usual amount and the yearly cost. Highlight price rises, streams that look new or have stopped, anything that appears twice, and direct debits that have not been used lately. Give the total yearly cost.` + closing
		},
	},
	{
		name: "payday_check", title: "Payday check",
		description: "What is due before your next payday, and what is left once it is paid.",
		text: func(map[string]string) string {
			return `Check what I can safely spend until payday.
1. starling_get_overview for the current balances.
2. starling_upcoming_payments with until payday.
3. starling_income to see when and how much I usually get paid.
Report: when payday is expected, my balance now, what is due before then (with dates), and what should be left. Flag anything that could take me short.` + closing
		},
	},
	{
		name: "business_month_end", title: "Business month end",
		description: "Month-end summary for a business account: income, spending, VAT-relevant items and director's pay.",
		args: []*mcp.PromptArgument{
			{Name: "month", Description: "Month to close (YYYY-MM; default last month)"},
			{Name: "holder", Description: "Account holder to use (default business)"},
		},
		text: func(a map[string]string) string {
			m, h := or(a["month"], "last-month"), or(a["holder"], "business")
			return fmt.Sprintf(`Prepare a month-end summary for the business account (holder %[2]s) for %[1]s. Use holder %[2]s on every call.
1. starling_get_overview for balances.
2. starling_income with period %[1]s: money in from customers.
3. starling_spending_summary with period %[1]s, group_by category, then group_by merchant.
4. starling_owner_pay with period %[1]s: director's pay and dividends taken, kept separate from business spending.
5. starling_list_transactions for the month if I ask about a particular payment, and starling_export_transactions if I want a statement for my bookkeeping.
Report: income, business spending, owner pay, and the net. Note which payments may carry VAT and anything that needs a receipt or looks uncategorised. The crunch-mcp server can be used alongside this for the bookkeeping itself.`+closing, m, h)
		},
	},
	{
		name: "find_savings", title: "Find savings",
		description: "Look back over recent months for spending you could cut: subscriptions, fees and categories that are growing.",
		args: []*mcp.PromptArgument{
			{Name: "months", Description: "How many months to look back (default 3)"},
		},
		text: func(a map[string]string) string {
			n := or(a["months"], "3")
			return fmt.Sprintf(`Find ways for me to spend less, looking at the last %[1]s months.
1. starling_spending_summary with period last-%[1]s-months (or a date range of that length), group_by category, compare previous.
2. starling_spending_summary group_by merchant for the same period.
3. starling_find_recurring for subscriptions and regular payments.
4. starling_find_unusual for the same period.
Report: the categories and merchants costing most or growing fastest, subscriptions that could be cancelled or cut, fees or one-off spikes, and three specific ideas with a rough yearly saving for each.`+closing, n)
		},
	},
}

// PromptNames lists the prompts in the order they are defined, for the MCP Bundle manifest.
func PromptNames() []string {
	names := make([]string, len(prompts))
	for i, p := range prompts {
		names[i] = p.name
	}
	return names
}

func registerPrompts(s *mcp.Server) {
	for _, p := range prompts {
		p := p
		s.AddPrompt(&mcp.Prompt{Name: p.name, Title: p.title, Description: p.description, Arguments: p.args},
			func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
				args := map[string]string{}
				if req.Params != nil && req.Params.Arguments != nil {
					args = req.Params.Arguments
				}
				return &mcp.GetPromptResult{
					Description: p.description,
					Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: p.text(args)}}},
				}, nil
			})
	}
}
