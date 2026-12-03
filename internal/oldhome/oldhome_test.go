package oldhome

import (
	"os"
	"path/filepath"
	"testing"
)

// An engine is a process whose command line names this home's lib/jk-engine: not one of another
// home, not this process, not a line ps did not finish.
func TestEnginesAreThisHomesOnly(t *testing.T) {
	home := filepath.Join(string(filepath.Separator)+"homes", "a")
	jar := filepath.Join(home, "lib", "jk-engine", "jk-engine-0.60.0.jar")
	other := filepath.Join(string(filepath.Separator)+"homes", "ab", "lib", "jk-engine", "x.jar")
	ps := "  101 java -cp " + jar + " cc.jumpkick.engine.Main\n" +
		"  102 java -cp " + other + " cc.jumpkick.engine.Main\n" +
		"  103 java -cp " + jar + "\n" +
		"  104 sleep 5\n" +
		"garbage\n"
	got := enginesIn([]byte(ps), home, 103)
	if len(got) != 1 || got[0].PID != 101 {
		t.Errorf("engines %v", got)
	}
}

// Leftovers are measured; a home without them has none.
func TestLeftoversAreMeasured(t *testing.T) {
	home := t.TempDir()
	if got := Leftovers(home); len(got) != 0 {
		t.Fatalf("a fresh home: %v", got)
	}
	p := filepath.Join(home, "cache", "sha256", "ab", "x")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := Leftovers(home)
	if len(got) != 1 || got[0].Name != "cache/sha256" || got[0].Bytes != 5 || got[0].Files != 1 {
		t.Errorf("leftovers %+v", got)
	}
}
