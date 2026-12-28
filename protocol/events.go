package protocol

import (
	"encoding/json"
	"fmt"
)

// RootMember names the workspace root (or the only project) wherever a member is named.
const RootMember = "."

// MethodJobEvent is the notification every job event travels in.
const MethodJobEvent = "job/event"

// EventHeader leads every job event: the job, the event's place in the job's stream, its type,
// and optionally the milliseconds since the job started.
type EventHeader struct {
	Job  int64  `json:"job"`
	Seq  int64  `json:"seq"`
	Type string `json:"type"`
	T    int64  `json:"t,omitempty"`
}

// Header returns the header; it lets every event type satisfy JobEvent by embedding.
func (h *EventHeader) Header() *EventHeader { return h }

// JobEvent is any job/event payload.
type JobEvent interface {
	Header() *EventHeader
	// EventType is the type token this Go type is sent under.
	EventType() string
}

// Stamp fills an event's header for sending: its job, its sequence number and its type token.
func Stamp(e JobEvent, job, seq int64) JobEvent {
	h := e.Header()
	h.Job, h.Seq, h.Type = job, seq, e.EventType()
	return e
}

// StepRef names a step: step is unique within its member.
type StepRef struct {
	Member string `json:"member"`
	Step   string `json:"step"`
}

// Holder is a job holding memory a queued job waits for.
type Holder struct {
	Job   int64  `json:"job"`
	Verb  string `json:"verb"`
	Dir   string `json:"dir"`
	Since int64  `json:"since"`
}

// JobQueued: the job waits before it can run.
type JobQueued struct {
	EventHeader
	Origin   string   `json:"origin,omitempty"`
	Reason   string   `json:"reason"` // "memory" or "cache"
	Ahead    int      `json:"ahead"`
	WaitedMs int64    `json:"waitedMs"`
	Holders  []Holder `json:"holders,omitempty"`
}

// JobStarted: the job was admitted.
type JobStarted struct {
	EventHeader
	Origin      string `json:"origin,omitempty"`
	Verb        string `json:"verb"`
	Dir         string `json:"dir"`
	BuildNumber int64  `json:"buildNumber,omitempty"`
	DetailsPath string `json:"detailsPath,omitempty"`
	EtaMs       *int64 `json:"etaMs,omitempty"`
}

// JobSuspended: the job was stopped (Ctrl-Z).
type JobSuspended struct{ EventHeader }

// JobResumed: the job runs again after SuspendedMs.
type JobResumed struct {
	EventHeader
	SuspendedMs int64 `json:"suspendedMs"`
}

// JobFinished is the job's last event.
type JobFinished struct {
	EventHeader
	Outcome JobOutcome `json:"outcome"`
}

// Phase is a coarse phase of the job (open vocabulary).
type Phase struct {
	EventHeader
	Phase  string `json:"phase"`
	Status string `json:"status"` // started, finished, skipped, failed
	Label  string `json:"label,omitempty"`
}

// Note is a run-level fact the user keeps. Kind says who reads it: "" is operational (what jkd
// did on the job's behalf: a lock written, a download, a wait), for agents and a verbose
// terminal; NoteNetwork is a registry's traffic (rate limits, cooldowns, a mirror asked), which a
// person's terminal shows when the run failed; NoteResult is the answer of the verb the person
// ran (jk lock's "up to date"), which it always shows. Every channel for agents carries every
// note whatever its kind.
type Note struct {
	EventHeader
	Text string `json:"text"`
	Kind string `json:"kind,omitempty"`
}

// Kinds of a Note.
const (
	NoteNetwork = "network"
	NoteResult  = "result"
)

// Plan is the whole plan, once, before the first step.
type Plan struct {
	EventHeader
	Members []PlanMember `json:"members,omitempty"`
	Weight  int64        `json:"weight"`
}

// PlanMember is one member of the plan.
type PlanMember struct {
	Member string     `json:"member"`
	Name   string     `json:"name"`
	Packs  []string   `json:"packs,omitempty"`
	Weight int64      `json:"weight"`
	Cached bool       `json:"cached,omitempty"`
	Steps  []PlanStep `json:"steps,omitempty"`
}

