package main

import (
	"context"
	"errors"
	"fmt"
	"jumpkick.build/jk/protocol"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/tui"
)

// jk self: the install of jk itself under the jk home (internal/release): update to the latest
// release or a version, roll back to the one before, say which is installed.

func (c *client) selfCommand() *args.Command {
	status := &args.Command{Name: "status", Help: "Which version is installed, the rollback target, the background update and every installed version", OutputFormats: machineFormats, Run: c.cmdSelfStatus}
	return &args.Command{
		Name: "self", Help: "Update jk itself, or roll it back (update, rollback, status)",
		Subcommands: []*args.Command{
			{Name: "update", Aliases: []string{"upgrade"}, Help: "Install the latest release (or a version), verified, and restart the daemon",
				OutputFormats: machineFormats,
				Params:        []args.Param{{Name: "version", Help: "The version (default: the latest)", Arity: args.ZeroOrOne}},
				Options:       []args.Opt{args.Flag("Only say whether a newer release exists", "-c", "--check")},
				Run:           c.cmdSelfUpdate},
			{Name: "rollback", Help: "Make the version before the last update current again (the background update skips the one left)", OutputFormats: machineFormats, Run: c.cmdSelfRollback},
			status,
			{Name: "activate", Hidden: true, Help: "Make an unpacked version current (the installers' last step)",
				Params: []args.Param{{Name: "version", Help: "The version under <home>/versions", Arity: args.One}},
				Run:    c.cmdSelfActivate},
		},
		Default: status,
	}
}

// releaseConfig is what a person's jk self update fetches from and trusts: the home's site and
// keys (release.HomeRelease), with JK_RELEASES_URL and JK_RELEASE_KEYS over them (a person typed
// the command). note names a site or a key that is not the default, for one line.
func (c *client) releaseConfig() (cfg release.Config, note string, err error) {
	env := c.envLookup()
	home := c.jkHome()
	keys, err := release.TrustedKeys(home, env)
	if err != nil {
		return release.Config{}, "", err
	}
	homeKeys, err := release.HomeKeys(home)
	if err != nil {
		return release.Config{}, "", err
	}
	var said []string
	site := env("JK_RELEASES_URL")
	if site != "" {
		if err := release.CheckSite(site); err != nil {
			return release.Config{}, "", fmt.Errorf("JK_RELEASES_URL: %w", err)
		}
		said = append(said, "from "+site+" (JK_RELEASES_URL)")
	} else if site, err = release.HomeSite(home); err != nil {
		return release.Config{}, "", err
	} else if site != release.DefaultBase {
		said = append(said, "from "+site+" ([release] site)")
	}
	if k := keysNote(keys, homeKeys); k != "" {
		said = append(said, k)
	}
	return release.Config{Home: c.own, Base: site, Keys: keys, Installed: c.installedVersion(), Wait: c.lockWait(nil)}, strings.Join(said, ", "), nil
}

// keysNote names the release keys in force that are not built in ("" none): those of
// JK_RELEASE_KEYS beside the home's, and the home's [release] trusted-keys.
func keysNote(keys, homeKeys release.Keys) string {
	var said []string
	if extra := len(keys) - len(homeKeys); extra > 0 {
		said = append(said, fmt.Sprintf("trusting %d key(s) of JK_RELEASE_KEYS", extra))
	}
	if built, _ := release.ParseKeys(release.BuiltinKeys); len(homeKeys) > len(built) {
		said = append(said, fmt.Sprintf("trusting %d key(s) of [release] trusted-keys", len(homeKeys)-len(built)))
	}
	return strings.Join(said, ", ")
}

// trustedKeys are the keys a person's verb verifies an installed version with (the built-in, the
// home's and JK_RELEASE_KEYS), saying through con, as a warning, which of them are not built in:
// a person must know whose signature made a version current.
func (c *client) trustedKeys(con *tui.Console, verb string) (release.Keys, error) {
	keys, err := release.TrustedKeys(c.jkHome(), c.envLookup())
	if err != nil {
		return nil, err
	}
	homeKeys, err := release.HomeKeys(c.jkHome())
	if err != nil {
		return nil, err
	}
	if n := keysNote(keys, homeKeys); n != "" && con != nil {
		con.Warn(verb, n)
	}
	return keys, nil
}

