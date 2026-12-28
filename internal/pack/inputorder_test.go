package pack

import (
	"context"
	"reflect"
	"testing"

	"jumpkick.build/jk/protocol"
)

type nameFetcher struct{}

func (nameFetcher) Fetch(_ context.Context, p protocol.ResolvedPackage, f protocol.PackageFile) (string, error) {
	return p.Package + "/" + f.Name, nil
}

// TestPackagesKeepTheirPlace: a role's inputs reach the worker in the plan's order, packages among
// the files and outputs the plan names around them (Lombok ahead of a member that is a processor).
func TestPackagesKeepTheirPlace(t *testing.T) {
	file := func(role, path string) protocol.MaterialInput {
		return protocol.MaterialInput{Role: role, Path: path}
	}
	pkg := func(role, name string, at int, id string) pkgInput {
		return pkgInput{role: role, name: name, at: at,
			pkg: protocol.ResolvedPackage{Package: id}, file: protocol.PackageFile{Name: "jar"}}
	}
	for _, c := range []struct {
		name   string
		inputs []protocol.MaterialInput
		pkgs   []pkgInput
		want   map[string][]string
	}{
		{"none", []protocol.MaterialInput{file("cp", "a")}, nil, map[string][]string{"cp": {"a"}}},
		{"only packages", nil, []pkgInput{pkg("cp", "", 0, "p"), pkg("cp", "", 0, "q")},
			map[string][]string{"cp": {"p/jar", "q/jar"}}},
		{"first, between and last", []protocol.MaterialInput{file("proc", "a"), file("proc", "b")},
			[]pkgInput{pkg("proc", "", 0, "p"), pkg("proc", "", 1, "q"), pkg("proc", "", 1, "r"), pkg("proc", "", 2, "s")},
			map[string][]string{"proc": {"p/jar", "a", "q/jar", "r/jar", "b", "s/jar"}}},
		{"a name before a role", []protocol.MaterialInput{file("tool", "a")}, []pkgInput{pkg("cp", "tool", 1, "p")},
			map[string][]string{"tool": {"p/jar"}, "cp": {"p/jar"}, "other": nil}},
	} {
		t.Run(c.name, func(t *testing.T) {
			x := &Executor{opts: RunOptions{Packages: nameFetcher{}, Env: []string{}}}
			p := &prepared{inputs: c.inputs, pkgs: c.pkgs}
			if err := x.materializePackages(context.Background(), &PlannedAction{}, p); err != nil {
				t.Fatal(err)
			}
			for name, want := range c.want {
				if got := p.inputPaths(name); !reflect.DeepEqual(got, want) {
					t.Errorf("%s: %q, want %q", name, got, want)
				}
			}
			if p.pkgs != nil {
				t.Error("packages left to fetch")
			}
		})
	}
}
