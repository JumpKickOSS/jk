package mcp_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

// A tool run through Delegate is called as its caller was: on the list of tools the client chose
// (ToolsHeader), else the default list, and by the same kind of client (CallsHeader).
func TestDelegateKeepsTheClientsListAndKind(t *testing.T) {
	inner := fakeTool{mcp.Spec{Name: "inner", Description: "Inner.", Input: mcp.ObjectOf(nil)},
		func(_ context.Context, c *mcp.Call) (mcp.Result, error) {
			return mcp.Text(fmt.Sprintf("echo=%v ask=%v cli=%v", c.Lists("echo"), c.Lists("ask"), c.CLI())), nil
		}}
	outer := fakeTool{mcp.Spec{Name: "outer", Description: "Outer.", Input: mcp.ObjectOf(nil)},
		func(ctx context.Context, c *mcp.Call) (mcp.Result, error) { return c.Delegate(ctx, "inner", nil) }}
	for _, tc := range []struct {
		name, tools, calls, want string
	}{
		{"the default list", "", "", "echo=true ask=false cli=false"},
		{"the client's list", "outer,ask", "", "echo=false ask=true cli=false"},
		{"the command line", "", "cli", "echo=true ask=false cli=true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness()
			h.cat.tools = append(h.cat.tools, inner, outer)
			_, p := mcptest.NewHTTP(t, newServer(t, h, mcp.Options{}))
			headers := map[string]string{"Accept": "application/json"}
			if tc.tools != "" {
				headers[mcp.ToolsHeader] = tc.tools
			}
			if tc.calls != "" {
				headers[mcp.CallsHeader] = tc.calls
			}
			_, hdr, _ := p.Post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, headers)
			headers[mcp.SessionHeader] = hdr.Get(mcp.SessionHeader)
			_, _, body := p.Post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"outer","arguments":{}}}`, headers)
			if !strings.Contains(body, tc.want) {
				t.Errorf("delegated call saw %s, want %s", body, tc.want)
			}
		})
	}
}
