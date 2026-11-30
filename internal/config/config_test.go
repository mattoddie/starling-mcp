package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const key = "example-access-token"

func TestDefaults(t *testing.T) {
	cfg, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Transport != "stdio" || cfg.HTTP.Port != 8080 || cfg.HTTP.Host != "127.0.0.1" {
		t.Errorf("transport defaults: %+v %+v", cfg.Transport, cfg.HTTP)
	}
	o := cfg.Starling
	if o.APIURL != "https://api.starlingbank.com" {
		t.Errorf("URL: %s", o.APIURL)
	}
	if o.Timeout != 30*time.Second || len(o.Holders) != 1 || o.Holders[0] != (Holder{"default", key}) {
		t.Errorf("starling: %+v", o)
	}
	if len(cfg.Tools.Toolsets) != len(Toolsets)-len(OptInToolsets) || cfg.Tools.Toolsets["raw"] {
		t.Errorf("tools: %+v", cfg.Tools)
	}
}

// The raw toolset reaches any GraphQL query or REST path, so neither the
// default nor "all" enables it: it must be named.
func TestRawToolsetIsOptIn(t *testing.T) {
	for _, v := range []string{"", "all", "ALL", " all ", "all,"} {
		cfg, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_TOOLSETS": v}))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Tools.Toolsets["raw"] {
			t.Errorf("STARLING_TOOLSETS=%q enables raw", v)
		}
		if !cfg.Tools.Toolsets["accounts"] || !cfg.Tools.Toolsets["spaces"] {
			t.Errorf("STARLING_TOOLSETS=%q: %v", v, cfg.Tools.Toolsets)
		}
	}
	for _, v := range []string{"all,raw", "raw", "accounts, RAW"} {
		cfg, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_TOOLSETS": v}))
		if err != nil {
			t.Fatal(err)
		}
		if !cfg.Tools.Toolsets["raw"] {
			t.Errorf("STARLING_TOOLSETS=%q doesn't enable raw", v)
		}
	}
}

func TestOverrides(t *testing.T) {
	cfg, err := Load(MapEnv(map[string]string{
		"STARLING_ACCESS_TOKEN": key,
		"STARLING_API_URL":      "https://api-sandbox.starlingbank.com/",
		"STARLING_TIMEOUT_MS":   "5000",
		"MCP_TRANSPORT":         "http",
		"MCP_HTTP_PORT":         "9000",
		"MCP_AUTH_TOKEN":        "secret-token-0123456789",
	}))
	if err != nil {
		t.Fatal(err)
	}
	o := cfg.Starling
	if o.APIURL != "https://api-sandbox.starlingbank.com" || o.Timeout != 5*time.Second {
		t.Errorf("starling: %+v", o)
	}
	if cfg.Transport != "http" || cfg.HTTP.Port != 9000 {
		t.Errorf("settings: %+v %+v", cfg.Tools, cfg.HTTP)
	}
}

func TestValidation(t *testing.T) {
	for env, want := range map[string]string{
		"":                                "STARLING_ACCESS_TOKEN is required",
		"MCP_ALLOW_UNAUTHENTICATED=maybe": "must be true or false",
		"MCP_TRANSPORT=sse":               "stdio or http",
		"STARLING_TOOLSETS=bills,nope":    `unknown toolset "nope"`,
		"STARLING_API_URL=ftp://x":        "https://",
		"STARLING_API_URL=http://api.starlingbank.com":  "only allowed for localhost",
		"STARLING_API_URL=https://user@api.example.com": "must not contain a user name",
		"STARLING_TIMEOUT_MS=-1":                        "positive integer",
		"MCP_HTTP_PORT=http":                            "positive integer",
		"STARLING_ACCESS_TOKEN_FILE=/nonexistent":       "STARLING_ACCESS_TOKEN_FILE",
	} {
		m := map[string]string{}
		if env != "" {
			k, v, _ := strings.Cut(env, "=")
			m[k] = v
		}
		if !strings.HasPrefix(env, "STARLING_ACCESS_TOKEN") && env != "" {
			m["STARLING_ACCESS_TOKEN"] = key
		}
		_, err := Load(MapEnv(m))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", env, err, want)
		}
		if err != nil && strings.Contains(err.Error(), key) {
			t.Errorf("%s: error leaks the access token: %v", env, err)
		}
	}
}

