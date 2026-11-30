package tools

import (
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mattoddie/starling-mcp/internal/config"
)

// Name is the MCP server name.
const Name = "starling-mcp"

// Version is set at build time with -ldflags "-X github.com/mattoddie/starling-mcp/internal/tools.Version=1.2.3".
var Version = "0.0.0-dev"

// instructions describes the server to the model. holders are the configured
// holder names; the holder argument is only mentioned when there is more than one.
func instructions(holders []string) string {
	s := "Tools for a Starling Bank (UK) account, unofficial: balances, transactions, spending and income insights, bills and recurring payments, and Spaces. " +
		"Start with starling_get_overview for the accounts and Spaces. " +
		"Money is shown with its currency, such as £1,234.56; amounts in different currencies are never added together. Times are UK local time and dates are whole UK days. " +
		"Owner pay (a director's salary or dividends) and moves between your own accounts are reported separately from spending, so totals say what was excluded. " +
		"Account numbers, IBANs and addresses are masked unless the server is configured to show them. " +
		"The server is read-only: it can look at the account but never moves money or changes anything. "
	if len(holders) > 1 {
		s += "More than one account holder is configured (" + strings.Join(holders, ", ") + "): pass holder to choose one; the first is the default. "
	}
	return s
}

// NewServer creates the MCP server with the tools and prompts allowed by opts.
// registered, when non-nil, is filled with each tool's toolset and gate.
// h supplies the account holders the tools read; nil means none are configured.
func NewServer(h *Holders, opts config.Tools, registered map[string]Info) *mcp.Server {
	if h == nil {
		h = NewHolders(config.Starling{})
	}
	s := mcp.NewServer(&mcp.Implementation{Name: Name, Version: Version}, &mcp.ServerOptions{Instructions: instructions(h.Names())})
	c := &Context{Server: s, Tools: opts, Holders: h, Registered: registered, audit: newAuditLog(opts.AuditLog, h.Redact)}
	registerAccounts(c)
	registerTransactions(c)
	registerInsights(c)
	registerBills(c)
	registerSpaces(c)
	registerRaw(c)
	registerPrompts(s)
	return s
}