// lockWait is how a person's verb waits for the home's activation lock: the line saying who holds
// it, after two seconds, on stderr through con (none when nil, set later by the caller).
func (c *client) lockWait(con *tui.Console) *release.Wait {
	w := &release.Wait{}
	if con != nil {
		w.Say = func(s string) { con.ErrHint(s) }
	}
	return w
}

// cmdSelfActivate makes version current from its unpacked directory: the installers' last step,
// so an install takes the activation lock and its record as every activation does, and wins over
// a record an interrupted one left.
func (c *client) cmdSelfActivate(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	v := strings.TrimPrefix(inv.Positionals()[0], "v")
	if !release.ValidVersion(v) {
		return c.fail(con, "Install", fmt.Sprintf("%q is not a release version", v))
	}
	own, err := c.ownHome()
	if err != nil {
		return c.fail(con, "Install", err.Error())
	}
	// The installer verified the release with the keys it was given; the person ran it.
	keys, err := c.trustedKeys(con, "Install")
	if err != nil {
		return c.fail(con, "Install", err.Error())
	}
	if err := release.Activate(own, v, c.lockWait(con), keys); err != nil {
		return c.fail(con, "Install", err.Error())
	}
	_ = release.Unrefuse(own, v)
	return tui.ExitOK
}

// ownHome is the home this jk may change (release.Own, decided once at start): the home its
// binary is installed in, when the home named (JK_HOME) is that one. Otherwise an error: a person's
// update, rollback or activation changes only the home the running binary belongs to.
func (c *client) ownHome() (release.Owned, error) {
	if c.own.IsZero() {
		return release.Owned{}, fmt.Errorf("%s: run the jk installed in that home, or unset JK_HOME (the installer installs into a home)", c.ownWhy)
	}
	return c.own, nil
}

func (c *client) installedVersion() string {
	if v := release.State(c.jkHome()).Current; v != "" {
		return v
	}
	return version
}

