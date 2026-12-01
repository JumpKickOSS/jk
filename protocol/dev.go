package protocol

// The dev session's events (verb "dev", jk dev): between the builds the loop runs, its stream
// carries the processes it supervises, the application and the sidecars beside it, each line with
// its source. The type tokens and field names are the Java-only jk's `jk dev -O jsonl` events.

// VerbDev is the dev session's verb: build, start the sidecars and the application, rebuild and
// restart on every change, until cancelled.
const VerbDev = "dev"

// SidecarStarted: a sidecar was spawned (once per session, and again on each restart).
type SidecarStarted struct {
	EventHeader
	Name string `json:"name"`
	Pid  int    `json:"pid"`
}

// SidecarOutput is one line a sidecar wrote.
type SidecarOutput struct {
	EventHeader
	Name   string `json:"name"`
	Stream string `json:"stream"` // stdout, stderr
	Line   string `json:"line"`
}

// SidecarReady: a sidecar's probe passed. URL is its ready URL, when it has one.
type SidecarReady struct {
	EventHeader
	Name      string `json:"name"`
	URL       string `json:"url,omitempty"`
	FrontDoor bool   `json:"frontDoor,omitempty"`
}

// SidecarExited: a sidecar exited on its own (one the session stops is not reported).
// RestartInMs is set when a restart is scheduled, GaveUp when the restart budget is spent.
type SidecarExited struct {
	EventHeader
	Name        string `json:"name"`
	Pid         int    `json:"pid"`
	Exit        int    `json:"exit"`
	RestartInMs int64  `json:"restartInMs,omitempty"`
	GaveUp      bool   `json:"gaveUp,omitempty"`
}

// AppStarted: the application was started or restarted. Module names its member when the session
// runs at a workspace root.
type AppStarted struct {
	EventHeader
	Module string `json:"module,omitempty"`
	Pid    int    `json:"pid"`
}

// AppOutput is one line the application wrote.
type AppOutput struct {
	EventHeader
	Module string `json:"module,omitempty"`
	Stream string `json:"stream"` // stdout, stderr
	Line   string `json:"line"`
}

// AppExited: the application exited, or was stopped for a restart.
type AppExited struct {
	EventHeader
	Module string `json:"module,omitempty"`
	Pid    int    `json:"pid"`
	Exit   int    `json:"exit"`
}

// DevReady: the whole session is up (every sidecar's probe passed, and the application's own
// probe when it declares one). URL is the first front door, URLs every one; App the application's
// program as displayed. Emitted again after each restart of the application when it is the front
// door.
type DevReady struct {
	EventHeader
	URL  string   `json:"url,omitempty"`
	URLs []string `json:"urls,omitempty"`
	App  string   `json:"app,omitempty"`
}

// The dev session's type tokens.
const (
	EvSidecarStarted = "sidecar-started"
	EvSidecarOutput  = "sidecar-output"
	EvSidecarReady   = "sidecar-ready"
	EvSidecarExited  = "sidecar-exited"
	EvAppStarted     = "app-started"
	EvAppOutput      = "app-output"
	EvAppExited      = "app-exited"
	EvDevReady       = "dev-ready"
)

func (*SidecarStarted) EventType() string { return EvSidecarStarted }
func (*SidecarOutput) EventType() string  { return EvSidecarOutput }
func (*SidecarReady) EventType() string   { return EvSidecarReady }
func (*SidecarExited) EventType() string  { return EvSidecarExited }
func (*AppStarted) EventType() string     { return EvAppStarted }
func (*AppOutput) EventType() string      { return EvAppOutput }
func (*AppExited) EventType() string      { return EvAppExited }
func (*DevReady) EventType() string       { return EvDevReady }

func init() {
	jobEventTypes[EvSidecarStarted] = func() JobEvent { return new(SidecarStarted) }
	jobEventTypes[EvSidecarOutput] = func() JobEvent { return new(SidecarOutput) }
	jobEventTypes[EvSidecarReady] = func() JobEvent { return new(SidecarReady) }
	jobEventTypes[EvSidecarExited] = func() JobEvent { return new(SidecarExited) }
	jobEventTypes[EvAppStarted] = func() JobEvent { return new(AppStarted) }
	jobEventTypes[EvAppOutput] = func() JobEvent { return new(AppOutput) }
	jobEventTypes[EvAppExited] = func() JobEvent { return new(AppExited) }
	jobEventTypes[EvDevReady] = func() JobEvent { return new(DevReady) }
}
