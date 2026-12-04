package mcp_test

import (
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

// remotes are paths on a share, a device or in the \\?\ namespace. 192.0.2.1 (TEST-NET-1) routes
// nowhere: a path there that were opened would wait for SMB's timeout (about 20 s).
var remotes = []string{`\\192.0.2.1\share\ws`, `\\?\UNC\192.0.2.1\share\ws`, `//192.0.2.1/share/ws`, `\\.\pipe\jk-confine-test`}

func refusedAtOnce(t *testing.T, what string, call func() mcptest.ToolResult) {
	t.Helper()
	start := time.Now()
	r := call()
	d := time.Since(start)
	t.Logf("%s: refused in %s", what, d)
	if !refused(r) || !strings.Contains(r.Text, "network share or a device") || strings.Contains(r.Text, "confine = false") {
		t.Errorf("%s: %+v", what, r)
	}
	if d > 2*time.Second {
		t.Errorf("%s took %s: it tried to open the share", what, d)
	}
}

// An unbound session's first dir becomes its workspace, so a share there is refused before it is
// opened, as a bound session's arguments are; the operator's root on that share allows it.
func TestConfineRemoteVolumes(t *testing.T) {
	ws, _, _, _ := tree(t)
	for _, p := range remotes {
		c, _ := mcptest.NewHTTP(t, confineServer(t, mcp.Confinement{}))
		c.Initialize(nil)
		refusedAtOnce(t, "first dir "+p, func() mcptest.ToolResult { return c.Tool("look", map[string]any{"dir": p}) })
		refusedAtOnce(t, "bind first "+p, func() mcptest.ToolResult { return c.Tool("bind", map[string]any{"dir": p}) })
		if r := c.Tool("look", map[string]any{"dir": ws}); r.IsError {
			t.Fatalf("a local first dir after the refusals: %+v", r)
		}
		refusedAtOnce(t, "bound, log "+p, func() mcptest.ToolResult { return c.Tool("look", map[string]any{"log": p}) })
		refusedAtOnce(t, "bound, dir "+p, func() mcptest.ToolResult { return c.Tool("look", map[string]any{"dir": p}) })
	}
	// \??\ is a rooted path to Go (filepath.Abs): C:\??\UNC\…, a local name no file can have,
	// never the NT namespace, so nothing connects anywhere.
	c, _ := mcptest.NewHTTP(t, confineServer(t, mcp.Confinement{}))
	c.Initialize(nil)
	start := time.Now()
	if r := c.Tool("look", map[string]any{"dir": `\??\UNC\192.0.2.1\share\ws`}); r.IsError || !strings.Contains(r.Text, `:\??\UNC\192.0.2.1`) || time.Since(start) > 2*time.Second {
		t.Errorf("\\??\\ taken as a rooted local path: %+v (%s)", r, time.Since(start))
	}
	// Allowed by the operator: a root on the share, or confinement off. First opens nothing.
	share := `\\192.0.2.1\share\ws`
	if err := (mcp.Confinement{Roots: []string{`\\192.0.2.1\SHARE`}}).First(share); err != nil {
		t.Errorf("a root on the share: %v", err)
	}
	if err := (mcp.Confinement{Roots: []string{`\\192.0.2.1\other`}}).First(share); err == nil {
		t.Error("a root on another share allowed this one")
	}
	if err := (mcp.Confinement{Off: true}).First(share); err != nil {
		t.Errorf("confinement off: %v", err)
	}
	if err := (mcp.Confinement{}).First(`Z:\on-a-mapped-share`); err != nil {
		t.Errorf("a drive letter (the user's own mapping): %v", err)
	}
}