func (c *client) cmdSelfStatus(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	home := c.jkHome()
	if _, note, err := c.releaseConfig(); err == nil && note != "" {
		con.Warn("Status", note)
	}
	// What it shows is coherent: a record an interrupted activation left is finished first.
	if r, err := release.RecoverWaiting(c.own, c.lockWait(con)); err != nil {
		return c.fail(con, "Status", err.Error())
	} else if r.Warning != "" {
		con.Warn("Update", r.Warning)
	}
	st := release.State(home)
	// The rollback target is shown only when jk self rollback would accept it (its files intact and
	// tied to a signed release).
	rollTo, rollWhy := st.Previous, ""
	if rollTo != "" {
		keys, _ := release.TrustedKeys(home, c.envLookup())
		if err := release.VerifyInstalled(home, rollTo, keys); err != nil {
			rollTo, rollWhy = "", err.Error()
		}
	}
	exe, _ := os.Executable()
	auto := c.autoUpdateInForce(inv, exe)
	held := c.daemonUpdates(ctx)
	check := release.LastCheck(home, time.Now())
	refusals := release.Refusals(home)
	vs := release.Versions(home, release.RetainOptions{Running: []string{version}})
	// An entry point (a package manager's jk) with nothing installed: what its next command does.
	var entry string
	var entryRecord any
	if e := c.entry; e != nil {
		why := ""
		switch {
		case e.refused != "":
			entry = "this jk runs no home and installs none, and its commands fail: " + e.refused
		case e.home == "":
			why = c.entryNoInstall(inv)
			entry = "this jk runs as itself (" + why + ")"
		case e.unusable != "":
			why = c.entryNoInstall(inv)
			entry = "this jk runs as itself: " + e.home + " cannot be read (" + e.unusable + ")"
		default:
			why = c.entryNoInstall(inv)
			entry = "this jk installs jk into " + e.home + " at its next command, then runs that one"
			if why != "" {
				entry = "this jk runs as itself (" + why + "); jk self update installs jk into " + e.home
			}
		}
		entryRecord = map[string]any{"executable": e.exe, "home": e.home, "noInstall": why, "refused": e.refused, "unusable": e.unusable}
	}
	if d.Machine {
		type row struct {
			Version  string `json:"version"`
			Form     int    `json:"form,omitempty"`
			LastUsed int64  `json:"lastUsed,omitempty"`
			Selected int64  `json:"selected,omitempty"`
			Keep     string `json:"keep,omitempty"`
			Gone     string `json:"removedBy,omitempty"`
		}
		rows := []row{}
		for _, v := range vs {
			r := row{Version: v.Version, Form: v.Form, Keep: v.Keep, Gone: v.Gone}
			if !v.Managed {
				r.Form = 0
			}
			if !v.LastUsed.IsZero() {
				r.LastUsed = v.LastUsed.UnixMilli()
			}
			if !v.Selected.IsZero() {
				r.Selected = v.Selected.UnixMilli()
			}
			rows = append(rows, r)
		}
		var last any
		if !check.At.IsZero() {
			last = map[string]any{"at": check.At.UnixMilli(), "ok": check.OK, "why": check.Why}
		}
		_ = output.NewPrinter(c.stdout).Emit("self", output.F("version", version), output.F("form", release.Form), output.F("current", st.Current),
			output.F("previous", st.Previous), output.F("rollback", rollTo), output.F("rollbackRefused", rollWhy), output.F("staged", release.Staged(home)), output.F("autoUpdate", auto), output.F("daemonUpdates", held),
			output.F("lastCheck", last), output.F("refused", refusalRows(refusals)), output.F("versions", rows),
			output.F("executable", exe), output.F("home", home), output.F("entryPoint", entryRecord))
		return tui.ExitOK
	}
	t := con.OutTheme()
	cur := st.Current
	switch {
	case cur == "" && c.entry != nil:
		cur = "none"
	case cur == "":
		cur = "none (this jk was not installed by the installer)"
	}
	prev := rollTo
	switch {
	case rollWhy != "":
		prev = "none (jk " + st.Previous + " would be refused: " + rollWhy + ")"
	case prev == "":
		prev = "none"
	}
	lines := []string{tui.DetailRow(t, "Running", version+" at "+exe), tui.DetailRow(t, "Installed", cur), tui.DetailRow(t, "Rollback to", prev)}
	if entry != "" {
		lines = append(lines, tui.DetailRow(t, "Entry point", entry))
	}
	if s := release.Staged(home); s != "" {
		lines = append(lines, tui.DetailRow(t, "Staged", s+" (swapped in when no job runs)"))
	}
	lines = append(lines, tui.DetailRow(t, "Auto-update", auto))
	// The daemon's word, unless it is the same as this jk's (one line says why).
	if held != "" && strings.TrimPrefix(held, "off for this daemon ") != strings.TrimPrefix(auto, "off for this jk ") {
		lines = append(lines, tui.DetailRow(t, "Daemon", "auto-update "+held))
	}
	if !check.At.IsZero() {
		what := "up to date or staged"
		if !check.OK {
			what = "failed: " + check.Why
		}
		lines = append(lines, tui.DetailRow(t, "Last check", check.At.Local().Format("2006-01-02 15:04")+", "+what))
	}
	for _, r := range refusals {
		lines = append(lines, tui.DetailRow(t, "Refused", r.Version+" since "+r.At.Local().Format("2006-01-02 15:04")+": "+r.Why))
	}
	lines = append(lines, tui.DetailRow(t, "Home", home))
	if len(vs) > 0 {
		lines = append(lines, "", "Installed versions:")
	}
	for _, v := range vs {
		form := "-"
		if v.Managed {
			form = fmt.Sprintf("form %d", v.Form)
		}
		why := v.Keep
		if why == "" {
			why = t.Dim("removed at the next cleanup: " + v.Gone)
		}
		lines = append(lines, fmt.Sprintf("  %-10s %-7s %s", v.Version, form, why))
	}
	con.Out(lines...)
	return tui.ExitOK
}

