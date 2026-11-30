package tools

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mattoddie/starling-mcp/internal/config"
)

// Name is the MCP server name.
const Name = "starling-mcp"

// Version is set at build time with -ldflags "-X github.com/mattoddie/starling-mcp/internal/tools.Version=1.2.3".
var Version = "0.0.0-dev"

func instructions(config.Tools) string {
	return "Tools for a Starling Bank (UK) account, unofficial: balances, transactions, spending and income insights, bills and recurring payments, and Spaces. " +
		"Money is shown with its currency, such as £1,234.56; amounts in different currencies are never added together. Times are UK local time and dates are whole UK days. " +
		"Account numbers, IBANs and addresses are masked unless the server is configured to show them. " +
		"The server is read-only: it can look at the account but never moves money or changes anything. "
}

// NewServer creates the MCP server with the tools and prompts allowed by opts.
// registered, when non-nil, is filled with each tool's toolset and gate.
// h supplies the account holders the tools read; nil means none are configured.
func NewServer(h *Holders, opts config.Tools, registered map[string]Info) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: Name, Version: Version}, &mcp.ServerOptions{Instructions: instructions(opts)})
	if h == nil {
		h = NewHolders(config.Starling{})
	}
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
