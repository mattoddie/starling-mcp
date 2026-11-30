package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mattoddie/starling-mcp/internal/config"
)

type rawArgs struct {
	Path string         `json:"path" jsonschema:"The path"`
	Body map[string]any `json:"body,omitempty" jsonschema:"Extra values"`
}

func readAudit(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var e map[string]any
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("bad audit line %q: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

func get(m map[string]any, keys ...string) any {
	var v any = m
	for _, k := range keys {
		mm, _ := v.(map[string]any)
		v = mm[k]
	}
	return v
}

const testToken = "not-a-real-token"

func TestAuditLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	scrub := func(s string) string { return strings.ReplaceAll(s, testToken, "[redacted]") }
	c := testContext(config.AllTools(), newAuditLog(path, scrub))
	handler := func(_ context.Context, in rawArgs) (any, error) {
		if in.Path == "/bad" {
			return nil, errors.New("not found")
		}
		return map[string]bool{"ok": true}, nil
	}
	add(c, Def{Toolset: "raw", Name: "starling_audited", Title: "Audited", Description: "Audited.", Gate: Read, Audit: func(any) bool { return true }}, handler)
	add(c, Def{Toolset: "raw", Name: "starling_quiet", Title: "Quiet", Description: "Not audited.", Gate: Read}, handler)
	session := connect(t, c.Server)
	call := func(name string, args map[string]any) {
		t.Helper()
		if _, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args}); err != nil {
			t.Fatal(err)
		}
	}

	// Tools that don't ask for it aren't logged.
	call("starling_quiet", map[string]any{"path": "/a"})
	if got := readAudit(t, path); len(got) != 0 {
		t.Fatalf("unaudited calls were logged: %v", got)
	}

	call("starling_audited", map[string]any{"path": "/a"})
	call("starling_audited", map[string]any{"path": "/bad"})
	call("starling_audited", map[string]any{"path": "/a", "body": map[string]any{"password": "hunter2", "id": "x"}})
	got := readAudit(t, path)
	if len(got) != 3 {
		t.Fatalf("want 3 entries, got %d: %v", len(got), got)
	}
	if got[0]["tool"] != "starling_audited" || got[0]["outcome"] != "ok" || get(got[0], "arguments", "path") != "/a" || got[0]["time"] == "" {
		t.Errorf("ok call: %v", got[0])
	}
	if got[1]["outcome"] != "error" || got[1]["error"] != "not found" {
		t.Errorf("failed call: %v", got[1])
	}
	if get(got[2], "arguments", "body", "password") != "[redacted]" || get(got[2], "arguments", "body", "id") != "x" {
		t.Errorf("secret keys: %v", got[2])
	}
	data, _ := os.ReadFile(path)
	if bytes.Contains(data, []byte("hunter2")) {
		t.Error("a secret reached the audit log")
	}
	// A literal token in a value, under no secret-looking key, is masked too.
	call("starling_audited", map[string]any{"path": "/a?x=" + testToken})
	data, _ = os.ReadFile(path)
	if bytes.Contains(data, []byte(testToken)) || !bytes.Contains(data, []byte("/a?x=[redacted]")) {
		t.Errorf("the token reached the audit log: %s", data)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != config.AuditLogMode {
		t.Errorf("mode: %v %v", info, err)
	}

	// The log is reopened for each entry, so a rotated file is recreated.
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	call("starling_audited", map[string]any{"path": "/a"})
	if got := readAudit(t, path); len(got) != 1 {
		t.Errorf("after rotation: %v", got)
	}
}

func TestAuditLogStderrAndFailures(t *testing.T) {
	var buf bytes.Buffer
	l := newAuditLog(config.AuditLogStderr, nil)
	l.stderr = &buf
	l.record("starling_rest_get", rawArgs{Path: "/api/v2/x"}, errors.New("nope"))
	line := strings.TrimSpace(buf.String())
	if !strings.HasPrefix(line, `{"time":"`) || !strings.Contains(line, `"tool":"starling_rest_get"`) || !strings.HasSuffix(line, `"outcome":"error","error":"nope"}`) {
		t.Errorf("stderr line: %s", line)
	}
	if newAuditLog("", nil) != nil {
		t.Error("an empty target made a log")
	}
	// A log that can't be written doesn't fail the call.
	bad := newAuditLog(filepath.Join(t.TempDir(), "gone", "audit.jsonl"), nil)
	bad.record("starling_rest_get", nil, nil)
}
