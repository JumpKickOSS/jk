package transport

import (
	"errors"
	"testing"
)

// A refusal is ErrRefused and says only its reason, so a client can put its own words in front.
func TestRefusedError(t *testing.T) {
	err := error(&refusedError{why: "jkd (pid 9) runs elevated"})
	if !errors.Is(err, ErrRefused) || err.Error() != "jkd (pid 9) runs elevated" {
		t.Errorf("%v (is ErrRefused: %v)", err, errors.Is(err, ErrRefused))
	}
	if errors.Is(errors.New("other"), ErrRefused) {
		t.Error("any error is a refusal")
	}
}
