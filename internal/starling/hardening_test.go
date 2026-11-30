package starling_test

import (
	"context"
	"encoding/json"
	"github.com/mattoddie/starling-mcp/internal/config"
	"github.com/mattoddie/starling-mcp/internal/starling"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNoRedirects(t *testing.T) {
	var reached atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		w.Write([]byte(`{}`))
	}))
	defer other.Close()
	same := httptest.NewServer(nil)
	defer same.Close()
	same.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			http.Redirect(w, r, same.URL+"/elsewhere", http.StatusFound)
			return
		}
		http.Redirect(w, r, other.URL+"/b", http.StatusMovedPermanently)
	})
	c := newClient(same.URL)
	for _, p := range []string{"/a", "/b"} {
		if err := c.Get(context.Background(), p, nil, nil); err == nil {
			t.Errorf("%s: expected an error", p)
		}
	}
	if reached.Load() != 0 {
		t.Errorf("a redirect was followed %d times", reached.Load())
	}
}

func TestResponseCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := []byte(strings.Repeat("a", 1<<20))
		for i := 0; i < 65; i++ {
			w.Write(chunk)
		}
	}))
	defer srv.Close()
	_, _, err := newClient(srv.URL).GetRaw(context.Background(), "/x", nil, "")
	if err == nil || !strings.Contains(err.Error(), "larger than 64 MiB") {
		t.Errorf("oversized: %v", err)
	}
}

func TestTokenNeverInError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		w.Write([]byte(`{"error":"boom ` + r.Header.Get("Authorization") + `"}`))
	}))
	defer srv.Close()
	err := newClient(srv.URL).Get(context.Background(), "/x", nil, nil)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("%v", err)
	}
}

func TestTokenNeverInSuccessBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"echo":"` + testToken + `"}`))
	}))
	defer srv.Close()
	var out map[string]string
	if err := newClient(srv.URL).Get(context.Background(), "/x", nil, &out); err != nil || strings.Contains(out["echo"], testToken) {
		t.Errorf("%v %v", out, err)
	}
}

func TestTokenNeverInConnectionError(t *testing.T) {
	srv := httptest.NewServer(nil)
	url := srv.URL
	srv.Close()
	err := newClient(url).Get(context.Background(), "/x", nil, nil)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Errorf("%v", err)
	}
}

func TestPathValidation(t *testing.T) {
	var reached atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := newClient(srv.URL)
	for _, p := range []string{
		"/api/v2/\x00x", "/api/v2/a\nb", "/api/v2/\x7f", "/api/../x", "/..", "/api/./x",
		"/api/%2e%2e/x", "/api/%2E/x", "/api/a%2Fb", "/api/a%2fb", "/api/%252e", "/api/a?x=1", "/api/a#f",
		"api/v2/accounts", `/api\x`, "",
	} {
		if err := c.Get(context.Background(), p, nil, nil); err == nil {
			t.Errorf("%q was accepted", p)
		}
	}
	if reached.Load() != 0 {
		t.Errorf("%d requests were sent", reached.Load())
	}
	if err := c.Get(context.Background(), "/api/v2/accounts/abc-123/balance", nil, nil); err != nil || reached.Load() != 1 {
		t.Errorf("valid path: %v (%d)", err, reached.Load())
	}
}

// Get and GetRaw take no HTTP method, so the client can only send GET.
func TestOnlyGet(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := newClient(srv.URL)
	if err := c.Get(context.Background(), "/x", nil, nil); err != nil {
		t.Error(err)
	}
	if _, _, err := c.GetRaw(context.Background(), "/y", nil, "text/csv"); err != nil {
		t.Error(err)
	}
	if len(methods) != 2 {
		t.Errorf("recorded %d requests, want 2", len(methods))
	}
	for _, m := range methods {
		if m != http.MethodGet {
			t.Errorf("sent %s", m)
		}
	}
}

func TestGetRawRedactsTextBodies(t *testing.T) {
	for _, ct := range []string{"text/csv", "application/json", "text/plain"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ct)
			w.Write([]byte("a,b\n" + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") + ",2\n"))
		}))
		b, _, err := newClient(srv.URL).GetRaw(context.Background(), "/x", nil, ct)
		srv.Close()
		if err != nil || strings.Contains(string(b), testToken) || !strings.Contains(string(b), "[redacted]") {
			t.Errorf("%s: %q %v", ct, b, err)
		}
	}
}

func TestTokenAcrossTruncationCut(t *testing.T) {
	for name, c := range map[string]struct {
		status int
		body   string
	}{
		"body":  {500, strings.Repeat("x", 290) + testToken},
		"scope": {403, `{"scope":"` + strings.Repeat("x", 90) + testToken + `"}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			w.Write([]byte(c.body))
		}))
		err := newClient(srv.URL).Get(context.Background(), "/x", nil, nil)
		srv.Close()
		if err == nil || strings.Contains(err.Error(), testToken[:8]) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestGetRawRedactsEscapedToken(t *testing.T) {
	tok := `tok-"abc<def&ghijk`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		esc, _ := json.Marshal(tok)
		w.Write([]byte(`{"raw":"` + "see " + tok + `","escaped":` + string(esc) + `}`))
	}))
	defer srv.Close()
	c := starling.New(config.Holder{Name: "jsmith", Token: tok}, config.Starling{APIURL: srv.URL, Timeout: 5 * time.Second})
	b, _, err := c.GetRaw(context.Background(), "/x", nil, "")
	esc, _ := json.Marshal(tok)
	if err != nil || strings.Contains(string(b), tok) || strings.Contains(string(b), string(esc[1:len(esc)-1])) {
		t.Errorf("%q %v", b, err)
	}
}
