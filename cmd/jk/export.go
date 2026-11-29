package main

import (
	"context"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// exitCantCreate is sysexits' EX_CANTCREAT: an export that would overwrite files, as the earlier
// client answered it.
const exitCantCreate = 73

// exportCommand is jk export <format>: project/export, the format the pack's word (the packs
// loaded say which they export when asked for one they do not).
func (c *client) exportCommand() *args.Command {
	return &args.Command{
		Name: "export", Help: "Write the project out in another build tool's format (the harness names them)", OutputFormats: machineFormats,
		Params: []args.Param{{Name: "format", Help: "The format to write", Arity: args.One}},
		Options: []args.Opt{
			args.Flag("Overwrite files that are there", "-e", "--overwrite"),
			args.Flag("Show what would be written; write nothing", "--dry-run"),
			args.Value("<SCOPE>", "The scopes a format freezes (the harness's words)", "-S", "--scope"),
			args.Value("<PATH>", "Where a one-file format writes (relative to the project)", "-t", "--out"),
			args.Value("<K=V>", "A setting of the format (repeatable)", "--option").Repeat(),
		},
		Run: c.cmdExport,
	}
}

func (c *client) cmdExport(ctx context.Context, inv *args.Invocation) int {
	title := "Export"
	opts := map[string]string{}
	for _, kv := range inv.Values("option") {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.TrimSpace(k) != "" {
			opts[strings.TrimSpace(k)] = v
		}
	}
	for _, k := range []string{"scope", "out"} {
		if v, ok := inv.Value(k); ok && strings.TrimSpace(v) != "" {
			opts[k] = strings.TrimSpace(v)
		}
	}
	if len(opts) == 0 {
		opts = nil
	}
	format := strings.TrimSpace(inv.Positionals()[0])
	dry := inv.IsSet("dry-run")
	var r protocol.ExportResult
	d, con, code, ok := c.codeCall(ctx, inv, title, "project/export", func(dir string) any {
		return protocol.ExportParams{Dir: dir, Format: format, Options: opts, Overwrite: inv.IsSet("overwrite"), DryRun: dry, Offline: inv.IsSet("offline")}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	exit := tui.ExitOK
	for _, dg := range r.Diagnostics {
		if dg.Severity == protocol.SeverityError {
			exit = tui.ExitFailure
			if dg.Code == protocol.ExportExistsCode {
				exit = exitCantCreate
				break
			}
		}
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("export", r)
		return exit
	}
	dir, _ := c.jobDir(inv)
	verb := "wrote"
	paths := r.Wrote
	if dry {
		verb = "would write"
		paths = nil
		for _, f := range r.Files {
			paths = append(paths, f.File)
		}
	}
	for _, p := range paths {
		con.Out("  " + verb + " " + relWithin(dir, p))
	}
	for _, dg := range r.Diagnostics {
		tag := "note"
		if dg.Severity == protocol.SeverityError {
			tag = "error"
		}
		con.Err("  " + tag + ": " + dg.Message)
	}
	if exit != tui.ExitOK {
		return c.failWith(con, title, exit, "nothing written")
	}
	msg := "Wrote " + r.Format + " files"
	if dry {
		msg = "Dry run: nothing written"
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, title, msg))
	return exit
}

// failWith is fail with the exit code given.
func (c *client) failWith(con *tui.Console, title string, code int, msg string) int {
	c.fail(con, title, msg)
	return code
}
