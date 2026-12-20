# Changelog

All notable changes to this project are documented here. The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

For starling-mcp, the "public API" is the set of tool names, their arguments, the prompts and the configuration variables. Renaming or removing any of these is a breaking change.

## [Unreleased]

### Changed

- The website and docs moved to [mcp.mattoddie.dev/starling](https://mcp.mattoddie.dev/starling/), next to the other MCP servers. The old address, starling-mcp.mattoddie.dev, redirects there.

## [0.1.3] - 2026-12-12

A patch release with Go 1.27.5's security fixes and an MCP Go SDK fix for integer arguments. starling-mcp still has 19 tools, all read-only, and 5 prompts.

### Fixed

- Integer arguments written as `3.0` or `1e2` are accepted again. Updated the official MCP Go SDK to 1.9.1, which fixes this regression from 1.9.0.

### Security

- Built with Go 1.27.5, which fixes five vulnerabilities in the standard library's `net/http`, `encoding/json` and media type parsing (GO-2026-7037, GO-2026-7038, GO-2026-7049, GO-2026-7051 and GO-2026-7052).

## [0.1.2] - 2026-12-03

A maintenance release with an updated MCP Go SDK and Docker base image. starling-mcp still has 19 tools, all read-only, and 5 prompts.

### Changed

- Built with version 1.9.0 of the official MCP Go SDK.
- The Docker image is built on the latest `gcr.io/distroless/static-debian13` base image.

### Fixed

- The Claude Desktop bundle's copy of the `find_savings` prompt no longer goes out of date at the start of each month. The server still works the prompt's months out from today's date when a client asks for it.

## [0.1.1] - 2026-11-30

### Changed

- A new logo, a brass vault dial, in the README, the docs and the Claude Desktop bundle's icon.

## [0.1.0] - 2026-11-30

The first release: an unofficial, read-only MCP server for Starling Bank with 19 tools in 6 toolsets (18 enabled by default, plus the opt-in `raw` tool) and 5 prompts. It can never move money: there are no payment or transfer tools and the client only sends `GET` requests.

### Added

- **accounts** toolset: `starling_get_overview`, `starling_get_account`, `starling_list_cards` and `starling_get_token_info`, which reports a token's scopes and warns if it can do more than read.
- **transactions** toolset: `starling_list_transactions` (filters by direction, status, category, counterparty, amount, space, receipt and country; each row has its class and the reason for it), `starling_get_transaction` and `starling_export_transactions` (Starling's CSV statement).
- **insights** toolset: `starling_spending_summary`, `starling_find_recurring`, `starling_upcoming_payments`, `starling_income`, `starling_owner_pay`, `starling_balance_history` and `starling_find_unusual`. Every result states what it left out (moves between your own accounts, owner pay, pending items) and how much.
- **bills** toolset: `starling_list_direct_debits`, `starling_list_standing_orders` and `starling_list_payees`.
- **spaces** toolset: `starling_list_spaces`.
- **raw** toolset, opt-in (left out of `all`): `starling_rest_get`, a `GET` to any `/api/v2/...` path. It returns identifiers unmasked, and its calls are written to the audit log if one is set.
- Five prompts: `monthly_review`, `subscription_audit`, `payday_check`, `business_month_end` and `find_savings`.
- Configuration: `STARLING_ACCESS_TOKEN` (and `STARLING_ACCESS_TOKEN_<NAME>` for more account holders, such as a business account), `STARLING_OWN_ACCOUNTS`, `STARLING_COMPANY_ACCOUNTS`, `STARLING_YEAR_END`, `STARLING_SHOW_IDENTIFIERS`, `STARLING_CACHE_SECONDS`, `STARLING_TOOLSETS`, `STARLING_API_URL`, `STARLING_TIMEOUT_MS` and `STARLING_AUDIT_LOG`, plus `MCP_TRANSPORT`, `MCP_HTTP_HOST`, `MCP_HTTP_PORT`, `MCP_AUTH_TOKEN`, `MCP_ALLOWED_HOSTS` and `MCP_ALLOW_UNAUTHENTICATED`. Each can be read from a file with `<NAME>_FILE`.
- Owner pay and internal moves: pay between your company and you is owner pay on both sides, moves between your own accounts are internal (on a business holder, moves to the company's accounts in `STARLING_COMPANY_ACCOUNTS` are internal and payments to `STARLING_OWN_ACCOUNTS` are owner pay), and counterparties that look like you but aren't listed are reported as possible own accounts.
- Periods: calendar months and years, rolling windows, UK tax years, and the company's accounting year when `STARLING_YEAR_END` is set. Paydays move around England and Wales bank holidays, known for 2020 to 2030.
- Safety: a start-up warning for tokens that can do more than read, identifiers masked as `••••1234` unless `STARLING_SHOW_IDENTIFIERS=true`, the token redacted from all output, no redirects, `https` only, a 64 MiB response cap and back-off on `429`.
- Packaging: static binaries for macOS, Linux and Windows, a distroless Docker image for `linux/amd64` and `linux/arm64`, MCP Bundles (`.mcpb`) for Claude Desktop (whose settings include your accounts elsewhere, the company year end, showing identifiers and an optional business token), an MCP Registry entry (`io.github.mattoddie/starling-mcp`) and the documentation site at starling-mcp.mattoddie.dev.

[Unreleased]: https://github.com/mattoddie/starling-mcp/compare/v0.1.3...HEAD
[0.1.3]: https://github.com/mattoddie/starling-mcp/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/mattoddie/starling-mcp/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/mattoddie/starling-mcp/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/mattoddie/starling-mcp/releases/tag/v0.1.0
