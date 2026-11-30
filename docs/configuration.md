# Configuration

starling-mcp is configured with environment variables. Any variable can instead be read from a file by setting `<NAME>_FILE` to the file's path (for Docker secrets).

## Starling

| Variable | Default | Meaning |
|---|---|---|
| `STARLING_ACCESS_TOKEN` | required | A Starling personal access token, from developer.starlingbank.com under Personal Access. Tick only read scopes. |
| `STARLING_API_URL` | `https://api.starlingbank.com` | The API base URL. Must be `https://`, except for `localhost`. |
| `STARLING_TOOLSETS` | `all` | Comma-separated toolsets: `accounts`, `transactions`, `insights`, `bills`, `spaces`, `raw`. `all` leaves out `raw`; name it (`all,raw`) to enable it. |
| `STARLING_TIMEOUT_MS` | `30000` | Timeout for each request to Starling. |
| `STARLING_AUDIT_LOG` | off | `stderr`, or a file path, to record audited calls as JSON lines. |

## MCP transport

| Variable | Default | Meaning |
|---|---|---|
| `MCP_TRANSPORT` | `stdio` | `stdio` or `http`. |
| `MCP_HTTP_HOST` | `127.0.0.1` | The address the HTTP server listens on. |
| `MCP_HTTP_PORT` | `8080` | The HTTP port. |
| `MCP_AUTH_TOKEN` | none | Bearer token for `/mcp`, at least 16 characters. Required for `http`. |
| `MCP_ALLOWED_HOSTS` | none | Host names clients use, for the Host and Origin allow-list. |
| `MCP_ALLOW_UNAUTHENTICATED` | `false` | Serve `/mcp` without a token. Needs `MCP_ALLOWED_HOSTS`. |