// autoUpdateInForce says whether the background update is on for this jk, and when it is off, what
// turns it off: the machine's switch (JK_AUTO_UPDATE, [config] auto-update), CI=true, no network,
// or this jk not being one the update manages.
func (c *client) autoUpdateInForce(inv *args.Invocation, exe string) string {
	home := c.jkHome()
	env := c.envLookup()
	if !c.boolSetting(inv, "auto-update") {
		if v := env("JK_AUTO_UPDATE"); v != "" {
			return "off (JK_AUTO_UPDATE=" + v + ")"
		}
		return "off ([config] auto-update in " + filepath.Join(home, "config.toml") + ")"
	}
	if why := updatesOffBy(env); why != "" {
		return "off (" + why + ")"
	}
	if c.boolSetting(inv, "offline") {
		return "off (offline)"
	}
	_, keys, err := release.HomeRelease(home)
	if err != nil {
		return "off for this jk (" + err.Error() + ")"
	}
	if why := release.Eligible(home, version, exe, keys); why != "" {
		return "off for this jk (" + why + ")"
	}
	return "on"
}

// daemonUpdates is the background update as the running daemon holds it (protocol.StatusResult's
// Updates: its own setting, its starter's, or a connected client's or running job's), "" when no
// daemon runs. It starts none.
func (c *client) daemonUpdates(ctx context.Context) string {
	d, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeProbe})
	if err != nil {
		return ""
	}
	defer d.Close()
	var s protocol.StatusResult
	if d.Call(ctx, "daemon/status", protocol.StatusParams{}, &s) != nil {
		return ""
	}
	return s.Updates
}

// refusalRows are the refused versions as -O jsonl carries them.
func refusalRows(rs []release.Refusal) []map[string]any {
	out := []map[string]any{}
	for _, r := range rs {
		out = append(out, map[string]any{"version": r.Version, "at": r.At.UnixMilli(), "why": r.Why})
	}
	return out
}