func TestToolsetsAndSecretsFromFiles(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "key")
	if err := os.WriteFile(secret, []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(MapEnv(map[string]string{
		"STARLING_TOOLSETS":          " Bills, spaces ",
		"STARLING_ACCESS_TOKEN_FILE": secret,
		"STARLING_ACCESS_TOKEN":      "ignored-when-the-file-is-set",
		"MCP_ALLOWED_HOSTS":          "MCP.example.com, localhost:8080",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Tools.Toolsets) != 2 || !cfg.Tools.Toolsets["bills"] || !cfg.Tools.Toolsets["spaces"] {
		t.Errorf("toolsets: %v", cfg.Tools.Toolsets)
	}
	if cfg.Starling.Holders[0].Token != key {
		t.Errorf("key from file: %q", cfg.Starling.Holders[0].Token)
	}
	if strings.Join(cfg.HTTP.AllowedHosts, ",") != "mcp.example.com,localhost:8080" {
		t.Errorf("allowed hosts: %v", cfg.HTTP.AllowedHosts)
	}
}

func TestHTTPNeedsAuthToken(t *testing.T) {
	base := map[string]string{"STARLING_ACCESS_TOKEN": key, "MCP_TRANSPORT": "http"}
	if _, err := Load(MapEnv(base)); err == nil || !strings.Contains(err.Error(), "MCP_AUTH_TOKEN is required") {
		t.Fatalf("http without a token: got %v", err)
	}
	base["MCP_ALLOW_UNAUTHENTICATED"] = "true"
	base["MCP_ALLOWED_HOSTS"] = "localhost"
	if _, err := Load(MapEnv(base)); err != nil {
		t.Fatalf("explicit opt-out: %v", err)
	}
	delete(base, "MCP_ALLOW_UNAUTHENTICATED")
	delete(base, "MCP_ALLOWED_HOSTS")
	base["MCP_AUTH_TOKEN"] = "secret-token-0123456789"
	if _, err := Load(MapEnv(base)); err != nil {
		t.Fatalf("with a token: %v", err)
	}
}

func TestHTTPTokenAndUnauthenticatedRules(t *testing.T) {
	load := func(kv ...string) error {
		m := map[string]string{"STARLING_ACCESS_TOKEN": key, "MCP_TRANSPORT": "http"}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		_, err := Load(MapEnv(m))
		return err
	}
	if err := load("MCP_AUTH_TOKEN", "short"); err == nil || !strings.Contains(err.Error(), "at least 16 characters") {
		t.Errorf("short token: %v", err)
	}
	if err := load("MCP_AUTH_TOKEN", "fifteen-chars-x"); err == nil {
		t.Error("15-character token accepted")
	}
	if err := load("MCP_AUTH_TOKEN", "sixteen-chars-xx"); err != nil {
		t.Errorf("16-character token: %v", err)
	}
	// Short tokens don't matter for stdio, where the token isn't used.
	if err := load("MCP_TRANSPORT", "stdio", "MCP_AUTH_TOKEN", "x"); err != nil {
		t.Errorf("stdio: %v", err)
	}
	if err := load("MCP_ALLOW_UNAUTHENTICATED", "true"); err == nil || !strings.Contains(err.Error(), "MCP_ALLOWED_HOSTS") {
		t.Errorf("unauthenticated without an allow-list: %v", err)
	}
	cfg, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "MCP_TRANSPORT": "http", "MCP_ALLOW_UNAUTHENTICATED": "true", "MCP_ALLOWED_HOSTS": "localhost"}))
	if err != nil || !cfg.HTTP.AllowUnauthenticated {
		t.Errorf("unauthenticated with an allow-list: %v", err)
	}
}

