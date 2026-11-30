package starling_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mattoddie/starling-mcp/internal/starling"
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
	c.Get(context.Background(), "/x", nil, nil)
	c.GetRaw(context.Background(), "/y", nil, "text/csv")
	for _, m := range methods {
		if m != http.MethodGet {
			t.Errorf("sent %s", m)
		}
	}
	var _ = starling.MaxResponseBytes
}
