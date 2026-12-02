package devloop

import "time"

// Request is job/submit.args for a dev session (verb protocol.VerbDev).
type Request struct {
	// Args are the application's arguments.
	Args []string `json:"args,omitempty"`
	// NoSidecars runs the application alone.
	NoSidecars bool `json:"noSidecars,omitempty"`
	// DebounceMs is the quiet time after a change before the rebuild; 0 is DefaultDebounce.
	DebounceMs int `json:"debounceMs,omitempty"`
}

// Debounce is the request's quiet time.
func (r Request) Debounce() time.Duration {
	if r.DebounceMs <= 0 {
		return DefaultDebounce
	}
	return time.Duration(r.DebounceMs) * time.Millisecond
}