func TestHealthcheckURL(t *testing.T) {
	for env, want := range map[string]string{
		"":                          "http://127.0.0.1:8080/health",
		"MCP_TRANSPORT=stdio":       "",
		"MCP_HTTP_HOST=0.0.0.0":     "http://127.0.0.1:8080/health",
		"MCP_HTTP_HOST=::":          "http://127.0.0.1:8080/health",
		"MCP_HTTP_HOST=192.168.1.5": "http://192.168.1.5:8080/health",
		"MCP_HTTP_HOST=::1":         "http://[::1]:8080/health",
		"MCP_HTTP_HOST=[fd00::5]":   "http://[fd00::5]:8080/health",
		"MCP_HTTP_PORT=9090":        "http://127.0.0.1:9090/health",
	} {
		m := map[string]string{}
		if env != "" {
			k, v, _ := strings.Cut(env, "=")
			m[k] = v
		}
		got, err := HealthcheckURL(MapEnv(m))
		if err != nil || got != want {
			t.Errorf("%s: %q %v, want %q", env, got, err, want)
		}
	}
	if _, err := HealthcheckURL(MapEnv(map[string]string{"MCP_HTTP_PORT": "x"})); err == nil {
		t.Error("bad port accepted")
	}
}

func TestLoopbackURLsMayUseHTTP(t *testing.T) {
	for _, u := range []string{"http://localhost:8000", "http://127.0.0.1:8000", "http://[::1]:8000", "https://api.example.com"} {
		if _, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_API_URL": u})); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	_, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_API_URL": "https://user:" + "hunter2" + "@api.example.com"}))
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("userinfo: %v", err)
	}
}

// Claude Desktop passes an MCP Bundle setting the user left empty as the
// literal ${user_config.<key>} on some versions. That, and an empty value, mean unset.
func TestBundlePlaceholdersAreUnset(t *testing.T) {
	m := map[string]string{"STARLING_ACCESS_TOKEN": key}
	for _, name := range []string{"STARLING_TOOLSETS", "STARLING_AUDIT_LOG", "STARLING_TIMEOUT_MS", "STARLING_ACCESS_TOKEN_FILE"} {
		m[name] = "${user_config." + strings.ToLower(name) + "}"
	}
	cfg, err := Load(MapEnv(m))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tools.AuditLog != "" || len(cfg.Tools.Toolsets) != len(Toolsets)-len(OptInToolsets) || cfg.Starling.Timeout != 30*time.Second || cfg.Starling.Holders[0].Token != key {
		t.Errorf("placeholders were used as values: %+v", cfg.Tools)
	}
	m["STARLING_ACCESS_TOKEN"] = "${user_config.access_token}"
	if _, err := Load(MapEnv(m)); err == nil || !strings.Contains(err.Error(), "STARLING_ACCESS_TOKEN is required") {
		t.Errorf("placeholder API key: %v", err)
	}
	// Only a whole placeholder is treated as unset.
	_, err = Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_TOOLSETS": "x${user_config.toolsets}"}))
	if err == nil {
		t.Error("a partial placeholder was treated as unset")
	}
}

func TestAuditLog(t *testing.T) {
	load := func(v string) (*Config, error) {
		return Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_AUDIT_LOG": v}))
	}
	if cfg, err := load(""); err != nil || cfg.Tools.AuditLog != "" {
		t.Errorf("off by default: %v %q", err, cfg.Tools.AuditLog)
	}
	if cfg, err := load("stderr"); err != nil || cfg.Tools.AuditLog != AuditLogStderr {
		t.Errorf("stderr: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "audit.jsonl")
	if cfg, err := load(path); err != nil || cfg.Tools.AuditLog != path {
		t.Errorf("path: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != AuditLogMode {
		t.Errorf("file mode: %v %v", info, err)
	}
	_, err := load(filepath.Join(dir, "missing", "audit.jsonl"))
	if err == nil || !strings.Contains(err.Error(), "STARLING_AUDIT_LOG: cannot write to") || !strings.Contains(err.Error(), "no such file or directory") {
		t.Errorf("missing directory: %v", err)
	}
	if _, err := load(dir); err == nil {
		t.Error("a directory was accepted")
	}
}

func TestLoadHolders(t *testing.T) {
	cfg, err := Load(MapEnv(map[string]string{
		"STARLING_ACCESS_TOKEN_BUSINESS": "b-token",
		"STARLING_ACCESS_TOKEN":          "a-token",
		"STARLING_ACCESS_TOKEN_AAA":      "c-token",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := []Holder{{"default", "a-token"}, {"aaa", "c-token"}, {"business", "b-token"}}
	if !reflect.DeepEqual(cfg.Starling.Holders, want) {
		t.Errorf("holders: %+v, want %+v", cfg.Starling.Holders, want)
	}
}

func TestLoadHoldersFromFileAndOnlyNamed(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "biz")
	if err := os.WriteFile(secret, []byte("b-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN_BUSINESS_FILE": secret}))
	if err != nil || !reflect.DeepEqual(cfg.Starling.Holders, []Holder{{"business", "b-token"}}) {
		t.Errorf("%+v %v", cfg, err)
	}
}

func TestHolderNameRules(t *testing.T) {
	for env, want := range map[string]string{
		"STARLING_ACCESS_TOKEN_BAD-NAME":                   "holder name",
		"STARLING_ACCESS_TOKEN_" + strings.Repeat("X", 33): "holder name",
		"STARLING_ACCESS_TOKEN_DEFAULT":                    "reserved",
	} {
		k, _, _ := strings.Cut(env, "=")
		_, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, k: "x"}))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", env, err, want)
		}
	}
}

