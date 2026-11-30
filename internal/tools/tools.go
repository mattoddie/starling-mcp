// Package tools defines starling-mcp's MCP tools and prompts.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime/debug"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mattoddie/starling-mcp/internal/config"
)

// Gate is the setting a tool needs before it is registered. starling-mcp is
// read-only, so every tool is Read; the gate stays so a later, opt-in kind of
// tool has somewhere to go.
type Gate int

const (
	Read Gate = iota // always registered
)

func (g Gate) String() string {
	return [...]string{"read"}[g]
}

// Context is shared by the tool definitions.
type Context struct {
	Server *mcp.Server
	config.Tools
	// Holders are the configured account holders.
	Holders *Holders
	// Registered records each registered tool's toolset and gate, for the docs generator.
	Registered map[string]Info
	// audit is the audit log, or nil when STARLING_AUDIT_LOG is unset.
	audit *auditLog
}

// Info describes a registered tool.
type Info struct {
	Toolset string
	Gate    Gate
}

// Def describes a tool.
type Def struct {
	Toolset     string
	Name        string
	Title       string
	Description string
	Gate        Gate
	Idempotent  bool
	// Enums restricts string arguments to fixed values, keyed by argument name.
	Enums map[string][]string
	// Audit decides whether a call goes in the audit log (STARLING_AUDIT_LOG), for a
	// tool whose calls are worth recording, such as one that reaches any API path.
	// When nil, calls are not logged.
	Audit func(args any) bool
}

func boolPtr(b bool) *bool { return &b }

// schemaFor infers the input schema from In: descriptions come from `jsonschema` tags, optional
// fields have `omitempty`, and Enums become enum lists.
func schemaFor[In any](d Def) *jsonschema.Schema {
	s, err := jsonschema.For[In](nil)
	if err != nil {
		panic(fmt.Sprintf("tool %s: %v", d.Name, err))
	}
	var walk func(*jsonschema.Schema)
	walk = func(s *jsonschema.Schema) {
		if s == nil {
			return
		}
		// Optional pointer and slice fields infer as ["null", T]; plain T reads better, and omitting the argument is how to leave it out.
		if len(s.Types) == 2 && contains(s.Types, "null") {
			for _, t := range s.Types {
				if t != "null" {
					s.Type, s.Types = t, nil
				}
			}
		}
		for name, p := range s.Properties {
			if values, ok := d.Enums[name]; ok {
				target := p
				if p.Items != nil {
					target = p.Items
				}
				target.Enum = nil
				for _, v := range values {
					target.Enum = append(target.Enum, v)
				}
			}
			walk(p)
			walk(p.Items)
		}
	}
	walk(s)
	return s
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// textResult renders a handler's value as indented JSON.
func textResult(v any) *mcp.CallToolResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		b = []byte(fmt.Sprintf("%v", v))
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

// add registers a tool if its toolset is enabled.
func add[In any](c *Context, d Def, h func(ctx context.Context, in In) (any, error)) {
	if !c.Toolsets[d.Toolset] {
		return
	}
	ann := &mcp.ToolAnnotations{Title: d.Title, ReadOnlyHint: true, IdempotentHint: d.Idempotent, OpenWorldHint: boolPtr(false)}
	tool := &mcp.Tool{Name: d.Name, Title: d.Title, Description: d.Description, Annotations: ann, InputSchema: schemaFor[In](d)}
	logged := d.Audit
	mcp.AddTool(c.Server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		out, err := safeCall(c, d.Name, h, ctx, in)
		if c.audit != nil && logged != nil && logged(in) {
			c.audit.record(d.Name, in, err)
		}
		if err != nil {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "Error: " + err.Error()}}, IsError: true}, nil, nil
		}
		return textResult(out), nil, nil
	})
	if c.Registered != nil {
		c.Registered[d.Name] = Info{Toolset: d.Toolset, Gate: d.Gate}
	}
}

// safeCall runs a handler, turning a panic into an error so one bad call
// can't take the whole server (and the session) down.
func safeCall[In any](c *Context, name string, h func(ctx context.Context, in In) (any, error), ctx context.Context, in In) (out any, err error) {
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprint(r)
			if c.Holders != nil {
				msg = c.Holders.Redact(msg)
			}
			log.Printf("starling-mcp: panic in %s: %s\n%s", name, msg, debug.Stack())
			out, err = nil, fmt.Errorf("internal error in %s; please report it at https://github.com/mattoddie/starling-mcp/issues", name)
		}
	}()
	return h(ctx, in)
}

// NoArgs is the input of tools without arguments.
type NoArgs struct{}