// PlanStep is one step of a planned member.
type PlanStep struct {
	Step  string `json:"step"`
	Kind  string `json:"kind"`
	Label string `json:"label,omitempty"`
	Stage string `json:"stage,omitempty"`
}

// MemberStarted: a member's steps begin.
type MemberStarted struct {
	EventHeader
	Member string `json:"member"`
}

// MemberFinished: a member's steps are done.
type MemberFinished struct {
	EventHeader
	Member     string `json:"member"`
	Status     string `json:"status"` // succeeded, failed, cancelled, skipped
	DurationMs int64  `json:"durationMs"`
}

// StepStarted: a step starts, with its progress budget.
type StepStarted struct {
	EventHeader
	StepRef
	Kind  string `json:"kind"`
	Ticks int64  `json:"ticks,omitempty"`
}

// StepProgress: a step's progress against its budget.
type StepProgress struct {
	EventHeader
	StepRef
	Done  int64 `json:"done"`
	Total int64 `json:"total"`
}

// StepLabel: a step's current one-line account.
type StepLabel struct {
	EventHeader
	StepRef
	Text string `json:"text"`
	// Phase, when set, is the part of the step that begins now (StepPhase names them), in jk's
	// words: the label its tool or pack gave the step stands.
	Phase string `json:"phase,omitempty"`
}

// The parts of a step whose output is an installer's tree (OutputDecl store marked).
const (
	PhaseRun     = "run"     // its tool ran
	PhaseSave    = "save"    // jk read the tree and kept it
	PhaseRestore = "restore" // jk laid the kept tree down; no tool ran
)

// StepPhase is what one part of a step took.
type StepPhase struct {
	Phase      string `json:"phase"`
	DurationMs int64  `json:"durationMs"`
	// Files and Bytes are what was kept or laid down.
	Files int64 `json:"files,omitempty"`
	Bytes int64 `json:"bytes,omitempty"`
}

// StepWaiting: a step waits for something; an empty For says the wait of a running step ended.
type StepWaiting struct {
	EventHeader
	StepRef
	For string `json:"for"`
}

// StepFinished: a step's terminal.
type StepFinished struct {
	EventHeader
	StepRef
	Status string `json:"status"` // succeeded, failed, cached, skipped, cancelled
	// Key is the action key (64 hex) the step was looked up and stored under.
	Key string `json:"key,omitempty"`
	// Restored, with status cached: the outputs were laid down from the CAS (false: they were
	// already current on disk).
	Restored    bool   `json:"restored,omitempty"`
	DurationMs  int64  `json:"durationMs"`
	WaitMs      int64  `json:"waitMs,omitempty"`
	Label       string `json:"label,omitempty"`
	PredictedMs int64  `json:"predictedMs,omitempty"`
	Rung        string `json:"rung,omitempty"`
	// Phases are the parts of a step whose output is an installer's tree, in the order they ran:
	// its tool's time apart from jk's own. Absent when the tree was current.
	Phases []StepPhase `json:"phases,omitempty"`
}

// Output is one line of output, a step's or (with no member and step) the job's.
type Output struct {
	EventHeader
	Member string `json:"member,omitempty"`
	Step   string `json:"step,omitempty"`
	Stream string `json:"stream,omitempty"` // stdout, stderr
	Line   string `json:"line"`
}

// DiagnosticEvent carries one diagnostic.
type DiagnosticEvent struct {
	EventHeader
	Member     string     `json:"member,omitempty"`
	Step       string     `json:"step,omitempty"`
	Diagnostic Diagnostic `json:"diagnostic"`
}

// TestContainer: a test container finished.
type TestContainer struct {
	EventHeader
	StepRef
	Result TestContainerResult `json:"result"`
}

// TestCase: a test case finished.
type TestCase struct {
	EventHeader
	StepRef
	Result TestResult `json:"result"`
}

