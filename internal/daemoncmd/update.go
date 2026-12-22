package daemoncmd

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// The daemon's background update of an installer's home (docs/design/release.md, "Updates without
// asking"): a check when the last one is old enough, the newest release fetched, verified and
// staged (release.Updater), and swapped in at an idle boundary (release.SwapStaged, through
// daemon.Config.AtIdle).

const (
	// updateEvery is how old the last check must be for the next.
	updateEvery = 4 * time.Hour
	// updateJitter spreads the checks of many machines over the site.
	updateJitter = 30 * time.Minute
	// updateFirst is the first check's delay after start (plus up to as much again), so it never
	// competes with the build that started the daemon.
	updateFirst = 2 * time.Minute
	// updateRetry is the delay after a check that failed.
	updateRetry = time.Hour
)

// autoUpdate says whether the background update is on for home, and when it is off, why: the
// machine's off switch or CI set (release.UpdatesOff), or no network (JK_OFFLINE, [config]
// offline). ci reports that CI is what turns it off, which holds the cleanup too.
func autoUpdate(home string, lookup func(string) (string, bool)) (on bool, why string, ci bool) {
	if why, ci := release.UpdatesOff(home, lookup); why != "" {
		return false, why, ci
	}
	cfg, err := workspace.LoadConfig(workspace.ConfigOptions{UserFile: filepath.Join(home, "config.toml"), Env: lookup})
	if err != nil {
		return false, err.Error(), false
	}
	if cfg.Bool("offline") {
		s, _ := cfg.Lookup("offline")
		return false, "offline (" + release.SettingSource(s) + ")", false
	}
	return true, "", false
}

// updates runs the background update of a daemon of version from exe serving home: nil when this
// daemon must not update the home (said once in the log).
type updates struct {
	home, version, exe string
	// own is home as this daemon's binary owns it (release.Own): what every write goes through.
	own release.Owned
	// startedOff is the off switch of the client that started this daemon (--updates-off), held
	// for its life.
	startedOff string
	log        *slog.Logger
	lookup     func(string) (string, bool)
	daemon     atomic.Pointer[daemon.Daemon]
	cancel     context.CancelFunc
	done       chan struct{}
}

// newUpdates is the background update of this daemon, or nil and why it has none.
func newUpdates(home, version string, log *slog.Logger) (*updates, string) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err.Error()
	}
	// Only the home this binary is installed in is recovered, marked or updated; a daemon whose
	// JK_HOME names another runs as the binary it is.
	own, err := release.Own(home, exe)
	if err != nil {
		log.Info("no background update", "why", err.Error())
		return nil, err.Error()
	}
	if r, err := release.Recover(own); err != nil {
		log.Error("an interrupted change of the current jk", "err", err.Error())
	} else if r.Warning != "" {
		log.Warn("an interrupted change of the current jk", "warning", r.Warning)
	}
	// The cleanup keeps this version while this daemon lives (its packs are read there).
	_ = release.MarkInUse(own, version)
	keys, err := release.HomeKeys(own.Dir())
	if err != nil {
		log.Info("no background update", "why", err.Error())
		return nil, err.Error()
	}
	if why := release.Eligible(home, version, exe, keys); why != "" {
		log.Info("no background update", "why", why)
		return nil, why
	}
	release.TouchUsed(own, version, time.Now())
	return &updates{home: own.Dir(), own: own, version: version, exe: exe, log: log, lookup: os.LookupEnv}, ""
}

// inForce is daemon/status's word on the background update: "on", or "off (why)".
func (u *updates) inForce() string {
	if why, _ := u.switchOff(); why != "" {
		return "off (" + why + ")"
	}
	return "on"
}

// switchOff is why the background update is off now ("" on), and whether CI=true is the cause:
// the home's config and this daemon's environment (read again at every check and swap, so turning
// it off needs no restart), then every connected client's environment (HelloParams.UpdatesOff).
func (u *updates) switchOff() (string, bool) {
	ok, why, onCI := autoUpdate(u.home, u.lookup)
	if ok {
		if u.startedOff != "" {
			return "started by a client with " + u.startedOff, ci.Cause(u.startedOff)
		}
		if d := u.daemon.Load(); d != nil {
			if held := d.UpdatesHeldBy(); held != "" {
				return "a connected client has " + held, ci.Cause(held)
			}
		}
		return "", false
	}
	return why, onCI
}

// on reports whether the update may fetch, stage or swap now.
func (u *updates) on() bool {
	why, _ := u.switchOff()
	if why != "" {
		u.log.Info("background update off", "why", why)
	}
	return why == ""
}

// start begins the checks.
func (u *updates) start() {
	ctx, cancel := context.WithCancel(context.Background())
	u.cancel, u.done = cancel, make(chan struct{})
	go func() {
		defer close(u.done)
		u.loop(ctx)
	}()
}

// stop ends the checks, waiting for one in flight to notice.
func (u *updates) stop() {
	if u.cancel != nil {
		u.cancel()
		<-u.done
	}
}

func (u *updates) loop(ctx context.Context) {
	fixed := updateEveryFixed()
	jitter := func(d time.Duration) time.Duration {
		if fixed > 0 || d <= 0 {
			return 0
		}
		return rand.N(d)
	}
	every, first, retry := updateEvery, updateFirst, updateRetry
	if fixed > 0 {
		every, first, retry = fixed, fixed, fixed
	}
	// The first check: when the last is old enough, shortly after start; else when it will be.
	wait := first + jitter(first)
	if last := release.LastCheck(u.home, time.Now()); !last.At.IsZero() {
		next := every
		if !last.OK {
			next = retry
		}
		if until := time.Until(last.At.Add(next)); until > wait {
			wait = until + jitter(updateJitter)
		}
	}
	for {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		wait = every + jitter(updateJitter)
		if !u.on() {
			continue
		}
		if err := u.check(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			wait = retry + jitter(updateJitter)
		}
	}
}

