//go:build !linux && !windows

package devloop

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"time"

	"jumpkick.build/jk/internal/proc"
)

// listeners asks lsof (part of macOS) for the sockets listening on port, after one connection
// attempt: a port that refuses (the common case) costs no lsof.
func listeners(port int, _ bool) ([]listener, error) {
	if !PortAnswers(port) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := proc.CommandContext(ctx, "lsof", "-nP", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN", "-Fpcfn").Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(out) == 0 {
		// lsof exits 1 when it lists nothing: this user cannot see the holder's socket.
		return nil, errors.New("lsof lists no listener on a port that answers")
	}
	if err != nil {
		return nil, err
	}
	return lsofListeners(out), nil
}
