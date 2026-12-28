package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// jk pack: the packs on disk, and the payload of a release's pack fetched ahead of its first use
// (internal/release, pack payloads): for a CI image, a machine about to go offline, or an
// air-gapped one given a copy of the file.

func (c *client) packCommand() *args.Command {
	list := &args.Command{Name: "list", Aliases: []string{"ls"}, Help: "The packs on disk, and whether each is complete or waits for its first use",
		OutputFormats: machineFormats, Run: c.cmdPackList}
	return &args.Command{
		Name: "pack", Aliases: []string{"packs"}, Help: "List the harness packs on disk; fetch a pack's files ahead of its first use",
		Subcommands: []*args.Command{
			list,
			{Name: "install", Help: "Fetch and verify a pack's files now (they are otherwise fetched the first time a project needs them)",
				OutputFormats: machineFormats,
				Params:        []args.Param{{Name: "pack", Help: "The pack (jk pack list names them)", Arity: args.One}},
				Options:       []args.Opt{args.Value("<FILE>", "Install from this copy of the pack's archive instead of downloading it", "--from")},
				Run:           c.cmdPackInstall},
		},
		Default: list,
	}
}

// packDirs are the directories jkd reads packs from, in its order: $JK_PACKS, the person's own
// packs, the packs of this jk's release when it runs where the archive was unpacked, <home>/packs.
func (c *client) packDirs() []string {
	var dirs []string
	for _, d := range filepath.SplitList(c.envLookup()("JK_PACKS")) {
		if d != "" {
			dirs = append(dirs, filepath.Clean(d))
		}
	}
	home := c.jkHome()
	if home != "" {
		dirs = append(dirs, filepath.Join(home, pack.LocalDir))
	}
	if exe, err := os.Executable(); err == nil {
		if p := release.PacksBeside(exe); p != "" {
			dirs = append(dirs, p)
		}
	}
	if home != "" {
		dirs = append(dirs, filepath.Join(home, "packs"))
	}
	return dirs
}

// packOnDisk is one pack jkd would load, or refuse (Err).
type packOnDisk struct {
	ID, Dir string
	Payload *release.PackPayload
	Err     error
}

func (c *client) packsOnDisk() []packOnDisk {
	var out []packOnDisk
	found, _ := pack.Find(c.packDirs(), filepath.Join(c.jkHome(), pack.LocalDir))
	for _, d := range found.Packs {
		p, err := release.ReadPackPayload(d.Dir)
		if err != nil {
			err = fmt.Errorf("broken: %w", err)
		}
		out = append(out, packOnDisk{ID: d.Pack, Dir: d.Dir, Payload: p, Err: err})
	}
	for _, r := range found.Refused {
		out = append(out, packOnDisk{ID: r.Pack, Dir: r.Dirs[0], Err: errors.New(r.Why)})
	}
	slices.SortFunc(out, func(a, b packOnDisk) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func (c *client) cmdPackList(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	t := con.OutTheme()
	verbose := c.boolSetting(inv, "verbose")
	for _, p := range c.packsOnDisk() {
		state, dir := "complete", p.Dir
		switch {
		case p.Err != nil:
			state = p.Err.Error()
		case p.Payload != nil:
			if got, ok := release.PackPayloadInstalled(c.jkHome(), p.Payload); ok {
				state, dir = "installed "+p.Payload.Version, got
			} else {
				state = fmt.Sprintf("fetched on first use (%s; jk pack install %s)", tui.Size(p.Payload.Size), p.ID)
			}
		}
		if d.Machine {
			_ = output.NewPrinter(c.stdout).Emit("pack", output.F("pack", p.ID), output.F("dir", dir), output.F("state", state))
			continue
		}
		con.Out(tui.DetailRow(t, p.ID, state))
		if verbose {
			con.Out(t.Dim("  " + dir))
		}
	}
	return tui.ExitOK
}

func (c *client) cmdPackInstall(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	id := inv.Positionals()[0]
	var found *packOnDisk
	for _, p := range c.packsOnDisk() {
		if p.ID == id {
			found = &p
			break
		}
	}
	if found == nil {
		msg := fmt.Sprintf("no pack %q on disk (in %v)", id, c.packDirs())
		if slices.Contains(release.ShippedPacks(), id) {
			msg += fmt.Sprintf("; `jk self update %s` installs this jk's release, its packs with it (the installer, for a jk outside a home)", version)
		}
		return c.fail(con, "Pack", msg)
	}
	if found.Err != nil {
		return c.fail(con, "Pack", found.Err.Error())
	}
	from, _ := inv.Value("from")
	if found.Payload == nil {
		if from != "" {
			return c.fail(con, "Pack", fmt.Sprintf("the %s pack in %s is complete as it is; it takes no archive", id, found.Dir))
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Pack", fmt.Sprintf("the %s pack in %s is complete as it is", id, found.Dir)))
		c.restartWithout(ctx, con, id)
		return tui.ExitOK
	}
	if from != "" {
		abs, err := filepath.Abs(from)
		if err != nil {
			return c.fail(con, "Pack", err.Error())
		}
		from = abs
	}
	// The Pack line below says what was installed: the download's row lifts without its own.
	step, end := c.releaseProgress(id+"-"+found.Payload.Version, id+" pack "+found.Payload.Version, false)
	dir, err := release.InstallPackPayload(ctx, release.PackFetch{
		Home: c.jkHome(), Stub: found.Dir, Payload: found.Payload, Base: c.envLookup()("JK_RELEASES_URL"), From: from, Progress: step,
	})
	end(dir, err)
	if err != nil {
		return c.fail(con, "Pack", err.Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).Emit("pack-install", output.F("pack", id), output.F("version", found.Payload.Version), output.F("dir", dir))
		c.restartWithout(ctx, con, id)
		return tui.ExitOK
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Pack", fmt.Sprintf("the %s pack %s is installed", id, found.Payload.Version)))
	if c.boolSetting(inv, "verbose") {
		con.Out(con.OutTheme().Dim("  " + dir))
	}
	c.restartWithout(ctx, con, id)
	return tui.ExitOK
}

// restartWithout stops, once its jobs finish, a running daemon that has not loaded the pack id: a
// daemon reads its pack directories when it starts, so one that started before the pack was there
// refuses its table, and the next command starts one that loads it.
func (c *client) restartWithout(ctx context.Context, con *tui.Console, id string) {
	// A connect's hello names the daemon's packs (a probe's does not); none is started.
	d, hello, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect})
	if err != nil {
		return
	}
	d.Close()
	if slices.Contains(hello.Packs, id) {
		return
	}
	if r := c.stop(ctx, false, con, false); !r.ok {
		con.Warn("Pack", fmt.Sprintf("the daemon started before the %s pack was installed and did not stop: %s; `jk daemon restart` loads it", id, r.msg))
		return
	}
	con.Hint(fmt.Sprintf(packRestartHint, id))
}

// packRestartHint is what jk pack install says when it stopped a daemon that lacked the pack.
const packRestartHint = "the daemon is stopping; the next command starts one with the %s pack"
