# Security policy

starling-mcp is given a personal access token for your bank account, so it can see your balances, transactions, payees and address. It never moves money, but security reports are taken seriously and handled as a priority.

## Supported versions

Security fixes go into the latest release. Please upgrade to the newest version before reporting.

| Version | Supported |
|---|---|
| Latest release | ✅ |
| Older releases | ❌ |

## Reporting a vulnerability

**Please don't report security vulnerabilities in public issues, discussions or pull requests.**

Report them privately through GitHub's **[private vulnerability reporting](https://github.com/mattoddie/starling-mcp/security/advisories/new)**: go to the repository's **Security** tab and click **Report a vulnerability**.

Please include:

- A description of the issue and its impact
- Steps to reproduce, or a proof of concept
- The affected version(s) and configuration, such as transport and toolsets
- Any suggested fix, if you have one

Please don't include your access token, account number, sort code or real transaction data.

## What to expect

- An acknowledgement within **3 working days**.
- An initial assessment within **7 days**, including whether the report is accepted and a rough timeline.
- A fix released as soon as practical, with a GitHub security advisory and credit to you, unless you'd rather stay anonymous.

Please give us a reasonable amount of time to fix the issue before you disclose it publicly.

## Scope

In scope:

- Bypassing `MCP_AUTH_TOKEN`, `MCP_ALLOWED_HOSTS`, or the read-only and toolset gating. Examples would be sending a non-GET request to Starling through `starling_rest_get`, or obtaining an access token through it at all.
- Leaking the access token through tool output, logs or error messages, or sending it anywhere other than the configured Starling API
- Sending the access token to other endpoints, or following redirects or paging links that carry it to another host
- Vulnerabilities in the Docker image or the release pipeline

Out of scope:

- Issues that need an attacker who already holds a valid `MCP_AUTH_TOKEN` and uses only the tools that configuration allows. That's intended behaviour.
- Prompt injection that leads the model to call tools the configuration allows, for example through a web page or document pasted into the chat. This is a known limitation of AI assistants. [docs/security.md](docs/security.md) explains how to limit the impact.
- Anything a Starling access token can do directly. The token's scopes are chosen by its owner, and protecting the token is the operator's job.
- Vulnerabilities in Starling Bank's systems or APIs. Report those to Starling Bank directly.

For guidance on deploying starling-mcp securely, see [docs/security.md](docs/security.md).