func (c *client) cmdSelfUpdate(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	// From an entry point with nothing installed, the home is checked (and made, to install into)
	// before its config.toml is read: the keys found there join the trusted set.
	var entryHome release.Target
	if e := c.entry; e != nil && e.refused != "" {
		con.Fail("Update", e.refused)
		return tui.ExitConfig
	} else if e != nil && e.run == "" {
		var err error
		switch {
		case e.home == "":
			err = errors.New(noEntryHome)
		case inv.IsSet("check"):
			if err = release.CheckEntryHome(e.home); release.IsHomeRefusal(err) {
				err = &homeRefusal{err}
			}
		default:
			entryHome, err = prepareEntryHome(e.home)
		}
		var refused *homeRefusal
		if errors.As(err, &refused) {
			con.Fail("Update", refused.Error())
			return tui.ExitConfig
		}
		if err != nil {
			return c.fail(con, "Update", err.Error())
		}
	}
	cfg, note, err := c.releaseConfig()
	if err != nil {
		return c.fail(con, "Update", err.Error())
	}
	cfg.Wait = c.lockWait(con)
	if note != "" {
		con.Warn("Update", note)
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
	if cfg.Version != "" && !release.ValidVersion(cfg.Version) {
		return c.fail(con, "Update", fmt.Sprintf("%q is not a release version", cfg.Version))
	}
	if e := c.entry; e != nil && e.run == "" {
		return c.selfUpdateEntry(ctx, d.Machine, con, cfg, entryHome)
	}
	own, err := c.ownHome()
	if err != nil {
		return c.fail(con, "Update", err.Error())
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
	end(filepath.Join(own.Dir(), "versions", v), err)
	if err != nil {
		return c.fail(con, "Update", err.Error())
	}
	// A person's update overrides the background one: what it staged went with the activation, and
	// a version installed on purpose is no longer refused.
	_ = release.Unrefuse(own, v)
	c.updatePackPayloads(ctx, own, cfg.Base, con, d.Machine, c.boolSetting(inv, "verbose"))
	// The daemon is the old version's: a client refuses a daemon of another version, so it goes
	// now (its jobs finish) and the next command starts the new one.
	if r := c.stop(ctx, false, con, false); !r.ok {
		con.Warn("Update", "the daemon did not stop: "+r.msg+"; `jk daemon restart` before the next build")
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).Emit("self-update", output.F("from", have), output.F("to", v))
		return tui.ExitOK
	}
	msg := "jk " + v + " is installed in " + filepath.Join(own.Dir(), "bin")
	if have == v {
		msg = "jk " + v + " is installed already; reinstalled its files"
	} else if have != "" {
		msg = "Updated jk " + have + " → " + v
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Update", msg))
	// Compared as directories: os.Executable may spell the home through a link (macOS's /var is
	// /private/var) or a short name where Dir is its real path.
	if exe, err := os.Executable(); err == nil && !release.SameDir(filepath.Dir(exe), filepath.Join(own.Dir(), "bin")) {
		con.Hint("this jk runs from " + filepath.Dir(exe) + "; the update is in " + filepath.Join(own.Dir(), "bin"))
	}
	return tui.ExitOK
}

// selfUpdateEntry is jk self update from an entry point whose home has nothing installed: an
// install into the home, as the installers make one, from the site and keys a person's update
// reads (JK_RELEASES_URL and JK_RELEASE_KEYS included: a person typed it), on CI and with the off
// switch too. The next command runs the home's jk.
func (c *client) selfUpdateEntry(ctx context.Context, machine bool, con *tui.Console, cfg release.Config, t release.Target) int {
	cfg.Installed = version
	v, err := c.installEntry(ctx, t, cfg, true)
	var refused *homeRefusal
	if errors.As(err, &refused) {
		con.Fail("Update", refused.Error())
		return tui.ExitConfig
	}
	if err != nil {
		return c.fail(con, "Update", err.Error())
	}
	if machine {
		_ = output.NewPrinter(c.stdout).Emit("self-update", output.F("from", ""), output.F("to", v), output.F("home", t.Dir()))
		return tui.ExitOK
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Update", "jk "+v+" is installed in "+filepath.Join(t.Dir(), "bin")))
	return tui.ExitOK
}

func (c *client) cmdSelfRollback(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	own, err := c.ownHome()
	if err != nil {
		return c.fail(con, "Rollback", err.Error())
	}
	have := c.installedVersion()
	keys, err := c.trustedKeys(con, "Rollback")
	if err != nil {
		return c.fail(con, "Rollback", err.Error())
	}
	v, err := release.Rollback(own, c.lockWait(con), keys)
	if err != nil {
		return c.fail(con, "Rollback", err.Error())
	}
	// Left on purpose: the background update does not bring it back (the next release, or jk self
	// update <version>, does).
	if have != v {
		_ = release.Refuse(own, have, "jk self rollback left it", time.Now())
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

// updatePackPayloads follows a self-update with the packs the home uses: a binary loads only its
// own version's payload, so each pack whose payload this home fetched for another version has the
// new version's fetched now (a failure is a warning that the first build fetches it), and the
// payloads of versions that are neither current nor the rollback target are removed (said under
// verbose).
func (c *client) updatePackPayloads(ctx context.Context, own release.Owned, base string, con *tui.Console, machine, verbose bool) {
	home := own.Dir()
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
		dir, err := release.InstallOwnedPackPayload(ctx, own, release.PackFetch{Stub: stub, Payload: p, Base: base, Progress: step})
		end(dir, err)
		if err != nil {
			con.Warn("Update", fmt.Sprintf("the %s pack %s was not fetched (%v); the first build fetches it", p.Pack, p.Version, err))
		}
	}
	st := release.State(home)
	for _, gone := range release.PrunePackPayloads(own, func(v string) bool { return v == st.Current || v == st.Previous }) {
		if verbose && !machine {
			con.Out(con.OutTheme().Dim("removed the pack payload " + gone))
		}
	}
}
