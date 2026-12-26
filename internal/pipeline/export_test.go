package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestWriteExport(t *testing.T) {
	cases := []struct {
		name            string
		existing        bool
		outside         bool
		overwrite, dry  bool
		wantErr, wantRe bool
		wantWritten     bool
	}{
		{name: "new files", wantWritten: true},
		{name: "an existing file refuses all", existing: true, wantRe: true},
		{name: "overwrite replaces", existing: true, overwrite: true, wantWritten: true},
		{name: "dry run writes nothing", dry: true},
		{name: "dry run over an existing file", existing: true, dry: true},
		{name: "outside the workspace", outside: true, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			pom := filepath.Join(root, "pom.xml")
			mod := filepath.Join(root, "app", "pom.xml")
			if tc.existing {
				if err := os.WriteFile(pom, []byte("old"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			files := []protocol.FileEdit{{File: pom, Text: "root"}, {File: mod, Text: "app"}}
			if tc.outside {
				files = append(files, protocol.FileEdit{File: filepath.Join(filepath.Dir(root), "elsewhere.xml"), Text: "x"})
			}
			var p Pipeline
			out, err := p.writeExport(protocol.ExportResult{Pack: "p", Format: "f"}, files, root, tc.overwrite, tc.dry)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			refused := false
			for _, d := range out.Diagnostics {
				if d.Code == protocol.ExportExistsCode && strings.Contains(d.Message, pom) {
					refused = true
				}
			}
			if refused != tc.wantRe {
				t.Errorf("refused = %v, want %v (%v)", refused, tc.wantRe, out.Diagnostics)
			}
			b, merr := os.ReadFile(mod)
			if wrote := merr == nil; wrote != tc.wantWritten {
				t.Errorf("app/pom.xml written = %v, want %v", wrote, tc.wantWritten)
			}
			if tc.wantWritten && (string(b) != "app" || len(out.Wrote) != 2) {
				t.Errorf("wrote %q, result %v", b, out.Wrote)
			}
			if r, _ := os.ReadFile(pom); tc.existing && !tc.wantWritten && string(r) != "old" {
				t.Errorf("pom.xml was replaced: %q", r)
			}
			for _, f := range out.Files {
				if f.Text != "" {
					t.Errorf("the client's answer carries the file text of %s", f.File)
				}
			}
		})
	}
}

// A file that is inside the workspace by its spelling alone, through a link the checkout ships, is
// refused before anything is written.
func TestWriteExportThroughALinkOut(t *testing.T) {
	base := t.TempDir()
	root, out := filepath.Join(base, "ws"), filepath.Join(base, "out")
	for _, d := range []string{root, out} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(out, filepath.Join(root, "app")); err != nil {
		t.Skip(err)
	}
	var p Pipeline
	files := []protocol.FileEdit{{File: filepath.Join(root, "pom.xml"), Text: "x"}, {File: filepath.Join(root, "app", "pom.xml"), Text: "x"}}
	if _, err := p.writeExport(protocol.ExportResult{Pack: "p", Format: "f"}, files, root, true, false); err == nil || !strings.Contains(err.Error(), "outside the workspace") {
		t.Errorf("err = %v", err)
	}
	for _, f := range []string{filepath.Join(root, "pom.xml"), filepath.Join(out, "pom.xml")} {
		if _, err := os.Stat(f); err == nil {
			t.Errorf("%s was written", f)
		}
	}
}
