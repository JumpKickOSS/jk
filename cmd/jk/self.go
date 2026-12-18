package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/tui"
)

// jk self: the install of jk itself under the jk home (internal/release): update to the latest
// release or a version, roll back to the one before, say which is installed.

func (c *client) selfCommand() *args.Command {
	status := &args.Command{Name: "status", Help: "Which version is installed, and the one rollback returns to", OutputFormats: machineFormats, Run: c.cmdSelfStatus}
	return &args.Command{
		Name: "self", Help: "Update jk itself, or roll it back (update, rollback, status)",
		Subcommands: []*args.Command{
			{Name: "update", Aliases: []string{"upgrade"}, Help: "Install the latest release (or a version), verified, and restart the daemon",
				OutputFormats: machineFormats,
				Params:        []args.Param{{Name: "version", Help: "The version (default: the latest)", Arity: args.ZeroOrOne}},
				Options: []args.Opt{args.Flag("Only say whether a newer release exists", "-c", "--check"),
					args.Flag("Install the release into the home's bin even when this jk belongs to a package manager", "--into-home")},
				Run: c.cmdSelfUpdate},
			{Name: "rollback", Help: "Make the version before the last update current again", OutputFormats: machineFormats, Run: c.cmdSelfRollback},
			status,
		},
		Default: status,
	}
}

func (c *client) releaseConfig() (release.Config, error) {
	env := c.envLookup()
	keys, err := release.TrustedKeys(c.jkHome(), env)
	if err != nil {
		return release.Config{}, err
	}
	return release.Config{Home: c.owned(), Base: env("JK_RELEASES_URL"), Keys: keys, Installed: c.installedVersion()}, nil
}

// owned is the home this jk may change: the one it is installed in, or none.
func (c *client) owned() release.Owned {
	exe, _ := os.Executable()
	o, _ := release.Own(c.jkHome(), exe)
	return o
}

func (c *client) installedVersion() string {
	if v := release.State(c.jkHome()).Current; v != "" {
		return v
	}
	return version
}

func (c *client) cmdSelfStatus(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	st := release.State(c.jkHome())
	exe, _ := os.Executable()
	if d.Machine {
		_ = output.NewPrinter(c.stdout).Emit("self", output.F("version", version), output.F("current", st.Current),
			output.F("previous", st.Previous), output.F("executable", exe), output.F("home", c.jkHome()))
		return tui.ExitOK
	}
	t := con.OutTheme()
	cur := st.Current
	if cur == "" {
		cur = "none (this jk was not installed by the installer)"
	}
	prev := st.Previous
	if prev == "" {
		prev = "none"
	}
	con.Out(tui.DetailRow(t, "Running", version+" at "+exe), tui.DetailRow(t, "Installed", cur), tui.DetailRow(t, "Rollback to", prev),
		tui.DetailRow(t, "Home", c.jkHome()))
	return tui.ExitOK
}

