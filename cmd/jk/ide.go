package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/bsp"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// ideTargets are the IDE files jk ide writes by default, in the packs' words: each pack that
// models the workspace writes the ones it knows and refuses the others.
var ideTargets = []string{"idea", "vscode"}

func (c *client) ideCommands() []*args.Command {
	ideOpts := func(only bool) []args.Opt {
		o := []args.Opt{
			args.Flag("Print the IDE model as JSON on stdout (the IDE plugins' channel); write no files", "-p", "--print-model"),
			args.Flag("Leave the libraries' sources out (fetched by default)", "--no-sources"),
			args.Value("<DIR>", "Register IDE-wide settings (SDKs) under this directory instead of the IDE's own (tests)", "--ide-config-dir").Hide(),
		}
		if only {
			o = append(o,
				args.Flag("Only the IntelliJ IDEA files (.idea/, *.iml)", "-i", "--idea"),
				args.Flag("Only the VS Code files (.vscode/, Eclipse metadata)", "-s", "--vscode"))
		}
		return o
	}
	return []*args.Command{
		{Name: "ide", Help: "Write IDE project files (IntelliJ IDEA, VS Code) and .bsp/, or print the IDE model", OutputFormats: machineFormats,
			Options: ideOpts(true), Run: func(ctx context.Context, inv *args.Invocation) int { return c.cmdIde(ctx, inv, nil) }},
		{Name: "vscode", Help: "Write VS Code project files and .bsp/ (jk ide -s)", OutputFormats: machineFormats,
			Options: ideOpts(false), Run: func(ctx context.Context, inv *args.Invocation) int { return c.cmdIde(ctx, inv, []string{"vscode"}) }},
		{Name: "idea", Help: "Write IntelliJ IDEA project files and .bsp/ (jk ide -i)", OutputFormats: machineFormats, Hidden: true,
			Options: ideOpts(false), Run: func(ctx context.Context, inv *args.Invocation) int { return c.cmdIde(ctx, inv, []string{"idea"}) }},
		{Name: "sync", Help: "Freshen the lock and put every dependency on this machine", OutputFormats: machineFormats,
			Options: []args.Opt{
				args.Flag("Also fetch every library's sources (for the IDE)", "-s", "--sources"),
			}, Run: c.cmdSync},
		c.bspCommand(),
	}
}

func (c *client) cmdIde(ctx context.Context, inv *args.Invocation, forced []string) int {
	title := "IDE"
	print := inv.IsSet("print-model")
	d := c.decide(inv, !print)
	con := c.console(d)
	defer con.Close()
	dir, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, title, err.Error())
	}
	req := protocol.IdeModelParams{Dir: dir, Sources: !inv.IsSet("no-sources"), Offline: c.boolSetting(inv, "offline")}
	if v, ok := inv.Value("ide-config-dir"); ok && v != "" {
		req.ConfigDir = absPath(c, inv, v)
	}
	if !print {
		req.Bsp = true // for the languages .bsp/jk.json lists
		req.Write = forced
		if req.Write == nil {
			switch {
			case inv.IsSet("idea") && !inv.IsSet("vscode"):
				req.Write = []string{"idea"}
			case inv.IsSet("vscode") && !inv.IsSet("idea"):
				req.Write = []string{"vscode"}
			default:
				req.Write = ideTargets
			}
		}
	}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return c.fail(con, title, errText(err))
	}
	defer conn.Close()
	var r protocol.IdeModelResult
	if err := conn.Call(ctx, "ide/model", req, &r); err != nil {
		return c.fail(con, title, projectError(err))
	}
	failed := false
	for _, dg := range r.Diagnostics {
		if dg.Severity == protocol.SeverityError {
			failed = true
		}
		// Never on stdout under --print-model: the plugin parses it.
		con.Err(fmt.Sprintf("  %s: %s", dg.Severity, dg.Message))
	}
	if failed || len(r.Models) == 0 {
		return c.fail(con, title, "no IDE model: the workspace does not resolve")
	}
	if print {
		if len(r.Models) > 1 {
			con.Err(tui.Hint(con.ErrTheme(), fmt.Sprintf("%d packs model this workspace; printing the %s pack's", len(r.Models), r.Models[0].Pack)))
		}
		_, _ = c.stdout.Write(append(append([]byte(nil), r.Models[0].Model...), '\n'))
		return tui.ExitOK
	}
	root := ideRoot(r.Models)
	if root == "" {
		root = dir
	}
	bsp, err := writeBspConnection(root, c.jkBinary(), ideLanguages(r.Models))
	if err != nil {
		return c.fail(con, title, err.Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("ide", struct {
			protocol.IdeModelResult
			Bsp string `json:"bsp"`
		}{r, bsp})
		return tui.ExitOK
	}
	n := 0
	for _, m := range r.Models {
		n += len(m.Wrote)
		for _, note := range m.Notes {
			con.Out(tui.Hint(con.OutTheme(), note))
		}
	}
	con.Out(fmt.Sprintf("  wrote %d files, and %s", n, relWithin(dir, bsp)))
	if s := r.Sync; s != nil && s.Fetched > 0 {
		con.Out(fmt.Sprintf("  fetched %d packages", s.Fetched))
	}
	con.Out("  Restart or reload the project in the IDE to pick the files up.")
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, title, filepath.Base(root)+" is ready for the IDE"))
	return tui.ExitOK
}

func (c *client) cmdSync(ctx context.Context, inv *args.Invocation) int {
	title := "Sync"
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	dir, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, title, err.Error())
	}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return c.fail(con, title, errText(err))
	}
	defer conn.Close()
	var r protocol.SyncResult
	if err := conn.Call(ctx, "deps/sync", protocol.SyncParams{Dir: dir, Sources: inv.IsSet("sources"), Offline: c.boolSetting(inv, "offline")}, &r); err != nil {
		return c.fail(con, title, projectError(err))
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("sync", r)
	} else {
		for _, dg := range r.Diagnostics {
			con.Err(fmt.Sprintf("  %s: %s", dg.Severity, dg.Message))
		}
		if r.LockWritten {
			con.Out("  wrote jk-lock.toml")
		}
	}
	for _, dg := range r.Diagnostics {
		if dg.Severity == protocol.SeverityError {
			if !d.Machine {
				c.fail(con, title, "the workspace does not resolve")
			}
			return tui.ExitFailure
		}
	}
	if r.Counts.Missing > 0 {
		if !d.Machine {
			c.fail(con, title, fmt.Sprintf("%d package files are not on this machine", r.Counts.Missing))
		}
		return tui.ExitFailure
	}
	if !d.Machine {
		msg := "already up to date"
		if r.Counts.Fetched > 0 {
			msg = fmt.Sprintf("%d fetched, %d up to date", r.Counts.Fetched, r.Counts.UpToDate)
		} else if r.Counts.UpToDate > 0 {
			msg = fmt.Sprintf("%d up to date", r.Counts.UpToDate)
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, title, "Synced: "+msg))
	}
	return tui.ExitOK
}

// jkBinary is what an IDE starts for jk bsp: $JK_BIN, else this executable, else jk on PATH.
func (c *client) jkBinary() string {
	if v, ok := c.env("JK_BIN"); ok && v != "" {
		return v
	}
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return "jk"
}

func ideRoot(models []protocol.IdeModel) string { return bsp.Root(models) }

func ideLanguages(models []protocol.IdeModel) []string { return bsp.Languages(models) }

func writeBspConnection(root, argv0 string, languages []string) (string, error) {
	return bsp.WriteConnection(root, argv0, version, languages)
}