func TestLoadRequiresToken(t *testing.T) {
	_, err := Load(MapEnv(map[string]string{}))
	if err == nil || !strings.Contains(err.Error(), "STARLING_ACCESS_TOKEN") {
		t.Errorf("got %v", err)
	}
}

func TestAccountMatches(t *testing.T) {
	cfg, err := Load(MapEnv(map[string]string{
		"STARLING_ACCESS_TOKEN":     key,
		"STARLING_OWN_ACCOUNTS":     "Smith Consulting Ltd, 04-00-04/12345678 , ISA",
		"STARLING_COMPANY_ACCOUNTS": "04 00 04 / 1234",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := []AccountMatch{{Name: "Smith Consulting Ltd"}, {SortCode: "040004", AccountNumber: "12345678"}, {Name: "ISA"}}
	if !reflect.DeepEqual(cfg.Starling.OwnAccounts, want) {
		t.Errorf("own: %+v", cfg.Starling.OwnAccounts)
	}
	// Not a sort code/account number, so it is a name.
	if len(cfg.Starling.CompanyAccounts) != 1 || cfg.Starling.CompanyAccounts[0].Name != "04 00 04 / 1234" {
		t.Errorf("company: %+v", cfg.Starling.CompanyAccounts)
	}
	cfg, _ = Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_OWN_ACCOUNTS": "123456 / 87654321"}))
	if got := cfg.Starling.OwnAccounts; len(got) != 1 || got[0].SortCode != "123456" || got[0].AccountNumber != "87654321" {
		t.Errorf("undashed: %+v", got)
	}
}

func TestYearEnd(t *testing.T) {
	cfg, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_YEAR_END": "03-31"}))
	if err != nil || cfg.Starling.YearEnd != (MonthDay{3, 31}) {
		t.Errorf("%+v %v", cfg.Starling.YearEnd, err)
	}
	cfg, _ = Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key}))
	if !cfg.Starling.YearEnd.IsZero() {
		t.Errorf("unset: %+v", cfg.Starling.YearEnd)
	}
	for _, v := range []string{"02-30", "13-01", "3-31", "garbage"} {
		_, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_YEAR_END": v}))
		if err == nil || !strings.Contains(err.Error(), "STARLING_YEAR_END") {
			t.Errorf("%q: %v", v, err)
		}
	}
}

func TestAPIURLRules(t *testing.T) {
	for url, ok := range map[string]bool{
		"http://example.com":        false,
		"http://127.0.0.1:9000":     true,
		"https://u:p@example.com":   false,
		"https://api.example.com/x": true,
	} {
		_, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_API_URL": url}))
		if (err == nil) != ok {
			t.Errorf("%s: %v", url, err)
		}
	}
}

func TestIdentifiersAndCache(t *testing.T) {
	cfg, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key}))
	if err != nil || cfg.Starling.ShowIdentifiers || cfg.Starling.CacheTTL != 300*time.Second {
		t.Errorf("defaults: %+v %v", cfg.Starling, err)
	}
	cfg, err = Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_SHOW_IDENTIFIERS": "true", "STARLING_CACHE_SECONDS": "60"}))
	if err != nil || !cfg.Starling.ShowIdentifiers || cfg.Starling.CacheTTL != time.Minute {
		t.Errorf("set: %+v %v", cfg.Starling, err)
	}
	if _, err := Load(MapEnv(map[string]string{"STARLING_ACCESS_TOKEN": key, "STARLING_CACHE_SECONDS": "0"})); err == nil {
		t.Error("zero cache accepted")
	}
}
