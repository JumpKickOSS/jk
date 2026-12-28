package gograph

import (
	"context"
	"maps"
	"path"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// extractAsked writes files under a new root and extracts asked of them (nil: every Go file).
func extractAsked(t *testing.T, files map[string]string, asked []string, other string) map[string]*graph.Fragment {
	t.Helper()
	root := t.TempDir()
	for p, body := range files {
		if err := writeTo(root, p, body); err != nil {
			t.Fatal(err)
		}
	}
	if asked == nil {
		for p := range files {
			if path.Ext(p) == ".go" {
				asked = append(asked, p)
			}
		}
		slices.Sort(asked)
	}
	m := &Member{GoBin: needGo(t), Env: offlineEnv, Root: root, Dir: root}
	if other != "" {
		m.Platforms = []string{other}
	}
	res, err := m.Extract(context.Background(), asked)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Diagnostics {
		t.Errorf("diagnostic: %+v", d)
	}
	out := map[string]*graph.Fragment{}
	for _, f := range res.Fragments {
		for _, part := range f.SplitByFile() {
			out[part.Files[0].Path] = part
		}
	}
	return out
}

// uses are the files whose references go to a symbol of descriptor (`pkg`/Name.).
func uses(frags map[string]*graph.Fragment, descriptor string) []string {
	var out []string
	for _, p := range slices.Sorted(maps.Keys(frags)) {
		if slices.ContainsFunc(frags[p].Refs, func(r graph.Ref) bool { return strings.HasSuffix(r.To, descriptor) }) {
			out = append(out, p)
		}
	}
	return out
}

// TestCompiledBeside: every file a compile of the member reads has its facts, wherever it lies and
// whether it was asked about or not; what only lies there is said to be compiled by nothing.
func TestCompiledBeside(t *testing.T) {
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	mod := "module example.com/m\n\ngo 1.22\n"
	reg := "package reg\n\n// F is used.\nfunc F() int { return 1 }\n"
	caller := func(pkg string) string {
		return "package " + pkg + "\n\nimport \"example.com/m/reg\"\n\nvar X = reg.F()\n"
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		asked []string
		other string
		want  []string // the files using reg.F
		never []string // the files answered with no facts
	}{
		{name: "a test imports a package below testdata, and that one another", files: map[string]string{
			"go.mod": mod, "reg/reg.go": reg,
			"reg/reg_test.go":             "package reg_test\n\nimport _ \"example.com/m/reg/testdata/plug\"\n",
			"reg/testdata/plug/plug.go":   "package plug\n\nimport (\n\t\"example.com/m/reg\"\n\t_ \"example.com/m/reg/testdata/deep\"\n)\n\nvar X = reg.F()\n",
			"reg/testdata/deep/deep.go":   caller("deep"),
			"reg/testdata/alone/alone.go": caller("alone"),
			"reg/testdata/bad/bad.go":     "package bad\n\nfunc {\n",
		}, want: []string{"reg/testdata/deep/deep.go", "reg/testdata/plug/plug.go"}, never: []string{"reg/testdata/alone/alone.go", "reg/testdata/bad/bad.go"}},
		{name: "a package in an underscore directory", files: map[string]string{
			"go.mod": mod, "reg/reg.go": reg, "_in/x/x.go": caller("x"), "_in/y/y.go": caller("y"),
			"use/use.go": "package use\n\nimport _ \"example.com/m/_in/x\"\n",
		}, want: []string{"_in/x/x.go"}, never: []string{"_in/y/y.go"}},
		{name: "imported on another platform only", files: map[string]string{
			"go.mod": mod, "reg/reg.go": reg, "use/use.go": "package use\n", "use/use_" + other + ".go": "package use\n\nimport _ \"example.com/m/use/testdata/x\"\n",
			"use/testdata/x/x.go": caller("x"),
		}, other: other, want: []string{"use/testdata/x/x.go"}},
		{name: "files not asked about", files: map[string]string{
			"go.mod": mod, "reg/reg.go": reg, "reg/z_gen_test.go": "package reg\n\nvar gen = F()\n", "mocks/m.go": caller("mocks"),
			"use/use.go": "package use\n\nimport _ \"example.com/m/reg\"\n", "use/x_gen.go": caller("use"), "node_modules/n/n.go": "package n\n\nvar N = 1\n",
			"reg/testdata/plug/plug.go": caller("plug"), "use/use_test.go": "package use\n\nimport _ \"example.com/m/reg/testdata/plug\"\n",
		}, asked: []string{"reg/reg.go", "use/use.go", "use/use_test.go"},
			want: []string{"mocks/m.go", "reg/testdata/plug/plug.go", "reg/z_gen_test.go", "use/x_gen.go"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			frags := extractAsked(t, c.files, c.asked, c.other)
			if got := uses(frags, "`example.com/m/reg`/F()."); !slices.Equal(got, c.want) {
				t.Errorf("uses of F in %v, want %v", got, c.want)
			}
			for _, p := range c.never {
				if f := frags[p]; f == nil || len(f.Decls)+len(f.Refs) > 0 {
					t.Errorf("%s: %+v, want an answer of no facts", p, f)
				}
			}
			if frags["node_modules/n/n.go"] != nil {
				t.Error("a package nothing asked about uses, or is used by, was read")
			}
		})
	}
}

// TestDefinedTypes: a call or a field reached through a type defined as another is a use of the
// declaration in that other, across packages (where the compiler's export data says otherwise).
func TestDefinedTypes(t *testing.T) {
	files := map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.22\n",
		"a/a.go": `package a

type Store interface {
	Get(k string) string
	Put(k string)
}

type hidden interface{ Peek() int }

type Shown hidden

type Box[T any] interface{ Open() T }

type Config struct{ Name string }
`,
		"b/b.go": `package b

import "example.com/m/a"

type Cache a.Store

type Deep Cache

type Both interface {
	Cache
	Close()
}

type Ints a.Box[int]

type Peeker a.Shown

type Conf a.Config

type Holder struct{ Cache }
`,
		"c/c.go": `package c

import "example.com/m/b"

func Direct(x b.Cache) string { return x.Get("") }

func Chain(x b.Deep) string { return x.Get("") }

func Embedded(x b.Both) { x.Close(); x.Put("") }

func Field(h b.Holder) { h.Put("") }

func Generic(x b.Ints) int { return x.Open() }

func Unexported(x b.Peeker) int { return x.Peek() }

func Name(x b.Conf) string { return x.Name }

func Lit() b.Conf { return b.Conf{Name: ""} }

func Value(x b.Cache) func(string) string { return x.Get }
`,
	}
	frags := extractAsked(t, files, nil, "")
	want := map[string][]string{
		"Store#Get().":   {"Direct().", "Chain().", "Value()."},
		"Store#Put().":   {"Embedded().", "Field()."},
		"Box#Open().":    {"Generic()."},
		"hidden#Peek().": {"Unexported()."},
		"Config#Name.":   {"Name().", "Lit()."},
	}
	got := map[string][]string{}
	for _, r := range frags["c/c.go"].Refs {
		to, ok := strings.CutPrefix(r.To, "go gomod example.com/m . `example.com/m/a`/")
		if from := r.From[strings.LastIndex(r.From, "/")+1:]; ok && !slices.Contains(got[to], from) {
			got[to] = append(got[to], from)
		}
	}
	for to, from := range want {
		slices.Sort(from)
		slices.Sort(got[to])
		if !slices.Equal(got[to], from) {
			t.Errorf("a.%s is used by %v, want %v", to, got[to], from)
		}
	}
	for _, r := range frags["c/c.go"].Refs {
		if strings.Contains(r.To, "Cache#Get") || strings.Contains(r.To, "Deep#Get") || strings.Contains(r.To, "Conf#Name") {
			t.Errorf("a use goes to %s, which nothing declares", r.To)
		}
	}
}
