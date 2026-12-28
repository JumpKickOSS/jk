package gograph

import (
	"context"
	"path"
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
