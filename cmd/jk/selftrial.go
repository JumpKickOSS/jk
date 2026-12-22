package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"jumpkick.build/jk/cmd/jk/internal/clientcfg"
	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// The client's part of the background update (docs/design/release.md, "Updates without asking"):
// the daemon swaps a new release in when no job runs; the first invocations of the new version
// read <home>/versions/trial (the one cost every invocation pays: a read of a file that is absent
// but for them), say once that jk was updated, and prove the version reaches its daemon. One that
// does not hands the same proof to the version before (the probe). When that one passes, the new
// one gets a second try (retry), and is refused only when it fails again; when the version before
// fails as well the cause is the machine, and the new one is put back.

// selfTrial is what the trial file says to this invocation.
type selfTrial struct {
	release.Trial
	own release.Owned
	// rerun runs argv again with the restored executable (exec on Unix, a child on Windows) and
	// does not return when it can; nil (a test's client) only rolls back.
	rerun func(exe string, argv []string) error
}

// readSelfTrial reads the trial file of own for this version: a swap to it not yet proved, a
// probe it is to run, a rollback to it or a warning for it not yet said. Nil otherwise (no file:
// every invocation but those; and a home this jk does not own: Own).
func readSelfTrial(own release.Owned) *selfTrial {
	if own.IsZero() {
		return nil
	}
	t, ok := release.ReadTrial(own.Dir())
	if !ok {
		return nil
	}
	switch {
	case (t.Kind == "trial" || t.Kind == "retry" || t.Kind == "warn") && t.To == version,
		(t.Kind == "probe" || t.Kind == "rolledback") && t.From == version:
		return &selfTrial{Trial: t, own: own}
	}
	return nil
}

// sayTrial shows, once, what the trial file holds for this invocation through its first console: a
// notice that jk was updated (`jk 0.74.1 (was 0.74.0)`; a "self-updated" record under -O jsonl),
// the warning that the version tried was refused, or a warning the daemon left.
func (c *client) sayTrial(con *tui.Console, d output.Decision, out interface{ Write([]byte) (int, error) }) {
	st := c.trial
	if st == nil && c.recovered == "" && c.own.IsZero() {
		return
	}
	c.trialSaid.Do(func() {
		if c.recovered != "" {
			con.Warn("Update", c.recovered)
		}
		// The notice stands on its own: an invocation that found the lock busy left it, and the
		// trial it came with may be over by the next.
		if from, ok := release.TakeNotice(c.own, version); ok {
			if d.Machine {
				_ = output.NewPrinter(out).Emit("self-updated", output.F("from", from), output.F("to", version))
			} else {
				note := fmt.Sprintf("jk %s (was %s)", version, from)
				if d.Agent {
					c.updatedNote = note // the verdict carries it when it replaces these lines
				}
				con.Err(con.ErrTheme().Dim(note))
			}
		}
		if st == nil {
			return
		}
		switch st.Kind {
		case "rolledback":
			if _, ok := release.TakeRolledBack(st.own, version); ok {
				con.Warn("Update", fmt.Sprintf("jk %s could not reach its daemon (%s) where jk %s can; back on %s, and %s is skipped until a newer release or jk self update %s",
					st.To, st.Why, st.From, st.From, st.To, st.To))
			}
		case "warn":
			if w, ok := release.TakeWarning(st.own, version); ok {
				con.Warn("Update", w)
			}
		}
	})
}

// trialDial is dial proving a version on trial, or running the probe for one: the first dial
// allowed to start a daemon decides. A failure that is this command's own cancellation decides
// nothing.
func (c *client) trialDial(dial Dialer) Dialer {
	return func(ctx context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error) {
		d, h, err := dial(ctx, r)
		st := c.trial
		if err != nil && ctx.Err() != nil {
			return d, h, err
		}
		if st == nil || !r.Spawn {
			if err != nil && r.Spawn {
				if c.own.IsZero() {
					return d, h, err
				}
				keys, _ := release.TrustedKeys(c.own.Dir(), c.envLookup())
				return d, h, rollbackHint(c.own.Dir(), keys, err)
			}
			return d, h, err
		}
		switch {
		case (st.Kind == "trial" || st.Kind == "retry") && err == nil:
			_ = release.PassTrial(st.own, version)
			c.trial = nil
		case st.Kind == "retry":
			// The second try fails as the first did, where the version before passed: refused, and
			// the version before runs this command again (and says so).
			from, rerr := release.Retried(st.own, version, err.Error())
			c.trial = nil
			if rerr != nil {
				return d, h, fmt.Errorf("%w (rolling jk %s back failed too: %v)", err, version, rerr)
			}
			if st.rerun != nil {
				term.Shutdown()
				rerr = st.rerun(homeExe(st.own), os.Args)
			}
			return d, h, fmt.Errorf("jk %s could not reach its daemon a second time (%v); jk %s is restored: run the command again (%v)", version, err, from, rerr)
		case st.Kind == "trial":
			// The version before runs this command again, and with it the same dial: the probe.
			from, rerr := release.RollBack(st.own, version, err.Error())
			c.trial = nil
			if rerr != nil {
				_ = release.PassTrial(st.own, version) // no retry at every invocation
				return d, h, fmt.Errorf("%w (rolling jk %s back failed too: %v)", err, version, rerr)
			}
			if st.rerun != nil {
				term.Shutdown()
				rerr = st.rerun(homeExe(st.own), os.Args)
			}
			return d, h, fmt.Errorf("jk %s could not reach its daemon (%v); jk %s, restored, tries the same: run the command again (%v)", version, err, from, rerr)
		case st.Kind == "probe" && err == nil:
			// The version before passes where the new one failed once: the new one gets its second
			// try, and runs this command again (a relay that has read from its agent cannot: it
			// goes on here, and the next invocation tries).
			perr := release.ProbePassed(st.own, version, st.To)
			c.trial = nil
			if perr == nil && st.rerun != nil {
				if d != nil {
					_ = d.Close()
				}
				term.Shutdown()
				rerr := st.rerun(homeExe(st.own), os.Args)
				return nil, nil, fmt.Errorf("jk %s is tried a second time: run the command again (%v)", st.To, rerr)
			}
		case st.Kind == "probe":
			// The version before fails as well: the machine's doing, so nothing is refused. The
			// version before the trial stays current (the safe one); the new one is tried again a
			// day later, and the person sees both failures once, as this command's error.
			why, perr := release.ProbeFailed(st.own, version, st.To, err.Error())
			c.trial = nil
			if perr == nil && why != "" {
				return d, h, fmt.Errorf("jk %s could not reach its daemon (%s), and neither can jk %s here (%v): the cause is this machine, not the release; jk %s stays current, and jk %s is tried again in a day (jk self update %s tries it now)",
					st.To, why, version, err, version, st.To, st.To)
			}
		}
		return d, h, err
	}
}

