package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/tui"
)

// The agent wiring's two checks outside jk agents: jk doctor runs each installed pre-tool hook
// with a sample call, and jk self update re-applies the recorded wiring with the new jk.

// checkHooks proves the pre-tool hooks jk installed in this directory's project fire: for each
// hooked agent it runs the command the agent's hook file names, as the agent would, with a
// sample call in that agent's format, and checks the reply.
func (c *client) checkHooks(ctx context.Context) []doctorCheck {
	wd, err := c.getwd()
	if err != nil {
		return nil
	}
	root := workspaceRoot(wd)
	var out []doctorCheck
	for _, h := range agents.HookedHosts {
		label := "hook " + h.Host
		cmd, err := agents.InstalledHook(root, h.Host, h.File)
		if err != nil {
			out = append(out, doctorCheck{checkFail, label, "broken: " + h.File + ": " + err.Error()})
			continue
		}
		if cmd == "" {
			out = append(out, doctorCheck{checkSkip, label, "not wired in " + root})
			continue
		}
		probe := agents.NewProbe(h.Host, agents.ParseHook(cmd))
		reply, err := c.hook(ctx, strings.Fields(cmd), probe.Input)
		if err == nil {
			err = probe.Check(reply)
		}
		if err != nil {
			out = append(out, doctorCheck{checkFail, label, "broken: " + h.File + " runs `" + cmd + "`: " + err.Error()})
			continue
		}
		out = append(out, doctorCheck{checkOK, label, "fires: " + probe.What + " (" + h.File + ")"})
	}
	return out
}

// hook runs one hook command with stdin, finding its program on this environment's PATH.
func (c *client) hook(ctx context.Context, argv []string, stdin []byte) ([]byte, error) {
	if c.runHook != nil {
		return c.runHook(ctx, argv, stdin)
	}
	if len(argv) == 0 {
		return nil, errors.New("an empty command")
	}
	path, _ := c.env("PATH")
	pathext, _ := c.env("PATHEXT")
	exe := lookPath(argv[0], path, pathext)
	if exe == "" {
		return nil, fmt.Errorf("%s is not on PATH, so the agent cannot run it", argv[0])
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := proc.CommandContext(ctx, exe, argv[1:]...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("%v %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// reapplyAgents re-runs the recorded agent wiring with the jk an update installed (exe), so each
// project's and home's files carry its texts and hook commands. Nothing recorded, nothing runs.
func (c *client) reapplyAgents(ctx context.Context, con *tui.Console, exe string, quiet bool) {
	rec, err := agents.LoadRecord(filepath.Join(c.jkHome(), agents.RecordFile))
	if err != nil || len(rec.Projects)+len(rec.Global) == 0 {
		return
	}
	run := c.runUpdated
	if run == nil {
		run = func(ctx context.Context, exe string, argv []string) ([]byte, error) {
			if _, err := os.Stat(exe); err != nil {
				return nil, err
			}
			return proc.CommandContext(ctx, exe, argv...).CombinedOutput()
		}
	}
	out, err := run(ctx, exe, []string{"agents", "--reapply", "--no-ansi"})
	if err != nil {
		con.Warn("Agents", fmt.Sprintf("the agent wiring was not re-applied (%v): run jk agents in each project", err))
		return
	}
	if s := strings.TrimSpace(string(out)); s != "" && !quiet {
		con.Out(strings.Split(s, "\n")...)
	}
}
