package tools

import (
	"bytes"
	"context"
	"log"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mattoddie/starling-mcp/internal/analysis"
	"github.com/mattoddie/starling-mcp/internal/config"
)

// connect serves server over an in-memory transport and returns a client session.
func connect(t *testing.T, server *mcp.Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func toolNames(t *testing.T, session *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	out := map[string]*mcp.Tool{}
	for tool, err := range session.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		out[tool.Name] = tool
	}
	return out
}

// testContext is a Context on a fresh server, for registering tools in tests.
func testContext(opts config.Tools, audit *auditLog) *Context {
	s := mcp.NewServer(&mcp.Implementation{Name: Name, Version: Version}, nil)
	return &Context{Server: s, Tools: opts, Registered: map[string]Info{}, audit: audit}
}

func TestServerRegistersAccountsTools(t *testing.T) {
	registered := map[string]Info{}
	session := connect(t, NewServer(nil, config.AllTools(), registered))
	names := toolNames(t, session)
	for _, n := range []string{"starling_get_overview", "starling_get_account", "starling_list_cards", "starling_get_token_info"} {
		if names[n] == nil || registered[n].Toolset != "accounts" {
			t.Errorf("%s missing: %v %v", n, names, registered)
		}
	}
	if got := session.InitializeResult().ServerInfo.Name; got != "starling-mcp" {
		t.Errorf("server name: %s", got)
	}
}

type pingArgs struct {
	Message string `json:"message" jsonschema:"What to echo"`
}

// add registers tools only in enabled toolsets, marks them read-only and reports them.
func TestAddRespectsToolsetsAndMarksToolsReadOnly(t *testing.T) {
	opts := config.Tools{Toolsets: map[string]bool{"accounts": true}}
	c := testContext(opts, nil)
	echo := func(_ context.Context, in pingArgs) (any, error) { return map[string]string{"echo": in.Message}, nil }
	add(c, Def{Toolset: "accounts", Name: "starling_ping", Title: "Ping", Description: "Echo a message.", Gate: Read}, echo)
	add(c, Def{Toolset: "raw", Name: "starling_raw_ping", Title: "Raw ping", Description: "Not enabled.", Gate: Read}, echo)

	tools := toolNames(t, connect(t, c.Server))
	if len(tools) != 1 || tools["starling_ping"] == nil {
		t.Fatalf("tools: %v", tools)
	}
	ann := tools["starling_ping"].Annotations
	if !ann.ReadOnlyHint || ann.OpenWorldHint == nil || *ann.OpenWorldHint {
		t.Errorf("annotations: %+v", ann)
	}
	if info := c.Registered["starling_ping"]; info.Toolset != "accounts" || info.Gate != Read || len(c.Registered) != 1 {
		t.Errorf("registered: %v", c.Registered)
	}
}

func TestToolErrorsAreToolResults(t *testing.T) {
	c := testContext(config.AllTools(), nil)
	add(c, Def{Toolset: "accounts", Name: "starling_fail", Title: "Fail", Description: "Always fails.", Gate: Read},
		func(context.Context, NoArgs) (any, error) { return nil, context.DeadlineExceeded })
	session := connect(t, c.Server)
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "starling_fail"})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "Error: ") {
		t.Errorf("error result: %+v %v", res, err)
	}
	// Schema validation rejects bad input before the handler runs.
	c2 := testContext(config.AllTools(), nil)
	add(c2, Def{Toolset: "accounts", Name: "starling_pick", Title: "Pick", Description: "Pick one.", Gate: Read, Enums: map[string][]string{"message": {"a", "b"}}},
		func(_ context.Context, in pingArgs) (any, error) { return in, nil })
	res, err = connect(t, c2.Server).CallTool(context.Background(), &mcp.CallToolParams{Name: "starling_pick", Arguments: map[string]any{"message": "c"}})
	if err == nil && !res.IsError {
		t.Error("invalid arguments were accepted")
	}
}

