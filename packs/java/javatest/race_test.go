package javatest

import (
	"strconv"
	"strings"
	"testing"
)

// TestRaceClass checks the race fixture's text: its own class and marker, the other's marker, the
// bounded wait, and that it waits only while another test JVM is alive.
func TestRaceClass(t *testing.T) {
	for _, c := range []struct{ name, other string }{
		{"RaceOneTest", "RaceTwoTest"},
		{"RaceTwoTest", "RaceOneTest"},
	} {
		src := RaceClass(c.name, c.other)
		for _, want := range []string{
			"class " + c.name + " {",
			`dir.resolve("` + c.name + `.wrote")`,
			`dir.resolve("` + c.other + `.wrote")`,
			strconv.Itoa(RaceWaitSeconds) + "L * 1_000_000_000L",
			"&& othersAlive()",
		} {
			if !strings.Contains(src, want) {
				t.Errorf("RaceClass(%s, %s) lacks %q:\n%s", c.name, c.other, want, src)
			}
		}
	}
}