func (c *client) cmdSelfUpdate(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	cfg, err := c.releaseConfig()
	if err != nil {
		return c.fail(con, "Update", err.Error())
	}
	if pos := inv.Positionals(); len(pos) == 1 {
		cfg.Version = strings.TrimPrefix(pos[0], "v")
	}
	have := c.installedVersion()
	if inv.IsSet("check") {
		v, err := release.Resolve(ctx, cfg)
		if err != nil {
			return c.fail(con, "Update", err.Error())
		}
		if d.Machine {
			_ = output.NewPrinter(c.stdout).Emit("self-check", output.F("installed", have), output.F("latest", v), output.F("newer", v != have))
			return tui.ExitOK
		}
		msg := "jk " + have + " is the latest"
		if v != have {
			msg = "jk " + v + " is available (installed " + have + "): jk self update"
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Update", msg))
		return tui.ExitOK
	}
	if exe, err := os.Executable(); err == nil && !inv.IsSet("into-home") {
		if owner := packageManaged(exe, c.jkHome()); owner != "" {
			return c.fail(con, "Update", "this jk belongs to a package manager's install ("+owner+"); update it with the package manager "+
				"(brew upgrade jk, scoop update jk), or --into-home to install the release into "+filepath.Join(c.jkHome(), "bin")+" beside it")
		}
	}
	if cfg.Version == "" {
		v, err := release.Resolve(ctx, cfg)
		if err != nil {
			return c.fail(con, "Update", err.Error())
		}
		cfg.Version = v
	}
	// The Update line below says what was installed: the download's row lifts without its own.
	step, end := c.releaseProgress("jk-"+cfg.Version, "jk "+cfg.Version, false)
	cfg.Progress = step
	v, err := release.Install(ctx, cfg)
	end(filepath.Join(c.jkHome(), "versions", v), err)
	if err != nil {
		return c.fail(con, "Update", err.Error())
	}
	c.updatePackPayloads(ctx, cfg.Base, con, d.Machine, c.boolSetting(inv, "verbose"))
	// The daemon is the old version's: a client refuses a daemon of another version, so it goes
	// now (its jobs finish) and the next command starts the new one.
	if r := c.stop(ctx, false, con, false); !r.ok {
		con.Warn("Update", "the daemon did not stop: "+r.msg+"; `jk daemon restart` before the next build")
	}
	// The agents' files name this jk's texts and hook options: the new jk writes its own.
	updated := filepath.Join(c.jkHome(), "bin", "jk")
	if runtime.GOOS == "windows" {
		updated += ".exe"
	}
	if d.Machine {
		c.reapplyAgents(ctx, con, updated, true)
		_ = output.NewPrinter(c.stdout).Emit("self-update", output.F("from", have), output.F("to", v))
		return tui.ExitOK
	}
	msg := "jk " + v + " is installed in " + filepath.Join(c.jkHome(), "bin")
	if have == v {
		msg = "jk " + v + " is installed already; reinstalled its files"
	} else if have != "" {
		msg = "Updated jk " + have + " → " + v
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Update", msg))
	if exe, err := os.Executable(); err == nil && filepath.Dir(exe) != filepath.Join(c.jkHome(), "bin") {
		con.Hint("this jk runs from " + filepath.Dir(exe) + "; the update is in " + filepath.Join(c.jkHome(), "bin"))
	}
	c.reapplyAgents(ctx, con, updated, false)
	return tui.ExitOK
}

func (c *client) cmdSelfRollback(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	have := c.installedVersion()
	keys, err := release.TrustedKeys(c.jkHome(), c.envLookup())
	if err != nil {
		return c.fail(con, "Rollback", err.Error())
	}
	v, err := release.Rollback(c.owned(), nil, keys)
	if err != nil {
		return c.fail(con, "Rollback", err.Error())
	}
	if r := c.stop(ctx, false, con, false); !r.ok {
		con.Warn("Rollback", "the daemon did not stop: "+r.msg+"; `jk daemon restart` before the next build")
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).Emit("self-rollback", output.F("from", have), output.F("to", v))
		return tui.ExitOK
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Rollback", "Rolled jk back "+have+" → "+v))
	return tui.ExitOK
}

// packageManaged is the release directory a package manager installed this executable into
// (a bin/ with the release's packs/ beside it, not the home's own bin), or "".
func packageManaged(exe, home string) string {
	p := release.PacksBeside(exe)
	if p == "" {
		return ""
	}
	// Both sides with their links resolved (PacksBeside resolves the binary's when it can): on
	// macOS /var and /tmp are links into /private.
	dir := filepath.Dir(p)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	if dir == home || strings.HasPrefix(dir, filepath.Join(home, "versions")+string(filepath.Separator)) {
		return "" // the installer's own layout
	}
	return dir
}

// updatePackPayloads follows a self-update with the packs the home uses: a binary loads only its
// own version's payload, so each pack whose payload this home fetched for another version has the
// new version's fetched now (a failure is a warning that the first build fetches it), and the
// payloads of versions that are neither current nor the rollback target are removed (said under
// verbose).
func (c *client) updatePackPayloads(ctx context.Context, base string, con *tui.Console, machine, verbose bool) {
	home := c.jkHome()
	ents, _ := os.ReadDir(filepath.Join(home, "packs"))
	for _, e := range ents {
		stub := filepath.Join(home, "packs", e.Name())
		p, err := release.ReadPackPayload(stub)
		if err != nil || p == nil {
			continue
		}
		if _, ok := release.PackPayloadInstalled(home, p); ok {
			continue
		}
		used, _ := os.ReadDir(filepath.Join(home, "pack-payloads", p.Pack))
		if len(used) == 0 {
			continue // never used here: fetched on first use, if ever
		}
		step, end := c.releaseProgress(p.Pack+"-"+p.Version, p.Pack+" pack "+p.Version, true)
		dir, err := release.InstallPackPayload(ctx, release.PackFetch{Home: home, Stub: stub, Payload: p, Base: base, Progress: step})
		end(dir, err)
		if err != nil {
			con.Warn("Update", fmt.Sprintf("the %s pack %s was not fetched (%v); the first build fetches it", p.Pack, p.Version, err))
		}
	}
	st := release.State(home)
	for _, gone := range release.PrunePackPayloads(home, func(v string) bool { return v == st.Current || v == st.Previous }) {
		if verbose && !machine {
			con.Out(con.OutTheme().Dim("removed the pack payload " + gone))
		}
	}
}
