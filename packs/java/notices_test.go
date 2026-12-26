package javapack_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// TestJavaMisspelledScriptIsSaid proves a build-logic script no stem names is a warning of every
// plan, not a line of jkd's log: the build passed without the script and nobody was told.
func TestJavaMisspelledScriptIsSaid(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, ".jk/scripts/before-complie.kts"), "println(1)\n")
	b := newBuilder(t, f, dir)
	b.verb = "compile"
	for run, edit := range []string{"", "// edited\n"} {
		if edit != "" {
			p := filepath.Join(dir, "src/main/java/com/example/Greeter.java")
			src, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			write(t, p, string(src)+edit)
		}
		b.build()
		var said []pack.PackDiagnostic
		for _, d := range b.plan.Diagnostics {
			if d.Severity == protocol.SeverityWarning && strings.Contains(d.Message, "before-complie.kts will not run") {
				said = append(said, d)
			}
		}
		if len(said) != 1 || !strings.Contains(said[0].Message, "did you mean before-compile?") {
			t.Errorf("build %d: want one warning that names the script and its stem, got %v", run, b.plan.Diagnostics)
		}
	}
}
