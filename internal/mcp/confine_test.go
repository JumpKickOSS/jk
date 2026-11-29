package mcp_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

// confineCatalog is a tool that reports its dir and a path argument, and a bind like the real one.
func confineCatalog() *catalog {
	look := fakeTool{mcp.Spec{Name: "look", Description: "Look.", Paths: []string{"log"},
		Input: mcp.ObjectOf([]mcp.Prop{mcp.P("dir", mcp.String()), mcp.P("log", mcp.String())})},
		func(_ context.Context, c *mcp.Call) (mcp.Result, error) {
			return mcp.Text("dir=" + c.Dir() + " log=" + c.Str("log")), nil
		}}
	bind := fakeTool{mcp.Spec{Name: "bind", Description: "Bind.", Input: mcp.ObjectOf([]mcp.Prop{mcp.P("dir", mcp.String())}, "dir")},
		func(_ context.Context, c *mcp.Call) (mcp.Result, error) {
			abs, err := c.ResolveDir(c.Str("dir"))
			if err != nil {
				return mcp.Result{}, err
			}
			c.Session().Bind(abs)
			return mcp.Text("bound " + abs), nil
		}}
	return &catalog{tools: []mcp.Tool{look, bind}, def: []string{"look", "bind"}}
}

func confineServer(t *testing.T, cf mcp.Confinement) *mcp.Server {
	t.Helper()
	s, err := mcp.NewServer(mcp.Options{Catalog: confineCatalog(), Version: "t", Confine: cf})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// tree is a workspace with a member, a sibling project, and a link from the workspace out to the
// sibling.
func tree(t *testing.T) (ws, member, sibling, link string) {
	base := t.TempDir()
	ws, sibling = filepath.Join(base, "ws"), filepath.Join(base, "sibling")
	member = filepath.Join(ws, "api")
	for _, d := range []string{member, sibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link = filepath.Join(ws, "out")
	if err := os.Symlink(sibling, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatal(err)
		}
		link = ""
	}
	return ws, member, sibling, link
}

func refused(r mcptest.ToolResult) bool {
	return r.IsError && strings.HasPrefix(r.Text, "refused: ")
}

func TestConfinePinnedSession(t *testing.T) {
	ws, member, sibling, link := tree(t)
	c, h := mcptest.NewHTTP(t, confineServer(t, mcp.Confinement{Hint: "Ask the operator."}))
	h.Project = ws
	c.Initialize(nil)
	for _, tc := range []struct {
		name string
		args map[string]any
		ok   bool
	}{
		{"the pin", nil, true},
		{"a member", map[string]any{"dir": member}, true},
		{"a member, relative to the daemon's dir resolution", map[string]any{"dir": member + string(filepath.Separator) + ".." + string(filepath.Separator) + "api"}, true},
		{"the sibling", map[string]any{"dir": sibling}, false},
		{"up and over", map[string]any{"dir": filepath.Join(ws, "..", "sibling")}, false},
		{"the parent", map[string]any{"dir": filepath.Dir(ws)}, false},
		{"a log inside", map[string]any{"log": "target/app.log"}, true},
		{"a log by absolute path inside", map[string]any{"log": filepath.Join(ws, "app.log")}, true},
		{"a log outside", map[string]any{"log": filepath.Join(sibling, "secrets.txt")}, false},
		{"a log that climbs out", map[string]any{"log": "../sibling/secrets.txt"}, false},
		{"a log beside a member dir that climbs out", map[string]any{"dir": member, "log": "../../sibling/x"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := c.Tool("look", tc.args)
			if refused(r) == tc.ok {
				t.Errorf("ok %v: %+v", tc.ok, r)
			}
			if !tc.ok && !strings.Contains(r.Text, "Ask the operator.") {
				t.Errorf("the refusal does not say how to change it: %q", r.Text)
			}
		})
	}
	if link != "" {
		if r := c.Tool("look", map[string]any{"dir": link}); !refused(r) {
			t.Errorf("a link out of the workspace: %+v", r)
		}
		if r := c.Tool("look", map[string]any{"log": "out/secrets.txt"}); !refused(r) {
			t.Errorf("a log through a link out of the workspace: %+v", r)
		}
	}
	if r := c.Tool("bind", map[string]any{"dir": sibling}); !refused(r) {
		t.Errorf("bind out of the workspace: %+v", r)
	}
	if r := c.Tool("bind", map[string]any{"dir": member}); r.IsError {
		t.Errorf("bind within the workspace: %+v", r)
	}
}

func TestConfineUnpinnedSessionKeepsItsFirstWorkspace(t *testing.T) {
	ws, member, sibling, _ := tree(t)
	c, _ := mcptest.NewHTTP(t, confineServer(t, mcp.Confinement{}))
	c.Initialize(nil)
	if r := c.Tool("look", map[string]any{"log": filepath.Join(sibling, "x")}); !refused(r) {
		t.Errorf("a path before any workspace: %+v", r)
	}
	if r := c.Tool("look", map[string]any{"dir": member}); r.IsError {
		t.Fatalf("the first dir: %+v", r)
	}
	if r := c.Tool("look", map[string]any{"dir": ws}); !refused(r) {
		t.Errorf("above the first dir: %+v", r)
	}
	if r := c.Tool("bind", map[string]any{"dir": sibling}); !refused(r) {
		t.Errorf("rebinding elsewhere: %+v", r)
	}
	if r := c.Tool("look", nil); !strings.Contains(r.Text, "dir="+member) {
		t.Errorf("the bind moved: %+v", r)
	}
}

func TestConfineBindFirst(t *testing.T) {
	ws, member, sibling, _ := tree(t)
	c, _ := mcptest.NewHTTP(t, confineServer(t, mcp.Confinement{}))
	c.Initialize(nil)
	if r := c.Tool("bind", map[string]any{"dir": ws}); r.IsError {
		t.Fatalf("bind: %+v", r)
	}
	if r := c.Tool("bind", map[string]any{"dir": member}); r.IsError {
		t.Errorf("bind to a member: %+v", r)
	}
	if r := c.Tool("look", map[string]any{"dir": sibling}); !refused(r) {
		t.Errorf("a dir out of the first bind: %+v", r)
	}
}

func TestConfineRootsAndOff(t *testing.T) {
	ws, _, sibling, _ := tree(t)
	c, h := mcptest.NewHTTP(t, confineServer(t, mcp.Confinement{Roots: []string{sibling}}))
	h.Project = ws
	c.Initialize(nil)
	if r := c.Tool("look", map[string]any{"dir": sibling}); r.IsError {
		t.Errorf("a declared root: %+v", r)
	}
	if r := c.Tool("look", map[string]any{"dir": filepath.Dir(ws)}); !refused(r) || !strings.Contains(r.Text, sibling) {
		t.Errorf("outside both, naming the roots: %+v", r)
	}
	off, h2 := mcptest.NewHTTP(t, confineServer(t, mcp.Confinement{Off: true}))
	h2.Project = ws
	off.Initialize(nil)
	if r := off.Tool("look", map[string]any{"dir": sibling, "log": filepath.Join(filepath.Dir(ws), "x")}); r.IsError {
		t.Errorf("confinement off: %+v", r)
	}
}

func TestConfineAnonymousCall(t *testing.T) {
	ws, _, sibling, _ := tree(t)
	c, _ := mcptest.NewHTTP(t, confineServer(t, mcp.Confinement{Roots: []string{sibling}}))
	if r := c.Tool("look", map[string]any{"dir": ws}); !refused(r) || !strings.Contains(r.Text, "no workspace") {
		t.Errorf("an anonymous call outside the roots: %+v", r)
	}
	if r := c.Tool("look", map[string]any{"dir": sibling}); r.IsError {
		t.Errorf("an anonymous call in a root: %+v", r)
	}
}
