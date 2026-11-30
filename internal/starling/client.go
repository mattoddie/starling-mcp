// Package starling is a read-only client for the Starling Bank API.
package starling

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
)

// Error is an API error with its HTTP status.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

const maxRetries = 3

// MaxResponseBytes bounds how much of one response is read.
const MaxResponseBytes = 64 << 20

// Client calls the Starling API for one account holder. It can only send GET
// requests: no method takes an HTTP verb, so nothing here can move money.
type Client struct {
	name  string
	token string
	base  string
	http  *http.Client
}

// New creates a client for one holder's token.
func New(h config.Holder, cfg config.Starling) *Client {
	return &Client{
		name:  h.Name,
		token: h.Token,
		base:  strings.TrimRight(cfg.APIURL, "/"),
		http:  &http.Client{Timeout: cfg.Timeout, CheckRedirect: noRedirects},
	}
}

// noRedirects returns redirects as responses, so the token never goes anywhere
// but the configured URL.
func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Name is the holder's name.
func (c *Client) Name() string { return c.name }

// Redact removes the access token from text that may reach logs or the model.
func (c *Client) Redact(s string) string {
	if len(c.token) > 8 {
		s = strings.ReplaceAll(s, c.token, "[redacted]")
	}
	return s
}

// RedactBody removes the access token, raw or JSON-escaped, from a response
// body of any type that is about to be shown.
func (c *Client) RedactBody(data []byte) []byte { return c.redactJSON(data) }

func (c *Client) redactJSON(data []byte) []byte {
	if len(c.token) <= 8 {
		return data
	}
	forms := [][]byte{[]byte(c.token)}
	if b, err := json.Marshal(c.token); err == nil {
		if esc := b[1 : len(b)-1]; string(esc) != c.token {
			forms = append(forms, esc)
		}
	}
	for _, f := range forms {
		data = bytes.ReplaceAll(data, f, []byte("[redacted]"))
	}
	return data
}

// checkPath refuses paths that could change which endpoint is called. Encoded
// characters aren't needed for Starling's paths (UUIDs, words), so any '%' is refused.
func checkPath(p string) error {
	if !strings.HasPrefix(p, "/") {
		return errors.New("path must start with /")
	}
	if strings.ContainsAny(p, "%?#\\") {
		return errors.New("path must not contain '%', '?', '#' or '\\'")
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return errors.New("path must not contain control characters")
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return errors.New("path must not contain . or .. segments")
		}
	}
	return nil
}

// Get fetches a path (such as /api/v2/accounts) into out as JSON.
func (c *Client) Get(ctx context.Context, path string, q url.Values, out any) error {
	data, _, err := c.GetRaw(ctx, path, q, "application/json")
	if err != nil {
		return err
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(c.redactJSON(data)))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("GET %s: unexpected response: %w", path, err)
	}
	return nil
}

// GetRaw fetches a path and returns the body and its Content-Type.
func (c *Client) GetRaw(ctx context.Context, path string, q url.Values, accept string) ([]byte, string, error) {
	if err := checkPath(path); err != nil {
		return nil, "", fmt.Errorf("GET %s: %w", c.Redact(path), err)
	}
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	label := "GET " + path
	if accept == "" {
		accept = "application/json"
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, "", fmt.Errorf("%s: %s", label, c.Redact(err.Error()))
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("User-Agent", "starling-mcp")
		req.Header.Set("Authorization", "Bearer "+c.token)
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, "", fmt.Errorf("%s: could not reach Starling: %s", label, c.Redact(err.Error()))
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
		resp.Body.Close()
		if len(data) > MaxResponseBytes {
			return nil, "", fmt.Errorf("%s: the response is larger than %d MiB; ask for a shorter period", label, MaxResponseBytes>>20)
		}
		if resp.StatusCode/100 == 2 {
			if readErr != nil {
				return nil, "", fmt.Errorf("%s: reading the response: %s", label, c.Redact(readErr.Error()))
			}
			ct := resp.Header.Get("Content-Type")
			if isText(ct) {
				data = c.redactJSON(data)
			}
			return data, ct, nil
		}
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
		if retry && attempt < maxRetries {
			delay := time.Duration(500<<attempt) * time.Millisecond
			if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s >= 0 {
				delay = min(time.Duration(s)*time.Second, 10*time.Second)
			}
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return nil, "", ctx.Err()
			}
			continue
		}
		data = c.redactJSON(data) // before any truncation, so a token can't be cut in half
		return nil, "", &Error{Status: resp.StatusCode, Message: c.Redact(c.errorMessage(label, resp.StatusCode, data))}
	}
}

// isText reports whether a Content-Type is a text format, where the token
// could be echoed and then read by the model. Binary bodies are left alone.
func isText(ct string) bool {
	ct = strings.ToLower(ct)
	return ct == "" || strings.HasPrefix(ct, "text/") || strings.Contains(ct, "json") ||
		strings.Contains(ct, "csv") || strings.Contains(ct, "xml")
}

func (c *Client) errorMessage(label string, status int, data []byte) string {
	switch status {
	case http.StatusUnauthorized:
		return fmt.Sprintf("Starling rejected the access token for holder %q: it may have expired or been revoked. Make a new one at developer.starlingbank.com.", c.name)
	case http.StatusForbidden:
		// Only blame a missing scope when Starling says so: a 403 is also what
		// asking for something the holder can't see (another payee's account,
		// say) gets.
		if scope, ok := scopeFrom(data); ok {
			if scope != "" {
				return fmt.Sprintf("The access token for holder %q lacks a scope this needs (%s). Add it to the token.", c.name, scope)
			}
			return fmt.Sprintf("The access token for holder %q lacks a scope this needs. Add it to the token.", c.name)
		}
		return fmt.Sprintf("Starling refused access (HTTP 403): %s.", bodyMessage(status, data))
	case http.StatusTooManyRequests:
		return "Starling is rate limiting requests; try again shortly."
	}
	return fmt.Sprintf("%s failed (HTTP %d): %s.", label, status, bodyMessage(status, data))
}

// scopeFrom reports whether a 403 body is about a missing scope and, if
// Starling names it, which: a scope field, an insufficient_scope error, or a
// message that mentions a scope.
func scopeFrom(data []byte) (string, bool) {
	var b struct {
		Scope            string `json:"scope"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Errors           []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(data, &b) != nil {
		return "", strings.Contains(strings.ToLower(string(data)), "scope")
	}
	if b.Scope != "" {
		return truncate(b.Scope, 100), true
	}
	if strings.Contains(strings.ToLower(b.ErrorDescription), "scope") {
		return truncate(b.ErrorDescription, 100), true
	}
	if strings.EqualFold(b.Error, "insufficient_scope") {
		return "", true
	}
	for _, e := range b.Errors {
		if strings.Contains(strings.ToLower(e.Message), "scope") {
			return truncate(e.Message, 100), true
		}
	}
	return "", false
}

func bodyMessage(status int, data []byte) string {
	var b struct {
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
		Errors           []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if json.Unmarshal(data, &b) == nil {
		var parts []string
		for _, e := range b.Errors {
			parts = append(parts, e.Message)
		}
		if b.ErrorDescription != "" {
			parts = append(parts, b.ErrorDescription)
		} else if b.Error != "" {
			parts = append(parts, b.Error)
		}
		if len(parts) > 0 {
			return truncate(strings.TrimRight(strings.Join(parts, "; "), "."), 300)
		}
		return http.StatusText(status)
	}
	s := strings.TrimSpace(string(data))
	if s == "" || strings.HasPrefix(s, "<") {
		return http.StatusText(status)
	}
	return truncate(s, 300)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
