// Package config reads starling-mcp's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Toolsets are groups of tools that can be switched on and off with STARLING_TOOLSETS.
var Toolsets = []string{"accounts", "transactions", "insights", "bills", "spaces", "raw"}

// OptInToolsets are left out of "all" (and so of the default) and must be listed
// by name. The raw tool sends any GET path, reaching data the curated tools
// don't expose, so it is never enabled without being asked for.
var OptInToolsets = map[string]bool{"raw": true}

// Starling holds the API settings. Task-specific settings (holders, own accounts and so on) are added with the client.
type Starling struct {
	// AccessToken is the personal access token. Never log or return it.
	AccessToken string
	// APIURL is the API base URL without a trailing slash, e.g. https://api.starlingbank.com.
	APIURL  string
	Timeout time.Duration
}

// Tools controls which tools are registered.
type Tools struct {
	Toolsets map[string]bool
	// AuditLog is where calls of tools that are audited are logged
	// (STARLING_AUDIT_LOG): a file path, AuditLogStderr, or "" for no log.
	AuditLog string
}

// AuditLogStderr is the STARLING_AUDIT_LOG value that writes the audit log to standard error.
const AuditLogStderr = "stderr"

// AllTools enables every tool, for documentation and tests.
func AllTools() Tools {
	t := Tools{Toolsets: map[string]bool{}}
	for _, ts := range Toolsets {
		t.Toolsets[ts] = true
	}
	return t
}

// HTTP holds the Streamable HTTP transport settings.
type HTTP struct {
	Host         string
	Port         int
	AuthToken    string
	AllowedHosts []string
	// AllowUnauthenticated serves /mcp without a bearer token (MCP_ALLOW_UNAUTHENTICATED).
	AllowUnauthenticated bool
}

// MinAuthTokenLength is the shortest MCP_AUTH_TOKEN accepted.
const MinAuthTokenLength = 16

// Config is the whole configuration.
type Config struct {
	Starling  Starling
	Tools     Tools
	Transport string // "stdio" or "http"
	HTTP      HTTP
}

// Env looks up a variable; os.LookupEnv in production, a map in tests.
type Env func(string) (string, bool)

// MapEnv adapts a map for tests.
func MapEnv(m map[string]string) Env {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

// placeholder matches a ${user_config.<key>} reference that an MCP Bundle host
// such as Claude Desktop passed through unchanged because the user left an
// optional setting empty. It means "not set", not a value.
var placeholder = regexp.MustCompile(`^\$\{user_config\.[^}]*\}$`)

// lookup returns a trimmed variable, or "" when it is unset, blank or an
// unsubstituted bundle placeholder.
func lookup(env Env, name string) string {
	v, _ := env(name)
	v = strings.TrimSpace(v)
	if placeholder.MatchString(v) {
		return ""
	}
	return v
}

// read returns a trimmed variable (empty when unset, blank or an unfilled
// bundle placeholder), honouring the <NAME>_FILE convention for Docker secrets.
func read(env Env, name string) (string, error) {
	if file := lookup(env, name+"_FILE"); file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("could not read %s_FILE (%s): %w", name, file, err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	return lookup(env, name), nil
}

func boolValue(name, v string, fallback bool) (bool, error) {
	if v == "" {
		return fallback, nil
	}
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("%s must be true or false, got %q", name, v)
}

func positiveInt(name, v string, fallback int) (int, error) {
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer, got %q", name, v)
	}
	return n, nil
}

func checkURL(name, v string) (string, error) {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%s is not a valid URL: %s", name, v)
	}
	if u.User != nil {
		return "", fmt.Errorf("%s must not contain a user name or password; the access token is set with STARLING_ACCESS_TOKEN", name)
	}
	// The access token must not cross the internet in cleartext; plain
	// http is only for a local mock or proxy.
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return "", fmt.Errorf("%s must use https:// (http:// is only allowed for localhost), got %s", name, v)
	}
	return strings.TrimRight(v, "/"), nil
}