// rollbackHint is err, a failure to reach the daemon, naming jk self rollback when the home has a
// version it would accept to go back to.
func rollbackHint(home string, keys release.Keys, err error) error {
	prev := release.State(home).Previous
	if prev == "" || prev == version || release.VerifyInstalled(home, prev, keys) != nil {
		return err
	}
	return fmt.Errorf("%w; jk self rollback makes jk %s current again", err, prev)
}

// homeExe is the executable in the owned home's bin this invocation runs as (jkx when it was
// called so): the only binary of a home a jk runs again.
func homeExe(own release.Owned) string {
	home := own.Dir()
	name := args.BaseName(os.Args[0])
	if name != args.JkxName {
		name = "jk"
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(home, "bin", name)
}

// staleReexecEnv marks a jk run again as the home's current version, so it is never run again.
const staleReexecEnv = "JK_STALE_REEXEC"

// homeDial is dial with what this client tells the daemon of the background update: its own off
// switch (HelloParams.UpdatesOff), and that it is no longer the home's current version. A jk the
// background update replaced while it ran (an agent's long-lived jk mcp, or a command started a
// moment before the swap) is stale: a connect from it would drain the current version's daemon. It
// runs itself again as the current version instead, when it has done nothing yet; the MCP relay,
// which has, connects without draining (a probe) and starts the current version's daemon.
func (c *client) homeDial(dial Dialer) Dialer {
	return func(ctx context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error) {
		r.UpdatesOff = updatesOffBy(c.envLookup())
		if r.Purpose == protocol.PurposeConnect && c.stale() {
			if !c.relaying && c.rerun != nil {
				term.Shutdown()
				_ = os.Setenv(staleReexecEnv, version)
				err := c.rerun(homeExe(c.own), os.Args)
				return nil, nil, fmt.Errorf("jk %s is no longer the current jk (%s), and running that failed: %w", version, release.State(c.own.Dir()).Current, err)
			}
			r.Purpose, r.Exe = protocol.PurposeProbe, homeExe(c.own)
		}
		return dial(ctx, r)
	}
}

// stale reports whether this jk is the home's installed one (it runs from <home>/bin) and the home's
// current version is another: the background update swapped while it ran.
func (c *client) stale() bool {
	if c.staleChecked {
		return c.isStale
	}
	c.staleChecked = true
	if c.own.IsZero() || c.reexeced {
		return false
	}
	cur := release.State(c.own.Dir()).Current
	if cur == "" || cur == version {
		return false
	}
	exe, err := executable()
	if err != nil {
		return false
	}
	if r, err := osfile.EvalLinks(exe); err == nil {
		exe = r
	}
	c.isStale = release.SameDir(filepath.Dir(exe), filepath.Join(c.own.Dir(), "bin"))
	return c.isStale
}

// executable is os.Executable (a test's stand-in for the running jk).
var executable = os.Executable

// updatesOffBy is the setting of this environment that turns the background update off ("" none):
// JK_AUTO_UPDATE false, or CI set (ci.Detect: a CI's release is the project's form's, chosen per
// invocation, never the background update's).
func updatesOffBy(env func(string) string) string {
	if v := env("JK_AUTO_UPDATE"); v != "" {
		if on, ok := clientcfg.ParseBool(v); ok && !on {
			return "JK_AUTO_UPDATE=" + v
		}
	}
	if cause, onCI := ci.Detect(env); onCI {
		return cause
	}
	return ""
}