// check is one check; a version staged is swapped in at once when no job runs.
func (u *updates) check(ctx context.Context) error {
	// The site and the keys are the home's and the binary's only (release.HomeRelease): never
	// this daemon's environment, which is whatever its first client had.
	base, keys, err := release.HomeRelease(u.home)
	if err != nil {
		release.RecordCheck(u.own, time.Now(), err)
		u.log.Warn("background update check", "err", err.Error())
		return err
	}
	up := release.Updater{Config: release.Config{Home: u.own, Base: base, Keys: keys}, Running: u.version}
	t0 := time.Now()
	res, err := up.Check(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	release.RecordCheck(u.own, t0, err)
	if res.Warning != "" {
		u.log.Warn("background update", "warning", res.Warning) // recorded for the person by the check
	}
	v := res.Staged
	switch {
	case err != nil && v == "":
		u.log.Warn("background update check", "err", err.Error())
		return err
	case err != nil:
		u.log.Warn("background update check", "err", err.Error(), "staged", v)
	case v != "":
		u.log.Info("background update staged", "version", v, "tookMs", time.Since(t0).Milliseconds())
	default:
		u.log.Info("background update: up to date", "version", u.version)
	}
	if v != "" {
		if d := u.daemon.Load(); d != nil {
			d.RunAtIdle()
		}
	}
	return nil
}

// atIdle is daemon.Config.AtIdle, run while no job runs and none can start: the staged version
// swapped in, and true (stop) when it was; else the cleanup of the installed versions, unless
// CI=true holds the update off.
func (u *updates) atIdle() bool {
	why, ci := u.switchOff()
	if release.Staged(u.home) != "" && why == "" {
		sw, err := release.SwapStaged(u.own)
		switch {
		case release.IsBusy(err):
			// Only tried: another holds the lock (a person's jk self update, an installer). The
			// staged version waits for the next idle boundary.
			u.log.Info("background update swap: later", "why", err.Error())
			return false
		case err != nil:
			// Undone: the staged version is dropped, and the next check fetches it again.
			u.log.Error("background update swap", "err", err.Error())
			_ = release.DropStaged(u.own)
			return false
		}
		if sw.To != "" {
			u.log.Info(fmt.Sprintf("swapped in jk %s (was %s); the next client runs it", sw.To, sw.From))
			return true
		}
	}
	if !ci {
		u.retain()
	}
	return false
}

// updateNow answers daemon/update: a client met a project of form p.Form, newer than its own. The
// same rules as the background update's (the off switch, CI, a client's switch: switchOff; the
// home's site and keys), a release that reaches the form staged (release.StageForForm, which asks
// the site at most once per release.FormCheckEvery), and the swap at an idle boundary
// (RunAtIdle, atIdle): never while a job runs, the next one held off while it happens. The client
// asks again while the answer is waiting.
func (u *updates) updateNow(ctx context.Context, p protocol.UpdateParams) protocol.UpdateResult {
	if why, _ := u.switchOff(); why != "" {
		return protocol.UpdateResult{State: "off", Why: why}
	}
	base, keys, err := release.HomeRelease(u.home)
	if err != nil {
		return protocol.UpdateResult{State: "failed", Why: err.Error()}
	}
	now := time.Now()
	st, err := release.StageForForm(ctx, &release.Updater{Config: release.Config{Home: u.own, Base: base, Keys: keys}, Running: u.version}, p.Form, now)
	switch {
	case err != nil:
		return protocol.UpdateResult{State: "failed", Why: err.Error()}
	case st.Refused != nil:
		return protocol.UpdateResult{State: "refused", Version: st.Refused.Version, At: st.Refused.At.UnixMilli(), Why: st.Refused.Why}
	case st.Staged == "":
		r := protocol.UpdateResult{State: "none", Why: st.CheckFailed}
		if !st.Checked.IsZero() {
			r.At = st.Checked.UnixMilli()
		}
		return r
	}
	d := u.daemon.Load()
	if d == nil {
		return protocol.UpdateResult{State: "waiting", Version: st.Staged}
	}
	ran := d.RunAtIdle()
	if cur := release.State(u.home).Current; cur == st.Staged {
		u.log.Info("updated for a project's form", "form", p.Form, "version", cur)
		return protocol.UpdateResult{State: "swapped", Version: cur}
	} else if ran {
		return protocol.UpdateResult{State: "failed", Why: fmt.Sprintf("jk %s was staged, and the swap left jk %s current (the daemon's log says why)", st.Staged, cur)}
	}
	return protocol.UpdateResult{State: "waiting", Version: st.Staged, Jobs: len(d.LiveJobs())}
}

// retain is the cleanup of the home's installed versions (release.Retain).
func (u *updates) retain() {
	gone, err := release.Retain(u.own, release.RetainOptions{Running: []string{u.version}}, false)
	if release.IsBusy(err) {
		return // the next idle boundary
	}
	for _, v := range gone {
		u.log.Info("removed an installed version", "version", v.Version, "why", v.Gone)
	}
	if err != nil {
		u.log.Warn("removing installed versions", "err", err.Error())
	}
}
