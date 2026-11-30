package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode/utf8"
)

// maxRawBytes caps the body returned by starling_rest_get.
const maxRawBytes = 1 << 20

type restIn struct {
	HolderOnly
	Path  string            `json:"path" jsonschema:"Path starting /api/v2/, for example /api/v2/accounts"`
	Query map[string]string `json:"query,omitempty" jsonschema:"Query string parameters, for example {\"changesSince\": \"2026-10-01T00:00:00.000Z\"}"`
}

func registerRaw(c *Context) {
	add(c, Def{Toolset: "raw", Name: "starling_rest_get", Title: "Raw Starling GET", Idempotent: true, Gate: Read,
		Description: "Send a GET request to any Starling API path starting /api/v2/, for anything the other tools don't cover. Read-only: only GET is possible. The access token is removed from the response, which is cut at 1 MiB.",
		Audit:       func(any) bool { return true }},
		func(ctx context.Context, in restIn) (any, error) {
			h, err := c.Holders.Get(in.Holder)
			if err != nil {
				return nil, err
			}
			if !strings.HasPrefix(in.Path, "/api/v2/") || len(in.Path) == len("/api/v2/") {
				return nil, errors.New("path must start with /api/v2/ and name an endpoint")
			}
			q := url.Values{}
			for k, v := range in.Query {
				q.Set(k, v)
			}
			body, ct, err := h.Client().GetRaw(ctx, in.Path, q, "application/json")
			if err != nil {
				return nil, err
			}
			out := map[string]any{"holder": h.Name, "path": in.Path, "contentType": ct}
			if !utf8.Valid(body) {
				out["note"] = fmt.Sprintf("the response is binary (%d bytes) and is not shown", len(body))
				return out, nil
			}
			// The client redacts text types only; anything shown here is redacted whatever its type.
			body = []byte(c.Holders.Redact(string(h.Client().RedactBody(body))))
			if len(body) > maxRawBytes {
				cut := body[:maxRawBytes]
				for !utf8.Valid(cut) {
					cut = cut[:len(cut)-1]
				}
				out["body"] = string(cut)
				out["note"] = fmt.Sprintf("the response was cut at %d bytes of %d", len(cut), len(body))
				return out, nil
			}
			var v any
			dec := json.NewDecoder(bytes.NewReader(body))
			dec.UseNumber()
			if dec.Decode(&v) == nil && !dec.More() {
				out["body"] = v
			} else {
				out["body"] = string(body)
			}
			return out, nil
		})
}
