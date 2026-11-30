# Compatibility

starling-mcp is an independent, unofficial project. It isn't made, endorsed or supported by Starling Bank, and it uses Starling's public developer API, which can change.

## The Starling API

| API | Address | Used for |
|---|---|---|
| Starling Public API v2 | `https://api.starlingbank.com/api/v2/` | Accounts, balances, the transaction feed, Spaces, direct debits, standing orders, scheduled payments, payees, cards, the CSV export and the token's own details. [Starling's documentation](https://developer.starlingbank.com/docs). |
| Starling sandbox | `https://api-sandbox.starlingbank.com` | Not used by default. Set `STARLING_API_URL` to try the server against simulated data. |

Only `GET` requests are made. If Starling removes or renames something, the affected tool returns Starling's error and the rest keep working.

## Accounts and data

| | Support |
|---|---|
| Personal accounts | ✅ |
| Joint accounts | ✅ Each holder has their own token. |
| Sole trader and business (limited company) accounts | ✅ Use a second token (`STARLING_ACCESS_TOKEN_BUSINESS`). Personal and business money are never mixed in one total. |
| Several accounts under one holder | ✅ Insight tools cover them all, grouped by currency, or pass `account`. |
| GBP accounts | ✅ |
| EUR accounts | ✅ Shown in euros and never added to pounds. |
| Spaces (savings goals and spending spaces) | ✅ Spending spaces are included in their account's analysis. Savings goals are listed with balance and target. |
| Round-ups and moves to Spaces | ✅ Treated as internal, so they aren't spending. |
| Pending card payments | ✅ Counted and flagged as pending. |
| Declined, reversed and upcoming entries | Left out of totals (class `ignored`). |
| Payments to your own accounts elsewhere | ✅ Once you list them in `STARLING_OWN_ACCOUNTS`. See [Configuration](configuration.md#your-own-accounts-and-your-company). |
| Company pay (salary, dividends, drawings) | ✅ Recognised between holders, from `STARLING_COMPANY_ACCOUNTS`, and from Starling's business categories. |
| Other banks and Open Banking | ❌ Starling only. |

## Limits of the Starling API and of the analysis

- **Rate limits.** Starling doesn't publish them. starling-mcp keeps requests few, caches the feed in memory for `STARLING_CACHE_SECONDS`, fetches long periods in chunks and backs off when Starling answers `429 Too Many Requests`.
- **Starling's own insights aren't in the API.** The analysis tools work it out from the feed, so they only know what the feed shows. A payment categorised oddly by Starling is categorised oddly here.
- **Recurring detection** needs history: at least 3 payments (2 for quarterly or annual). A new subscription won't appear as recurring yet.
- **Forecasts are estimates.** `starling_upcoming_payments` covers the main balance only, starting from the effective balance (pending card payments already taken off).
- **Bank holidays** are known for England and Wales for 2020 to 2030, for moving paydays.
- **Balance history** is rebuilt backwards from today's balance and settled transactions.
- **The detectors weren't tuned on real accounts.** They were built and tested on synthetic data and Starling's published schemas. If one misses something, please report it.

## Not covered

- Making payments, transfers, payees, Space deposits or card changes. These will never be added.
- Anything outside the Starling API.

The opt-in `raw` tool can `GET` anything in the API in the meantime (enable it with `STARLING_TOOLSETS=all,raw`). If you'd like one of these as a proper tool, [open a feature request](https://github.com/mattoddie/starling-mcp/issues/new?template=feature_request.yml).

## Running starling-mcp

| Component | Requirement |
|---|---|
| Docker image | `linux/amd64` or `linux/arm64` (for example Raspberry Pi 4/5) |
| Go (to build without Docker) | 1.26 or later |
| Operating system for the binary | Linux and macOS. Windows should work, but isn't tested. |
| Network | Outbound HTTPS to `api.starlingbank.com` |
| MCP clients | Any client supporting Streamable HTTP or stdio. See [Connecting MCP clients](clients.md). |

The server is built on the official [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) and supports tools, prompts and tool annotations.

## Help improve this page

Found an API limit, an error or a gap that isn't listed here? [Open an issue](https://github.com/mattoddie/starling-mcp/issues/new/choose) or start a [discussion](https://github.com/mattoddie/starling-mcp/discussions). Please remove your token, account numbers, sort codes, names and any real transactions first.
