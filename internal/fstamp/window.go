package fstamp

import (
	"os"
	"sync"
	"time"
)

// The racy window is how long after a file's last write its stamp cannot vouch for its content: a
// write landing in the same timestamp tick as the one stamped leaves the stamp as it was. Two
// seconds (DefaultRacyWindow) covers the coarsest file systems in use (FAT's 2 s, ext3's and
// HFS+'s 1 s); a file system with fine timestamps needs only its tick, a few milliseconds, and a
// fixed 2 s made every build started within 2 s of the last one hash again everything that build
// wrote. Probe learns the tick of a directory's file system once, by writing a scratch file there
// and watching its modification time; WindowFor gives a stamp the window of its own file system
// (by device), and DefaultRacyWindow for one never probed, so nothing is trusted sooner than it
// was before on a file system that was not measured.

// minWindow is the least window a probe gives: well above any kernel timestamp tick (1–10 ms), and
// the time between a stat and the read it vouches for.
const minWindow = 50 * time.Millisecond

// probeSpan bounds one probe: past it with fewer than probeTicks tick boundaries seen, the file
// system's timestamps are taken to be coarse (DefaultRacyWindow).
const (
	probeSpan  = 40 * time.Millisecond
	probeTicks = 4
)

var probedWindows struct {
	mu     sync.Mutex
	byDev  map[uint64]time.Duration
	probed map[string]bool // directories probed (or being probed), whatever they gave
}

// WindowFor is the racy window of the file system s lives on: what a probe of a directory on the
// same device measured, else DefaultRacyWindow. A platform that names no device gets the default.
func WindowFor(s Stamp) time.Duration {
	if s.Dev == 0 {
		return DefaultRacyWindow
	}
	probedWindows.mu.Lock()
	w, ok := probedWindows.byDev[s.Dev]
	probedWindows.mu.Unlock()
	if !ok {
		return DefaultRacyWindow
	}
	return w
}

// RacyNow reports whether s, taken at taken, is too close to its last write to vouch for its
// content, under its own file system's window (WindowFor).
func (s Stamp) RacyNow(taken time.Time) bool { return s.Racy(taken, WindowFor(s)) }

// Probe measures the racy window of dir's file system once per device, writing and removing a
// scratch file in dir, and remembers it for WindowFor; a directory whose device is known, or that
// was probed already, costs one stat. It returns the device's window (DefaultRacyWindow when the
// probe could not write, or found the timestamps coarse or the clock of the file system's server
// off from this machine's).
func Probe(dir string) time.Duration {
	st, _, err := Stat(dir)
	if err != nil || st.Dev == 0 {
		return DefaultRacyWindow
	}
	probedWindows.mu.Lock()
	if w, ok := probedWindows.byDev[st.Dev]; ok {
		probedWindows.mu.Unlock()
		return w
	}
	if probedWindows.probed[dir] {
		probedWindows.mu.Unlock()
		return DefaultRacyWindow
	}
	if probedWindows.probed == nil {
		probedWindows.probed = map[string]bool{}
		probedWindows.byDev = map[uint64]time.Duration{}
	}
	probedWindows.probed[dir] = true
	probedWindows.mu.Unlock()
	w, ok := measure(dir)
	if !ok {
		return DefaultRacyWindow
	}
	probedWindows.mu.Lock()
	probedWindows.byDev[st.Dev] = w
	probedWindows.mu.Unlock()
	return w
}

// sample is one write of a probe: the wall clock before and after it, and the modification time
// read back.
type sample struct{ before, after, mtime time.Time }

// probes counts the scratch files measure wrote (tests).
var probes int

// measure writes a scratch file in dir again and again for up to probeSpan, reading its
// modification time after each write, and gives the window windowOf the samples make; ok is false
// when nothing could be written.
func measure(dir string) (w time.Duration, ok bool) {
	f, err := os.CreateTemp(dir, ".jk-stamp-probe-*")
	if err != nil {
		return 0, false
	}
	name := f.Name()
	defer func() {
		_ = f.Close()
		_ = os.Remove(name)
	}()
	probedWindows.mu.Lock()
	probes++
	probedWindows.mu.Unlock()
	start := time.Now()
	var samples []sample
	buf := []byte{0}
	distinct := 0
	for time.Since(start) < probeSpan {
		before := time.Now()
		buf[0]++
		if _, err := f.WriteAt(buf, 0); err != nil {
			return 0, false
		}
		fi, err := f.Stat()
		if err != nil {
			return 0, false
		}
		samples = append(samples, sample{before, time.Now(), fi.ModTime()})
		if n := len(samples); n == 1 || !samples[n-1].mtime.Equal(samples[n-2].mtime) {
			distinct++
		}
		if distinct > 4*probeTicks && time.Since(start) > probeSpan/4 {
			break
		}
	}
	return windowOf(samples), true
}

// windowOf is the window a probe's samples give: four times the longest span of wall time over
// which the modification time stood still (a lower bound of the tick), at least minWindow, plus how
// far the file system's clock ran from this one; DefaultRacyWindow (plus that) when no time read
// had a fraction of a second (a file system of 1 s or 2 s) or fewer than probeTicks ticks went by.
func windowOf(samples []sample) time.Duration {
	var (
		longest    time.Duration
		ticks      int
		fractional bool
		skew       time.Duration
		since      time.Time
	)
	for i, s := range samples {
		if s.mtime.Nanosecond() != 0 {
			fractional = true
		}
		// A local file system's clock is this one (its coarse reading lags by under a tick); a
		// server's may not be: the window grows by how far its time ran from ours.
		if d := s.before.Sub(s.mtime); d > minWindow && d > skew {
			skew = d
		}
		if d := s.mtime.Sub(s.after); d > minWindow && d > skew {
			skew = d
		}
		if i == 0 || !s.mtime.Equal(samples[i-1].mtime) {
			if i > 0 {
				ticks++
			}
			since = s.before
			continue
		}
		if span := s.after.Sub(since); span > longest {
			longest = span
		}
	}
	if !fractional || ticks < probeTicks {
		if !fractional && skew <= DefaultRacyWindow {
			skew = 0 // a whole-second time lags the write by up to its granularity: no skew
		}
		return DefaultRacyWindow + skew
	}
	return min(max(4*longest, minWindow), DefaultRacyWindow) + skew
}

// forgetWindows drops every probed window (tests).
func forgetWindows() {
	probedWindows.mu.Lock()
	probedWindows.byDev, probedWindows.probed = nil, nil
	probedWindows.mu.Unlock()
}
