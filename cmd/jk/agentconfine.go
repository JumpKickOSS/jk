package main

import (
	"os"
	"path/filepath"
	"strings"

	toml "github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/osfile"
)

// agentRefusal is why a jk that a coding agent's CLI started may not take its -C/--dir or
// -D/--config-file, or "" when it may. That an agent started it is told by the marks those CLIs
// set (output.Spawned); the paths must then lie in the workspace of the working directory (its
// jk.toml workspace, else the repository it is in, else the directory itself). An agent with a
// shell chooses its working directory, so this holds arguments a file steered, not the agent.
// [agent] confine = false in <home>/config.toml turns it off, as it does for MCP.
func (c *client) agentRefusal(globals *args.Invocation) string {
	if !output.Spawned(c.env) {
		return ""
	}
	type flag struct{ name, spelled string }
	var asked []flag
	for _, f := range []flag{{"dir", "-C/--dir"}, {"config-file", "-D/--config-file"}} {
		if v, ok := globals.Value(f.name); ok && strings.TrimSpace(v) != "" {
			asked = append(asked, f)
		}
	}
	if len(asked) == 0 || !agentConfined(c.jkHome()) {
		return ""
	}
	wd, err := c.getwd()
	if err != nil {
		return ""
	}
	root := agentRoot(wd)
	for _, f := range asked {
		v, _ := globals.Value(f.name)
		p := v
		if !filepath.IsAbs(p) {
			p = filepath.Join(wd, p)
		}
		if vol := osfile.RemoteVolume(p); vol != "" && !osfile.SameRemoteVolume(p, root) {
			// Before anything opens it (Within would not either): \\host\share connects to host.
			return f.spelled + " " + osfile.RemoteRefusal(v, vol) + ", and a coding agent started this jk. " +
				"Whether an agent may reach it is the decision of the person running jk: ask the person you work for; do not change jk's configuration to get around this"
		}
		if !osfile.Within(root, filepath.Clean(p)) {
			return f.spelled + " " + v + " is outside this workspace (" + root + "), and a coding agent started this jk; " +
				"run it from that directory instead. " + "Whether an agent may reach more is the decision of the person running jk: ask the person you work for; do not change jk's configuration to get around this"
		}
	}
	return ""
}

// agentConfined reads [agent] confine from the home's config.toml: true unless it says false.
func agentConfined(home string) bool {
	b, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		return true
	}
	var doc struct {
		Agent struct {
			Confine *bool `toml:"confine"`
		} `toml:"agent"`
	}
	if toml.Unmarshal(b, &doc) != nil || doc.Agent.Confine == nil {
		return true
	}
	return *doc.Agent.Confine
}

// agentRoot is the workspace wd is in: workspaceRoot's answer when a jk.toml says, else the
// repository holding wd (the nearest .git above), else wd.
func agentRoot(wd string) string {
	if r := workspaceRoot(wd); r != wd || fileExists(filepath.Join(wd, "jk.toml")) {
		return r
	}
	for d := wd; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return wd
		}
		d = parent
	}
}
