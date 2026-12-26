package daemon

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"jumpkick.build/jk/internal/proc"
)

// A daemon holds its life in the home from before it serves until it is done: what the daemons of
// other containers go by.
func TestADaemonHoldsItsLife(t *testing.T) {
	home := t.TempDir()
	lives := func() int {
		es, _ := os.ReadDir(proc.LivesDir(home))
		return len(es)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	held := 0
	err := Main(ctx, Options{Home: home, Version: testVersion, Front: func(*Daemon, *slog.Logger) (Front, error) {
		held = lives()
		cancel()
		return nil, nil
	}})
	if held != 1 || lives() != 0 {
		t.Errorf("lives held while it ran %d, after it %d (%v)", held, lives(), err)
	}
}
