package tui

import (
	"io"
	"sync"
	"time"

	"jumpkick.build/jk/internal/term"
)

// StatusProtocol is how the terminal is told what jk is doing.
type StatusProtocol uint8

// The status protocols; a session speaks exactly one.
const (
	StatusNone StatusProtocol = iota
	StatusOSC7501
	StatusOSC94
)

// Probe timings: how long the replies may take, and the quiet gap that ends a burst.
const (
	probeWait = 150 * time.Millisecond
	replyGap  = 20 * time.Millisecond
)

// DetectStatusProtocol settles the protocol once per process: nothing when OSC is off; the probe
// (the OSC 7501 query, then device attributes; whichever reply comes first decides) when
// askable — a live stdout, a terminal stdin, no multiplexer in between — and OSC 9;4 otherwise.
func DetectStatusProtocol(oscOn, askable bool, s term.Session) StatusProtocol {
	if !oscOn {
		return StatusNone
	}
	if !askable || s == nil || !s.Live() {
		return StatusOSC94
	}
	guard := s.Enter(term.ModePlanKeys)
	defer guard.Close()
	if _, err := io.WriteString(s.Out(), term.StatusQuery+term.DeviceAttributes); err != nil {
		return StatusOSC94
	}
	if term.AnswerStatusProbe(s.ReadReply(probeWait, replyGap)) == term.StatusSupported {
		return StatusOSC7501
	}
	return StatusOSC94
}

// Multiplexed reports whether a multiplexer sits between jk and the terminal (tmux, screen),
// whose passthrough would swallow or misroute a probe's replies.
func Multiplexed(getenv func(string) string) bool {
	return getenv("TMUX") != "" || getenv("STY") != ""
}

// TerminalStatus is the one reporter every live region goes through (the earlier client's TerminalStatus):
// working with a percentage while a region paints, working without one between regions, and at
// the end done, error, or idle after a cancel. A report identical to the last is not sent again.
type TerminalStatus struct {
	mu    sync.Mutex
	proto StatusProtocol
	last  string
	began bool
}

// NewTerminalStatus reports in proto.
func NewTerminalStatus(proto StatusProtocol) *TerminalStatus { return &TerminalStatus{proto: proto} }

// Encode is r in the session's protocol, or "" when nothing should be sent.
func (s *TerminalStatus) Encode(r term.Report) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var seq string
	switch s.proto {
	case StatusOSC7501:
		seq, _ = term.OSC7501(r)
	case StatusOSC94:
		seq = term.OSC94(r)
	}
	if seq == "" || seq == s.last {
		return ""
	}
	s.began = true
	s.last = seq
	return seq
}

// Working is a frame's report: percent done, or -1 when unknown.
func (s *TerminalStatus) Working(percent int) string {
	if percent < 0 {
		return s.Encode(term.Working())
	}
	return s.Encode(term.WorkingAt(percent))
}

// Exit is what the terminal keeps when the command ends with code: done on success, idle after an
// interrupt, error otherwise. Nothing when no report was ever sent.
func (s *TerminalStatus) Exit(code int) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	began := s.began
	s.mu.Unlock()
	if !began {
		return ""
	}
	switch code {
	case ExitOK:
		return s.Encode(term.Done())
	case ExitInterrupted, 143, 129:
		return s.Encode(term.Idle())
	}
	return s.Encode(term.ErrorReport())
}