// Progress is the whole job's progress.
type Progress struct {
	EventHeader
	Done         int64  `json:"done"`
	Total        int64  `json:"total"`
	Phase        string `json:"phase,omitempty"`
	MembersDone  int    `json:"membersDone,omitempty"`
	MembersTotal int    `json:"membersTotal,omitempty"`
	RemainingMs  *int64 `json:"remainingMs,omitempty"`
	OnHold       bool   `json:"onHold,omitempty"`
	HeldMs       int64  `json:"heldMs,omitempty"`
}

// Eta is the estimate of what remains.
type Eta struct {
	EventHeader
	RemainingMs int64    `json:"remainingMs"`
	FullMs      *int64   `json:"fullMs,omitempty"`
	LowMs       *int64   `json:"lowMs,omitempty"`
	HighMs      *int64   `json:"highMs,omitempty"`
	Confidence  *float64 `json:"confidence,omitempty"`
}

// HoldStarted: the build went on hold for memory.
type HoldStarted struct {
	EventHeader
	NeedBytes int64 `json:"needBytes"`
	FreeBytes int64 `json:"freeBytes"`
}

// HoldEnded: the build resumed after HeldMs.
type HoldEnded struct {
	EventHeader
	HeldMs int64 `json:"heldMs"`
}

// ClockGap: the daemon did not run for GapMs.
type ClockGap struct {
	EventHeader
	GapMs  int64 `json:"gapMs"`
	MonoMs int64 `json:"monoMs"`
}

// Downloads in flight.
type Downloads struct {
	EventHeader
	Files      int           `json:"files"`
	Settled    int           `json:"settled"`
	Bytes      int64         `json:"bytes"`
	TotalBytes int64         `json:"totalBytes,omitempty"`
	Rows       []DownloadRow `json:"rows,omitempty"`
}

// DownloadRow is one download.
type DownloadRow struct {
	Name       string `json:"name"`
	Bytes      int64  `json:"bytes"`
	TotalBytes int64  `json:"totalBytes,omitempty"`
}

// UnknownEvent is an event of a type this build does not know: kept whole so a client can render
// it generically or pass it on.
type UnknownEvent struct {
	EventHeader
	Raw json.RawMessage `json:"-"`
}

// MarshalJSON writes the event as received.
func (u *UnknownEvent) MarshalJSON() ([]byte, error) { return u.Raw, nil }

// EventType implements JobEvent.
func (u *UnknownEvent) EventType() string { return u.Type }

// The type tokens of the job events.
const (
	EvJobQueued      = "job-queued"
	EvJobStarted     = "job-started"
	EvJobSuspended   = "job-suspended"
	EvJobResumed     = "job-resumed"
	EvJobFinished    = "job-finished"
	EvPhase          = "phase"
	EvNote           = "note"
	EvPlan           = "plan"
	EvMemberStarted  = "member-started"
	EvMemberFinished = "member-finished"
	EvStepStarted    = "step-started"
	EvStepProgress   = "step-progress"
	EvStepLabel      = "step-label"
	EvStepWaiting    = "step-waiting"
	EvStepFinished   = "step-finished"
	EvOutput         = "output"
	EvDiagnostic     = "diagnostic"
	EvTestContainer  = "test-container"
	EvTestCase       = "test-case"
	EvProgress       = "progress"
	EvEta            = "eta"
	EvHoldStarted    = "hold-started"
	EvHoldEnded      = "hold-ended"
	EvClockGap       = "clock-gap"
	EvDownloads      = "downloads"
)

