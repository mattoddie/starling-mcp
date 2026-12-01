package tools

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type prompt struct {
	name, title, description string
	args                     []*mcp.PromptArgument
	text                     func(args map[string]string) (string, error)
}

// promptNow is the clock for prompts that compute dates; tests replace it.
var promptNow = time.Now

// FixPromptClock makes prompts compute their dates from t instead of today.
// The MCP Bundle manifest generator uses it so the manifest, which shows each
// prompt's text, doesn't change every time a month ends.
func FixPromptClock(t time.Time) {
	promptNow = func() time.Time { return t }
}

// monthsRange is the n whole months ending on the last day of the previous
// month (UK dates), as YYYY-MM-DD..YYYY-MM-DD.
func monthsRange(n int, now time.Time) string {
	now = now.In(london)
	first := time.Date(now.Year(), now.Month(), 1, 12, 0, 0, 0, time.UTC)
	end := first.AddDate(0, 0, -1)
	start := first.AddDate(0, -n, 0)
	return start.Format("2006-01-02") + ".." + end.Format("2006-01-02")
}

func or(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

const closing = ` State every total with what was left out (owner pay, moves between my own accounts, pending items) and repeat any warnings or notes the tools return. This server is read-only, so don't suggest it can move money or change anything; if I need to act, tell me what to do in the Starling app.`

// prompts are the ready-made requests; they arrive with the tools they refer to.
var prompts = []prompt{
	{
		name: "monthly_review", title: "Monthly review",
		description: "A plain-English review of a month: income, spending by category, the biggest items, what changed since last month and anything unusual.",
		args: []*mcp.PromptArgument{
			{Name: "month", Description: "Month to review (YYYY-MM; default last month)"},
		},
		text: func(a map[string]string) (string, error) {
			m := or(a["month"], "last-month")
			label := m
			if m == "last-month" {
				label = "last month (period last-month)"
			}
			return fmt.Sprintf(`Review my Starling account for %[2]s.
1. starling_get_overview: accounts, balances and Spaces.
2. starling_spending_summary with period %[1]s, group_by category, compare previous; then group_by merchant for the biggest payees.
3. starling_income with period %[1]s.
4. starling_find_unusual with period %[1]s.
Report: money in, money out and the net; spending by category with the change from the month before; the top merchants; unusual payments; and two or three practical observations.`+closing, m, label), nil
		},
	},
	{
		name: "subscription_audit", title: "Subscription audit",
		description: "List recurring payments and subscriptions, with price rises, new or stopped ones and what they cost over a year.",
		text: func(map[string]string) (string, error) {
			return `Audit my recurring payments.
1. starling_find_recurring with the default history_days (about 18 months), or more if I ask.
2. starling_list_direct_debits and starling_list_standing_orders for what is set up with the bank.
3. starling_upcoming_payments to see what is due next.
Report a table of each recurring payment with who, how often, the usual amount and the yearly cost. Highlight price rises, streams that look new or have stopped, anything that appears twice, and direct debits that have not been used lately. Give the total yearly cost.` + closing, nil
		},
	},
	{
		name: "payday_check", title: "Payday check",
		description: "What is due before your next payday, and what is left once it is paid.",
		text: func(map[string]string) (string, error) {
			return `Check what I can safely spend until payday.
1. starling_get_overview for the current balances.
2. starling_upcoming_payments with until payday.
3. starling_income to see when and how much I usually get paid.
Report: when payday is expected, my balance now, what is due before then (with dates), and what should be left. Flag anything that could take me short.` + closing, nil
		},
	},
	{
		name: "business_month_end", title: "Business month end",
		description: "Month-end summary for a business account: income, spending, VAT-relevant items and director's pay.",
		args: []*mcp.PromptArgument{
			{Name: "month", Description: "Month to close (YYYY-MM; default last month)"},
			{Name: "holder", Description: "Account holder to use (default business)"},
		},
		text: func(a map[string]string) (string, error) {
			m, h := or(a["month"], "last-month"), or(a["holder"], "business")
			label := m
			if m == "last-month" {
				label = "last month (period last-month)"
			}
			return fmt.Sprintf(`Prepare a month-end summary for the business account (holder %[2]s) for %[3]s. Use holder %[2]s on every call.
1. starling_get_overview for balances.
2. starling_income with period %[1]s: money in from customers.
3. starling_spending_summary with period %[1]s, group_by category, then group_by merchant.
4. starling_owner_pay with period %[1]s: director's pay and dividends taken, kept separate from business spending.
5. starling_list_transactions for the month if I ask about a particular payment, and starling_export_transactions if I want a statement for my bookkeeping.
Report: income, business spending, owner pay, and the net. Note which payments may carry VAT and anything that needs a receipt or looks uncategorised. The crunch-mcp server can be used alongside this for the bookkeeping itself.`+closing, m, h, label), nil
		},
	},
	{
		name: "find_savings", title: "Find savings",
		description: "Look back over recent months for spending you could cut: subscriptions, fees and categories that are growing.",
		args: []*mcp.PromptArgument{
			{Name: "months", Description: "How many months to look back (default 3)"},
		},
		text: func(a map[string]string) (string, error) {
			n := 3
			if v := strings.TrimSpace(a["months"]); v != "" {
				var err error
				if n, err = strconv.Atoi(v); err != nil || n < 1 || n > 24 {
					return "", fmt.Errorf("months must be a whole number from 1 to 24, got %q", v)
				}
			}
			unit := "months"
			if n == 1 {
				unit = "month"
			}
			r := monthsRange(n, promptNow())
			return fmt.Sprintf(`Find ways for me to spend less, looking at the last %d whole %s (%[3]s).
1. starling_spending_summary with period %[3]s, group_by category, compare previous.
2. starling_spending_summary with period %[3]s, group_by merchant.
3. starling_find_recurring for subscriptions and regular payments.
4. starling_find_unusual with period %[3]s.
Report: the categories and merchants costing most or growing fastest, subscriptions that could be cancelled or cut, fees or one-off spikes, and three specific ideas with a rough yearly saving for each.`+closing, n, unit, r), nil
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
				text, err := p.text(args)
				if err != nil {
					return nil, err
				}
				return &mcp.GetPromptResult{
					Description: p.description,
					Messages:    []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}},
				}, nil
			})
	}
}
