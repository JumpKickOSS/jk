package pipeline

import (
	"fmt"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// What a pack says of a key of its table while a job is planned is placed where the key is written:
// in the member's jk.toml, or in the root's that the member inherits it from, once for all of them.
func TestPlanDiagnosticsAreAtTheirKeys(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"jk.toml":    "name = \"ws\"\n[workspace]\nmembers = [\"a\", \"b\"]\n\n[workspace.go]\nshared = 1\n",
		"a/go.mod":   "module example.com/a\n\ngo 1.25\n",
		"a/jk.toml":  "name = \"a\"\n\n[go]\nown = 1\n",
		"b/go.mod":   "module example.com/b\n\ngo 1.25\n",
		"b/other.go": "package b\n",
	})
	claims, err := workspace.ClaimsFromDescriptors(nil, gopack.New(gopack.Options{}).Descriptor())
	if err != nil {
		t.Fatal(err)
	}
	w, err := workspace.Load(root, workspace.LoadOptions{Claims: claims})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	r := &run{w: w, emit: func(e protocol.JobEvent) {
		if d, ok := e.(*protocol.DiagnosticEvent); ok {
			at := "nowhere"
			if l := d.Diagnostic.Location; l != nil {
				at = fmt.Sprintf("%s:%d", l.File, l.Line)
			}
			got = append(got, d.Diagnostic.Message+" "+at)
		}
	}}
	of := func(member, key, msg string) pack.PackDiagnostic {
		return pack.PackDiagnostic{Pack: "go", Member: member, Phase: pack.PhaseRead,
			Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityError, Message: msg, ManifestKey: key}}
	}
	r.packDiagnostics([]pack.PackDiagnostic{of("a", "go.own", "own"), of("a", "go.shared", "shared"), of("b", "go.shared", "shared"), of("a", "go.gone", "table"), of("b", "", "no key")})
	want := []string{"own a/jk.toml:4", "shared jk.toml:6", "table a/jk.toml:3", "no key nowhere"}
	if !slices.Equal(got, want) {
		t.Errorf("said %q, want %q", got, want)
	}
}