// isLoopback reports whether a URL host name is localhost or a loopback address.
func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Load builds the configuration from the environment.
func Load(env Env) (*Config, error) {
	var firstErr error
	get := func(name string) string {
		v, err := read(env, name)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		return v
	}
	or := func(v, fallback string) string {
		if v == "" {
			return fallback
		}
		return v
	}

	cfg := &Config{Transport: or(get("MCP_TRANSPORT"), "stdio")}
	if cfg.Transport != "stdio" && cfg.Transport != "http" {
		return nil, fmt.Errorf("MCP_TRANSPORT must be stdio or http, got %q", cfg.Transport)
	}

	var err error
	t := &cfg.Tools
	t.Toolsets = map[string]bool{}
	for _, name := range strings.Split(or(get("STARLING_TOOLSETS"), "all"), ",") {
		name = strings.ToLower(strings.TrimSpace(name))
		switch {
		case name == "":
		case name == "all":
			for _, ts := range Toolsets {
				if !OptInToolsets[ts] {
					t.Toolsets[ts] = true
				}
			}
		case contains(Toolsets, name):
			t.Toolsets[name] = true
		default:
			return nil, fmt.Errorf("unknown toolset %q in STARLING_TOOLSETS; valid: all (every toolset except raw), %s", name, strings.Join(Toolsets, ", "))
		}
	}

	t.AuditLog = get("STARLING_AUDIT_LOG")
	if err := CheckAuditLog(t.AuditLog); err != nil {
		return nil, err
	}

	o := &cfg.Starling
	o.AccessToken = get("STARLING_ACCESS_TOKEN")
	if firstErr != nil {
		return nil, firstErr
	}
	if o.AccessToken == "" {
		return nil, fmt.Errorf("STARLING_ACCESS_TOKEN is required: create a personal access token at https://developer.starlingbank.com/personal/list")
	}
	if o.APIURL, err = checkURL("STARLING_API_URL", or(get("STARLING_API_URL"), "https://api.starlingbank.com")); err != nil {
		return nil, err
	}
	ms, err := positiveInt("STARLING_TIMEOUT_MS", get("STARLING_TIMEOUT_MS"), 30000)
	if err != nil {
		return nil, err
	}
	o.Timeout = time.Duration(ms) * time.Millisecond

	h := &cfg.HTTP
	h.Host = or(get("MCP_HTTP_HOST"), "127.0.0.1")
	if h.Port, err = positiveInt("MCP_HTTP_PORT", get("MCP_HTTP_PORT"), 8080); err != nil {
		return nil, err
	}
	h.AuthToken = get("MCP_AUTH_TOKEN")
	for _, host := range strings.Split(get("MCP_ALLOWED_HOSTS"), ",") {
		if host = strings.TrimSpace(host); host != "" {
			h.AllowedHosts = append(h.AllowedHosts, strings.ToLower(host))
		}
	}
	if h.AllowUnauthenticated, err = boolValue("MCP_ALLOW_UNAUTHENTICATED", get("MCP_ALLOW_UNAUTHENTICATED"), false); err != nil {
		return nil, err
	}
	if firstErr != nil {
		return nil, firstErr
	}
	if cfg.Transport == "http" {
		switch {
		// An HTTP server without a token would hand every enabled tool to anyone who can reach the port.
		case h.AuthToken == "" && !h.AllowUnauthenticated:
			return nil, errors.New("MCP_AUTH_TOKEN is required for the http transport (generate one with: openssl rand -hex 32); set MCP_ALLOW_UNAUTHENTICATED=true only behind something else that authenticates")
		case h.AuthToken != "" && len(h.AuthToken) < MinAuthTokenLength:
			return nil, fmt.Errorf("MCP_AUTH_TOKEN must be at least %d characters (generate one with: openssl rand -hex 32)", MinAuthTokenLength)
		// Without a token, the Host and Origin checks are all that stop a web page
		// from reaching the server through DNS rebinding.
		case h.AuthToken == "" && len(h.AllowedHosts) == 0:
			return nil, errors.New("MCP_ALLOW_UNAUTHENTICATED=true needs MCP_ALLOWED_HOSTS: without a token, the Host and Origin allow-list is what stops web pages reaching the server through DNS rebinding. List the host names clients use, such as starling-mcp.example.com,localhost")
		}
	}
	return cfg, nil
}

// HealthcheckURL is the /health URL the healthcheck command checks, or "" for stdio.
// It connects to MCP_HTTP_HOST, or to loopback when the server listens on every address.
func HealthcheckURL(env Env) (string, error) {
	transport, err := read(env, "MCP_TRANSPORT")
	if err != nil || transport == "stdio" {
		return "", err
	}
	host, err := read(env, "MCP_HTTP_HOST")
	if err != nil {
		return "", err
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	p, err := read(env, "MCP_HTTP_PORT")
	if err != nil {
		return "", err
	}
	port, err := positiveInt("MCP_HTTP_PORT", p, 8080)
	if err != nil {
		return "", err
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + "/health", nil
}

// AuditLogMode is the permission an audit log file is created with: only the
// server's user can read it, since it records what was changed and when.
const AuditLogMode = 0o600

// OpenAuditLog opens an audit log file for appending, creating it if needed.
func OpenAuditLog(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, AuditLogMode)
}

// CheckAuditLog checks that STARLING_AUDIT_LOG can be written, so a mistake is
// reported at startup rather than on the first write.
func CheckAuditLog(path string) error {
	if path == "" || path == AuditLogStderr {
		return nil
	}
	f, err := OpenAuditLog(path)
	if err != nil {
		var perr *os.PathError
		if errors.As(err, &perr) {
			err = perr.Err
		}
		return fmt.Errorf("STARLING_AUDIT_LOG: cannot write to %s: %v. Its directory must exist and be writable by the server (in Docker, mount a writable directory; the image runs as UID 65532)", path, err)
	}
	return f.Close()
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
