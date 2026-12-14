package outline

import (
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// facts renders a fragment's facts one per line: "decl <sub> <a/b/name> <line>-<end>",
// "anchor <kind> <rel> <name> <line>:<col> from <name>", "file <path> <line>:<col> from <name>",
// "env? <name> <line>", "route? <METHOD /path> <line>:<col>-<end>", "gap <line> <why>".
func facts(t *testing.T, f *graph.Fragment) []string {
	t.Helper()
	if err := f.Validate(); err != nil {
		t.Fatalf("%s: invalid fragment: %v", f.Unit, err)
	}
	names := map[string]string{}
	for _, d := range f.Decls {
		n := d.Name
		if p := names[d.Parent]; p != "" {
			n = p + "/" + n
		}
		names[d.Symbol] = n
	}
	from := func(s string) string {
		if s == "" {
			return "file"
		}
		return names[s]
	}
	var out []string
	for _, d := range f.Decls {
		out = append(out, fmt.Sprintf("decl %s %s %d-%d", d.Subkind, names[d.Symbol], d.Extent.Start.Line, d.Extent.End.Line))
	}
	for _, a := range f.Anchors {
		out = append(out, fmt.Sprintf("anchor %s %s %s %d:%d from %s", a.Kind, a.Rel, a.Name, a.Span.Start.Line, a.Span.Start.Col, from(a.From)))
	}
	for _, m := range f.Mentions {
		switch m.Kind {
		case graph.MentionFile:
			out = append(out, fmt.Sprintf("file %s %d:%d from %s", m.Text, m.Span.Start.Line, m.Span.Start.Col, from(m.From)))
		case graph.MentionAnchor:
			if m.AnchorKind == graph.AnchorRoute {
				out = append(out, fmt.Sprintf("route? %s %d:%d-%d from %s", m.Text, m.Span.Start.Line, m.Span.Start.Col, m.Span.End.Col, from(m.From)))
				continue
			}
			out = append(out, fmt.Sprintf("env? %s %d from %s", m.Text, m.Span.Start.Line, from(m.From)))
		default:
			out = append(out, fmt.Sprintf("env? %s %d from %s", m.Text, m.Span.Start.Line, from(m.From)))
		}
	}
	for _, g := range f.Files[0].Gaps {
		out = append(out, fmt.Sprintf("gap %d %s", g.Line, g.Why))
	}
	return out
}

// registry holds every outline format.
func registry(t testing.TB) *graph.Registry {
	t.Helper()
	var r graph.Registry
	if err := Register(&r); err != nil {
		t.Fatal(err)
	}
	return &r
}

// extract runs the extractor of the registry's first outline format for p.
func extract(t *testing.T, p, src string) *graph.Fragment {
	t.Helper()
	xs := registry(t).For(p)
	if len(xs) != 1 {
		t.Fatalf("%s: %d outline extractors", p, len(xs))
	}
	f, err := xs[0].Extract(p, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if f.Tier != graph.Outline {
		t.Fatalf("%s: tier %v", p, f.Tier)
	}
	return f
}

var update = flag.Bool("update", false, "rewrite the golden facts under testdata/golden")

// TestFormats reads every fixture under testdata/fx as the file at its path and holds its facts
// to testdata/golden (go test -run TestFormats -update rewrites them). Every fixture yields facts,
// every format has a fixture, and every kind of anchor the package makes appears.
func TestFormats(t *testing.T) {
	root := filepath.Join("testdata", "fx")
	read := map[string]bool{}
	var all []string
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel := filepath.ToSlash(p[len(root)+1:])
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		t.Run(rel, func(t *testing.T) {
			var r graph.Registry
			if err := Register(&r); err != nil {
				t.Fatal(err)
			}
			for _, x := range r.For(rel) {
				read[x.Name()] = true
			}
			f := extract(t, rel, string(src))
			got := f.Files[0].Kind + "\n" + strings.Join(facts(t, f), "\n") + "\n"
			if len(f.Decls) == 0 {
				t.Errorf("no declarations")
			}
			all = append(all, got)
			golden := filepath.Join("testdata", "golden", strings.ReplaceAll(rel, "/", "_")+".txt")
			if *update {
				if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("%v (run with -update)", err)
			}
			if string(want) != got {
				t.Errorf("facts differ from %s:\n--- want\n%s--- got\n%s", golden, want, got)
			}
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range Extractors() {
		if !read["outline-"+name] {
			t.Errorf("format %s has no fixture", name)
		}
	}
	joined := strings.Join(all, "")
	for _, k := range []string{graph.AnchorImage, graph.AnchorPort, graph.AnchorService, graph.AnchorJob, graph.AnchorEnv, graph.AnchorConfig, graph.AnchorRoute} {
		if !strings.Contains(joined, "anchor "+k+" ") {
			t.Errorf("no %s anchor in any fixture", k)
		}
	}
	for _, want := range []string{"file ", "env? ", "gap "} {
		if !strings.Contains(joined, "\n"+want) {
			t.Errorf("no %q fact in any fixture", want)
		}
	}
}

func TestDump(t *testing.T) {
	p := os.Getenv("OUTLINE_DUMP")
	if p == "" {
		t.Skip()
	}
	src, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	name := os.Getenv("OUTLINE_AS")
	if name == "" {
		name = p
	}
	f := extract(t, name, string(src))
	t.Log(f.Files[0].Kind + "\n" + strings.Join(facts(t, f), "\n"))
}
