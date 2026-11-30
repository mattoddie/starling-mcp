// Package config reads starling-mcp's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Toolsets are groups of tools that can be switched on and off with STARLING_TOOLSETS.
var Toolsets = []string{"accounts", "transactions", "insights", "bills", "spaces", "raw"}

// OptInToolsets are left out of "all" (and so of the default) and must be listed
// by name. The raw tool sends any GET path, reaching data the curated tools
// don't expose, so it is never enabled without being asked for.
var OptInToolsets = []string{"raw"}

// DefaultHolder is the holder name for STARLING_ACCESS_TOKEN.
const DefaultHolder = "default"

// Holder is one account holder's personal access token.
type Holder struct {
	Name string
	// Token is the personal access token. Never log or return it.
	Token string
}

// AccountMatch identifies an account by display name, or by sort code and
// account number (digits only, no dashes). Exactly one form is set.
type AccountMatch struct {
	Name          string
	SortCode      string
	AccountNumber string
}

// MonthDay is a day of the year without a year, e.g. a financial year end.
type MonthDay struct {
	Month time.Month
	Day   int
}

// IsZero reports whether the date is unset.
func (m MonthDay) IsZero() bool { return m.Month == 0 }

// Starling holds the API settings.
type Starling struct {
	// Holders are the access tokens: default first, then the others sorted by name.
	Holders []Holder
	// APIURL is the API base URL without a trailing slash, e.g. https://api.starlingbank.com.
	APIURL  string
	Timeout time.Duration
	// ShowIdentifiers includes sort codes and account numbers in output (STARLING_SHOW_IDENTIFIERS).
	ShowIdentifiers bool
	// OwnAccounts are accounts that belong to the user, so transfers to them aren't spending (STARLING_OWN_ACCOUNTS).
	OwnAccounts []AccountMatch
	// CompanyAccounts are the user's company's accounts (STARLING_COMPANY_ACCOUNTS).
	CompanyAccounts []AccountMatch
	// YearEnd is the last day of the company's accounting year (STARLING_YEAR_END, MM-DD); zero when unset.
	YearEnd MonthDay
	// CacheTTL is how long API responses are cached (STARLING_CACHE_SECONDS).
	CacheTTL time.Duration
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

// Env looks up variables and lists their names (the latter finds the
// STARLING_ACCESS_TOKEN_<NAME> holders). OSEnv in production, MapEnv in tests.
type Env struct {
	Lookup func(string) (string, bool)
	Names  func() []string
}

// OSEnv reads the process environment.
func OSEnv() Env {
	return Env{
		Lookup: os.LookupEnv,
		Names: func() []string {
			var names []string
			for _, kv := range os.Environ() {
				if k, _, ok := strings.Cut(kv, "="); ok {
					names = append(names, k)
				}
			}
			return names
		},
	}
}

// MapEnv adapts a map for tests.
func MapEnv(m map[string]string) Env {
	return Env{
		Lookup: func(k string) (string, bool) { v, ok := m[k]; return v, ok },
		Names: func() []string {
			names := make([]string, 0, len(m))
			for k := range m {
				names = append(names, k)
			}
			return names
		},
	}
}

// placeholder matches a ${user_config.<key>} reference that an MCP Bundle host
// such as Claude Desktop passed through unchanged because the user left an
// optional setting empty. It means "not set", not a value.
var placeholder = regexp.MustCompile(`^\$\{user_config\.[^}]*\}$`)

// lookup returns a trimmed variable, or "" when it is unset, blank or an
// unsubstituted bundle placeholder.
func lookup(env Env, name string) string {
	v, _ := env.Lookup(name)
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

func parseYearEnd(v string) (MonthDay, error) {
	if v == "" {
		return MonthDay{}, nil
	}
	// 2000 is a leap year, so 02-29 is accepted.
	t, err := time.Parse("01-02 2006", v+" 2000")
	if err != nil || len(v) != 5 {
		return MonthDay{}, fmt.Errorf("STARLING_YEAR_END must be a date as MM-DD, such as 04-05, got %q", v)
	}
	return MonthDay{t.Month(), t.Day()}, nil
}

var sortCodeAccount = regexp.MustCompile(`^(\d{2})-?(\d{2})-?(\d{2})\s*/\s*(\d{8})$`)

// parseAccountMatches reads a comma-separated list of account names and
// "sort code / account number" pairs.
func parseAccountMatches(v string) []AccountMatch {
	var out []AccountMatch
	for _, entry := range strings.Split(v, ",") {
		entry = strings.TrimSpace(entry)
		switch m := sortCodeAccount.FindStringSubmatch(entry); {
		case entry == "":
		case m != nil:
			out = append(out, AccountMatch{SortCode: m[1] + m[2] + m[3], AccountNumber: m[4]})
		default:
			out = append(out, AccountMatch{Name: entry})
		}
	}
	return out
}

const holderPrefix = "STARLING_ACCESS_TOKEN_"

var holderName = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

// loadHolders collects STARLING_ACCESS_TOKEN (holder "default") and every
// STARLING_ACCESS_TOKEN_<NAME> (or its _FILE form).
func loadHolders(env Env, get func(string) string) ([]Holder, error) {
	var holders []Holder
	if tok := get("STARLING_ACCESS_TOKEN"); tok != "" {
		holders = append(holders, Holder{DefaultHolder, tok})
	}
	envNames := map[string]string{} // holder name -> variable name without _FILE
	for _, k := range env.Names() {
		rest, ok := strings.CutPrefix(k, holderPrefix)
		if !ok || rest == "FILE" {
			continue
		}
		base := k
		if r, ok := strings.CutSuffix(rest, "_FILE"); ok {
			rest, base = r, holderPrefix+r
		}
		name := strings.ToLower(rest)
		if !holderName.MatchString(name) {
			return nil, fmt.Errorf("%s: the holder name %q must be 1 to 32 letters, digits or underscores", k, rest)
		}
		if name == DefaultHolder {
			return nil, fmt.Errorf("%s: the holder name %q is reserved for STARLING_ACCESS_TOKEN", k, DefaultHolder)
		}
		if prev, dup := envNames[name]; dup && prev != base {
			return nil, fmt.Errorf("%s and %s name the same holder %q", prev, base, name)
		}
		envNames[name] = base
	}
	var named []Holder
	for name, base := range envNames {
		if tok := get(base); tok != "" {
			named = append(named, Holder{name, tok})
		}
	}
	sort.Slice(named, func(i, j int) bool { return named[i].Name < named[j].Name })
	return append(holders, named...), nil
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
				if !contains(OptInToolsets, ts) {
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
	if o.Holders, err = loadHolders(env, get); err != nil {
		return nil, err
	}
	if firstErr != nil {
		return nil, firstErr
	}
	if len(o.Holders) == 0 {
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
	if o.ShowIdentifiers, err = boolValue("STARLING_SHOW_IDENTIFIERS", get("STARLING_SHOW_IDENTIFIERS"), false); err != nil {
		return nil, err
	}
	o.OwnAccounts = parseAccountMatches(get("STARLING_OWN_ACCOUNTS"))
	o.CompanyAccounts = parseAccountMatches(get("STARLING_COMPANY_ACCOUNTS"))
	if o.YearEnd, err = parseYearEnd(get("STARLING_YEAR_END")); err != nil {
		return nil, err
	}
	secs, err := positiveInt("STARLING_CACHE_SECONDS", get("STARLING_CACHE_SECONDS"), 300)
	if err != nil {
		return nil, err
	}
	o.CacheTTL = time.Duration(secs) * time.Second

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
// server's user can read it, since it records which API paths were read and when.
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
