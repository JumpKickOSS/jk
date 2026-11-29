package pipeline

import (
	"errors"
	"slices"
	"testing"
)

func TestProcGroup(t *testing.T) {
	var log []string
	g := newProcGroup()
	g.pause = func(pid int) error { log = append(log, "stop "+itoa(pid)); return nil }
	g.resume = func(pid int) error { log = append(log, "cont "+itoa(pid)); return nil }
	end1 := g.add(1)
	g.add(2)
	if err := g.control(true); err != nil {
		t.Fatal(err)
	}
	g.add(3) // started while suspended: stopped at once
	end1()
	if err := g.control(false); err != nil {
		t.Fatal(err)
	}
	want := []string{"stop 1", "stop 2", "stop 3", "cont 2", "cont 3"}
	if !slices.Equal(log, want) {
		t.Errorf("log %v, want %v", log, want)
	}

	// Nothing stoppable: the suspend is refused and the group is not left paused.
	log = nil
	g2 := newProcGroup()
	g2.pause = func(int) error { return errors.New("gone") }
	g2.resume = func(pid int) error { log = append(log, "cont "+itoa(pid)); return nil }
	g2.add(7)
	if err := g2.control(true); err == nil || g2.paused {
		t.Errorf("err %v paused %v", err, g2.paused)
	}
	if !slices.Equal(log, []string{"cont 7"}) {
		t.Errorf("log %v", log)
	}
	// An empty group suspends (nothing runs; no new step starts).
	if err := newProcGroup().control(true); err != nil {
		t.Error(err)
	}
}

func itoa(n int) string { return string(rune('0' + n)) }