func TestInstructionsSayReadOnly(t *testing.T) {
	s := instructions([]string{"default"})
	if !strings.Contains(s, "read-only") || !strings.Contains(s, "never moves money") || !strings.Contains(s, "starling_get_overview") {
		t.Errorf("instructions: %s", s)
	}
	if strings.Contains(s, "holder") {
		t.Errorf("single holder should not mention holder: %s", s)
	}
	if !strings.Contains(instructions([]string{"default", "business"}), "pass holder") {
		t.Error("multiple holders should mention holder")
	}
}

func TestPromptsListed(t *testing.T) {
	session := connect(t, NewServer(nil, config.AllTools(), nil))
	got := map[string]bool{}
	for p, err := range session.Prompts(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		got[p.Name] = true
	}
	for _, n := range []string{"monthly_review", "subscription_audit", "payday_check", "business_month_end", "find_savings"} {
		if !got[n] {
			t.Errorf("prompt %s missing: %v", n, got)
		}
	}
	res, err := session.GetPrompt(context.Background(), &mcp.GetPromptParams{Name: "business_month_end", Arguments: map[string]string{"month": "2026-10"}})
	if err != nil {
		t.Fatal(err)
	}
	text := res.Messages[0].Content.(*mcp.TextContent).Text
	for _, want := range []string{"holder business", "2026-10", "starling_owner_pay", "crunch-mcp", "VAT"} {
		if !strings.Contains(text, want) {
			t.Errorf("business_month_end lacks %q: %s", want, text)
		}
	}
}

func TestBusinessMonthEndDefaultReadsAsLastMonth(t *testing.T) {
	for _, p := range prompts {
		if p.name != "business_month_end" {
			continue
		}
		text, err := p.text(nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(text, "for last-month") || !strings.Contains(text, "for last month (period last-month)") {
			t.Errorf("default month: %s", text)
		}
	}
}

func TestPromptPeriodsParse(t *testing.T) {
	promptNow = func() time.Time { return time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { promptNow = time.Now })
	re := regexp.MustCompile(`period ([A-Za-z0-9.-]*[A-Za-z0-9])`)
	cases := []map[string]string{nil, {"month": "2026-10", "months": "1"}, {"months": "12"}, {"months": "24", "holder": "personal"}}
	for _, p := range prompts {
		for _, args := range cases {
			text, err := p.text(args)
			if err != nil {
				t.Fatalf("%s %v: %v", p.name, args, err)
			}
			for _, m := range re.FindAllStringSubmatch(text, -1) {
				if _, err := analysis.ParsePeriod(m[1], promptNow(), config.MonthDay{}); err != nil {
					t.Errorf("%s %v: period %q: %v", p.name, args, m[1], err)
				}
			}
		}
	}
	text, _ := prompts[4].text(nil)
	if !strings.Contains(text, "2026-08-01..2026-10-31") {
		t.Errorf("default months range: %s", text)
	}
	for _, bad := range []string{"0", "25", "x", "1.5"} {
		if _, err := prompts[4].text(map[string]string{"months": bad}); err == nil {
			t.Errorf("months %q accepted", bad)
		}
	}
}

func TestToolPanicBecomesError(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	s := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0"}, nil)
	c := &Context{Server: s, Tools: config.AllTools(), Holders: NewHolders(config.Starling{})}
	add(c, Def{Toolset: "accounts", Name: "boom", Gate: Read}, func(context.Context, NoArgs) (any, error) {
		var m map[string]int
		m["x"]++ // a nil map write panics
		return nil, nil
	})
	session := connect(t, s)
	text, isErr := callTool(t, session, "boom", nil)
	if !isErr || !strings.Contains(text, "internal error in boom") {
		t.Errorf("%v %q", isErr, text)
	}
	// The server is still serving.
	if text, isErr := callTool(t, session, "boom", nil); !isErr || text == "" {
		t.Errorf("second call: %v %q", isErr, text)
	}
	if !strings.Contains(logged.String(), "panic in boom") {
		t.Errorf("not logged: %q", logged.String())
	}
}
