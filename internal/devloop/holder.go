package devloop

import (
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/webreq"
)

// listener is one socket listening on a TCP port on this machine, as the OS lists it. id tells
// sockets apart across two looks (a socket inode, a pid with its address); pid is 0 and cmd ""
// when the OS does not say.
type listener struct {
	id   string
	addr string
	pid  int
	cmd  string
}

// Holder is a port something other than this run of the app listened on before the app started: its
// answers are not the app's. It stays held while every listener on the port is one of those; once
// one of them goes, or a new one appears (the app's own, beside the other's on another address),
// the port's answers may be the app's again.
type Holder struct {
	port   int
	before []listener
	// lookup is the OS's listener table (listeners); err when it cannot be read, and then the
	// port is held for as long as it answers.
	lookup func(port int, owners bool) ([]listener, error)
	every  time.Duration // probeEvery: how often Still looks
	// The last answer of Still and when it was given: a probe asks every 50 ms at first, and a
	// look at the table can be a process (lsof).
	at   time.Time
	last bool
}

// holderSettle is how long the check before a start waits for a listener to go: the previous run
// of the app, just stopped, may close its socket a moment after its process is reaped.
const holderSettle = 250 * time.Millisecond

// PortHolder is who listens on port before an app that is to serve there starts, nil when nobody
// does: MCP's run start judges its app's readiness by it as jk dev does.
func PortHolder(port int) *Holder { return takenBy(port, listeners, holderSettle, probeEvery) }

// Port is the port held.
func (h *Holder) Port() int { return h.port }

// takenBy reports who listens on port before the app starts: nil when nobody does (the common
// case costs one look at the OS's table, or one refused connection where there is none to read).
// A listener is given settle (holderSettle) to go; the holder found is looked at every every.
func takenBy(port int, lookup func(int, bool) ([]listener, error), settle, every time.Duration) *Holder {
	if port <= 0 {
		return nil
	}
	deadline := time.Now().Add(settle)
	for {
		ls, err := lookup(port, false)
		if err != nil {
			if !PortAnswers(port) {
				return nil
			}
			return &Holder{port: port, lookup: lookup, every: every}
		}
		if len(ls) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			if named, err := lookup(port, true); err == nil && len(named) > 0 {
				ls = named
			}
			return &Holder{port: port, before: ls, lookup: lookup, every: every}
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Still reports whether the port is still held by the listeners found before the start, looking
// at most every h.every. Only the goroutine that awaits the app's readiness calls it.
func (h *Holder) Still() bool {
	if h == nil {
		return false
	}
	if !h.at.IsZero() && time.Since(h.at) < h.every {
		return h.last
	}
	h.last, h.at = h.look(), time.Now()
	return h.last
}

func (h *Holder) look() bool {
	now, err := h.lookup(h.port, false)
	if err != nil || h.before == nil {
		return PortAnswers(h.port)
	}
	if len(now) == 0 {
		return false
	}
	for _, l := range now {
		if !slices.ContainsFunc(h.before, func(b listener) bool { return b.id == l.id }) {
			return false
		}
	}
	return true
}

// String names the holders: "pid 4242 (node server.js) on 127.0.0.1", or "another program" where
// the OS does not say.
func (h *Holder) String() string {
	var who []string
	for _, l := range h.before {
		if l.pid <= 0 {
			continue
		}
		s := "pid " + strconv.Itoa(l.pid)
		if l.cmd != "" {
			s += " (" + l.cmd + ")"
		}
		if l.addr != "" {
			s += " on " + l.addr
		}
		if !slices.Contains(who, s) {
			who = append(who, s)
		}
	}
	if len(who) == 0 {
		return "another program"
	}
	return strings.Join(who, ", ")
}

// takenNote is what the session says when the app's port is taken before it starts.
func (h *Holder) takenNote() string {
	return fmt.Sprintf("port %d is already taken by %s: the app may fail to bind it, and jk dev does not count that program's answers as the app's", h.port, h)
}

// localPort is the port of a ready URL on this machine (localhost, a loopback address, or the
// unspecified one), else 0: a probe of another host's port says nothing a local check can test.
func localPort(rawURL string) int {
	u, err := url.Parse(rawURL)
	if err != nil {
		return 0
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); !webreq.Loopback(host) && (ip == nil || !ip.IsUnspecified()) {
		return 0
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	n, err := strconv.Atoi(port)
	if err != nil || n <= 0 || n > 65535 {
		return 0
	}
	return n
}

// shortCmd trims a command line for a note.
func shortCmd(s string) string {
	return secrets.Shorten(strings.Join(strings.Fields(s), " "), 100)
}
