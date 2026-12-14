// Package intake validates the events the gateway accepts.
package intake

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// MaxPayload is the largest payload the gateway accepts, in bytes.
const MaxPayload = 64 << 10

// Event is one event as a producer posts it.
type Event struct {
	ID      string          `json:"id"`
	Topic   string          `json:"topic"`
	Payload json.RawMessage `json:"payload"`
}

// ErrInvalid is wrapped by every validation failure.
var ErrInvalid = errors.New("invalid event")

// Decode reads one event and validates it.
func Decode(body []byte) (Event, error) {
	var e Event
	if err := json.Unmarshal(body, &e); err != nil {
		return Event{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return e, Validate(e)
}

// Validate checks an event's id, topic and payload.
func Validate(e Event) error {
	switch {
	case e.ID == "":
		return fmt.Errorf("%w: no id", ErrInvalid)
	case !ValidTopic(e.Topic):
		return fmt.Errorf("%w: topic %q", ErrInvalid, e.Topic)
	case len(e.Payload) == 0:
		return fmt.Errorf("%w: no payload", ErrInvalid)
	case len(e.Payload) > MaxPayload:
		return fmt.Errorf("%w: payload of %d bytes", ErrInvalid, len(e.Payload))
	}
	return nil
}

// ValidTopic reports whether t is dot-separated lowercase words, as "orders.created".
func ValidTopic(t string) bool {
	if t == "" {
		return false
	}
	for _, part := range strings.Split(t, ".") {
		if part == "" {
			return false
		}
		for _, r := range part {
			if (r < 'a' || r > 'z') && r != '_' {
				return false
			}
		}
	}
	return true
}