func (*JobQueued) EventType() string       { return EvJobQueued }
func (*JobStarted) EventType() string      { return EvJobStarted }
func (*JobSuspended) EventType() string    { return EvJobSuspended }
func (*JobResumed) EventType() string      { return EvJobResumed }
func (*JobFinished) EventType() string     { return EvJobFinished }
func (*Phase) EventType() string           { return EvPhase }
func (*Note) EventType() string            { return EvNote }
func (*Plan) EventType() string            { return EvPlan }
func (*MemberStarted) EventType() string   { return EvMemberStarted }
func (*MemberFinished) EventType() string  { return EvMemberFinished }
func (*StepStarted) EventType() string     { return EvStepStarted }
func (*StepProgress) EventType() string    { return EvStepProgress }
func (*StepLabel) EventType() string       { return EvStepLabel }
func (*StepWaiting) EventType() string     { return EvStepWaiting }
func (*StepFinished) EventType() string    { return EvStepFinished }
func (*Output) EventType() string          { return EvOutput }
func (*DiagnosticEvent) EventType() string { return EvDiagnostic }
func (*TestContainer) EventType() string   { return EvTestContainer }
func (*TestCase) EventType() string        { return EvTestCase }
func (*Progress) EventType() string        { return EvProgress }
func (*Eta) EventType() string             { return EvEta }
func (*HoldStarted) EventType() string     { return EvHoldStarted }
func (*HoldEnded) EventType() string       { return EvHoldEnded }
func (*ClockGap) EventType() string        { return EvClockGap }
func (*Downloads) EventType() string       { return EvDownloads }

// NewJobEvent returns a zero event of the Go type registered for a type token, or nil.
func NewJobEvent(eventType string) JobEvent {
	if f, ok := jobEventTypes[eventType]; ok {
		return f()
	}
	return nil
}

var jobEventTypes = map[string]func() JobEvent{
	EvJobQueued:      func() JobEvent { return new(JobQueued) },
	EvJobStarted:     func() JobEvent { return new(JobStarted) },
	EvJobSuspended:   func() JobEvent { return new(JobSuspended) },
	EvJobResumed:     func() JobEvent { return new(JobResumed) },
	EvJobFinished:    func() JobEvent { return new(JobFinished) },
	EvPhase:          func() JobEvent { return new(Phase) },
	EvNote:           func() JobEvent { return new(Note) },
	EvPlan:           func() JobEvent { return new(Plan) },
	EvMemberStarted:  func() JobEvent { return new(MemberStarted) },
	EvMemberFinished: func() JobEvent { return new(MemberFinished) },
	EvStepStarted:    func() JobEvent { return new(StepStarted) },
	EvStepProgress:   func() JobEvent { return new(StepProgress) },
	EvStepLabel:      func() JobEvent { return new(StepLabel) },
	EvStepWaiting:    func() JobEvent { return new(StepWaiting) },
	EvStepFinished:   func() JobEvent { return new(StepFinished) },
	EvOutput:         func() JobEvent { return new(Output) },
	EvDiagnostic:     func() JobEvent { return new(DiagnosticEvent) },
	EvTestContainer:  func() JobEvent { return new(TestContainer) },
	EvTestCase:       func() JobEvent { return new(TestCase) },
	EvProgress:       func() JobEvent { return new(Progress) },
	EvEta:            func() JobEvent { return new(Eta) },
	EvHoldStarted:    func() JobEvent { return new(HoldStarted) },
	EvHoldEnded:      func() JobEvent { return new(HoldEnded) },
	EvClockGap:       func() JobEvent { return new(ClockGap) },
	EvDownloads:      func() JobEvent { return new(Downloads) },
}

// JobEventTypes lists every job event type token this package models.
func JobEventTypes() []string {
	out := make([]string, 0, len(jobEventTypes))
	for k := range jobEventTypes {
		out = append(out, k)
	}
	return out
}

// DecodeJobEvent decodes a job/event payload into its Go type. A type this package does not know
// decodes to *UnknownEvent holding the raw object, not an error.
func DecodeJobEvent(raw []byte) (JobEvent, error) {
	var h EventHeader
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, fmt.Errorf("job event: %w", err)
	}
	if h.Type == "" {
		return nil, fmt.Errorf("job event: no type")
	}
	e := NewJobEvent(h.Type)
	if e == nil {
		return &UnknownEvent{EventHeader: h, Raw: append(json.RawMessage(nil), raw...)}, nil
	}
	if err := json.Unmarshal(raw, e); err != nil {
		return nil, fmt.Errorf("job event %s: %w", h.Type, err)
	}
	return e, nil
}
