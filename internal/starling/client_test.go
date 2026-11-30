package starling_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/starling"
)

const testToken = "tok-abcdefghijklmnop"

func newClient(url string) *starling.Client {
	return starling.New(config.Holder{Name: "jsmith", Token: testToken}, config.Starling{APIURL: url, Timeout: 5 * time.Second})
}

func TestGetSendsBearer(t *testing.T) {
	var auth, method, accept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth, method, accept = r.Header.Get("Authorization"), r.Method, r.Header.Get("Accept")
		if r.URL.Query().Get("x") != "1" {
			t.Errorf("query: %s", r.URL.RawQuery)
		}
		w.Write([]byte(`{"a":1}`))
	}))
	defer srv.Close()
	var out map[string]any
	if err := newClient(srv.URL).Get(context.Background(), "/api/v2/accounts", url.Values{"x": {"1"}}, &out); err != nil {
		t.Fatal(err)
	}
	if auth != "Bearer "+testToken || method != "GET" || accept != "application/json" || out["a"] == nil {
		t.Errorf("auth=%q method=%q accept=%q out=%v", auth, method, accept, out)
	}
}

func TestGetRawReturnsContentType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/pdf" {
			t.Errorf("accept %q", r.Header.Get("Accept"))
		}
		w.Header().Set("Content-Type", "application/pdf")
		w.Write([]byte("%PDF-1.4"))
	}))
	defer srv.Close()
	b, ct, err := newClient(srv.URL).GetRaw(context.Background(), "/x", nil, "application/pdf")
	if err != nil || string(b) != "%PDF-1.4" || ct != "application/pdf" {
		t.Errorf("%q %q %v", b, ct, err)
	}
}

func TestGet401Message(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer srv.Close()
	err := newClient(srv.URL).Get(context.Background(), "/x", nil, nil)
	want := `Starling rejected the access token for holder "jsmith": it may have expired or been revoked. Make a new one at developer.starlingbank.com.`
	if err == nil || err.Error() != want {
		t.Errorf("%v", err)
	}
	if e, ok := err.(*starling.Error); !ok || e.Status != 401 {
		t.Errorf("%T", err)
	}
}

func TestGet403Scope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		w.Write([]byte(`{"error":"access_denied","scope":"transaction:read"}`))
	}))
	defer srv.Close()
	err := newClient(srv.URL).Get(context.Background(), "/x", nil, nil)
	want := `The access token for holder "jsmith" lacks a scope this needs (transaction:read). Add it to the token.`
	if err == nil || err.Error() != want {
		t.Errorf("%v", err)
	}
}

func TestGet403NotAScope(t *testing.T) {
	for body, want := range map[string]string{
		`{"error":"UNAUTHORISED","error_description":"Unauthorised API Access: requested access to PayeeAccountUid 0000aaaa-0000-4000-8000-000000000001"}`: `Starling refused access (HTTP 403): Unauthorised API Access: requested access to PayeeAccountUid 0000aaaa-0000-4000-8000-000000000001.`,
		`Forbidden ` + testToken:         `Starling refused access (HTTP 403): Forbidden [redacted].`,
		``:                               `Starling refused access (HTTP 403): Forbidden.`,
		`{"error":"insufficient_scope"}`: `The access token for holder "jsmith" lacks a scope this needs. Add it to the token.`,
		`{"errors":[{"message":"Token is missing scope savings-goal:read"}]}`: `The access token for holder "jsmith" lacks a scope this needs (Token is missing scope savings-goal:read). Add it to the token.`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(403)
			w.Write([]byte(body))
		}))
		err := newClient(srv.URL).Get(context.Background(), "/x", nil, nil)
		srv.Close()
		if err == nil || err.Error() != want {
			t.Errorf("body %q:\n got %v\nwant %s", body, err, want)
		}
	}
}

func TestGet429Retries(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) <= 2 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	var out map[string]any
	if err := newClient(srv.URL).Get(context.Background(), "/x", nil, &out); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 3 {
		t.Errorf("%d requests", n.Load())
	}
}

func TestGet429GivesUp(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(429)
	}))
	defer srv.Close()
	err := newClient(srv.URL).Get(context.Background(), "/x", nil, nil)
	if err == nil || err.Error() != "Starling is rate limiting requests; try again shortly." || n.Load() != 4 {
		t.Errorf("%v after %d requests", err, n.Load())
	}
}

func TestRedact(t *testing.T) {
	got := newClient("http://x").Redact("bad " + testToken + " here")
	if strings.Contains(got, testToken) {
		t.Error(got)
	}
}
