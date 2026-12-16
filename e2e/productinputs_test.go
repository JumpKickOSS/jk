package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

// The go command's test cache answers this package "(cached)" when its test binary and what the
// tests read did not change. What jk is built from is neither: TestMain builds jk in a child go
// build (and some tests build their toy packs, e2e/casepack and e2e/delegatepack, the same way),
// and the daemon reads the Java pack's files under packs/ in a child too. Nothing the test process
// itself opens. So after a product change go (and jk test, which asks go) answered the last
// run's verdict.
//
// productInputs makes those dependencies visible to go instead of turning its cache off: the
// tests stat every source file the built programs compile or embed (each listed by go list -deps,
// ignored-by-constraint files too), each of their directories (a file added or removed moves its
// mtime), go.mod and go.sum, and the Java pack's descriptor and jars. go records each stat in the
// test log and checks it on the next run (size, mode and modification time); an edit anywhere in
// them runs the tests again, an edit elsewhere (a test file, a doc) does not. The stats must
// happen inside m.Run, where go's test log is on, not in TestMain: newEnv, which every test that
// starts jk goes through, does them once per test binary.
var productInputs struct {
	once  sync.Once
	paths []string
}

// builtPackages are the packages a test binary of this package builds and runs in a child.
var builtPackages = []string{"./cmd/jk", "./e2e/casepack", "./e2e/delegatepack"}

// listProductInputs is what the programs the tests build and start are made of, under root: the
// directories and files productInputs describes.
func listProductInputs(root string) ([]string, error) {
	args := append([]string{"list", "-deps", "-json=Dir,Module,GoFiles,CgoFiles,CFiles,CXXFiles,HFiles,SFiles,SysoFiles,EmbedFiles,IgnoredGoFiles"}, builtPackages...)
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			err = fmt.Errorf("%v\n%s", err, ee.Stderr)
		}
		return nil, fmt.Errorf("go list: %w", err)
	}
	type pkg struct {
		Dir    string
		Module *struct{ Main bool }

		GoFiles, CgoFiles, CFiles, CXXFiles, HFiles, SFiles []string
		SysoFiles, EmbedFiles, IgnoredGoFiles               []string
	}
	seen := map[string]bool{}
	var paths []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	add(filepath.Join(root, "go.mod"))
	add(filepath.Join(root, "go.sum"))
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p pkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list: %w", err)
		}
		if p.Module == nil || !p.Module.Main {
			continue // the standard library and modules, which go.sum and the toolchain pin
		}
		add(p.Dir)
		for _, files := range [][]string{p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.HFiles, p.SFiles, p.SysoFiles, p.EmbedFiles, p.IgnoredGoFiles} {
			for _, f := range files {
				f = filepath.Join(p.Dir, filepath.FromSlash(f))
				add(filepath.Dir(f))
				add(f)
			}
		}
	}
	// What the daemon loads of the Java pack when a test points JK_PACKS at packs/: its
	// descriptors, and the jars assemble.sh builds into lib and plugins.
	javaPack := filepath.Join(root, "packs", "java")
	for _, f := range []string{"pack.json", "describe.json", "lib", "plugins"} {
		add(filepath.Join(javaPack, f))
	}
	for _, d := range []string{"lib", "plugins"} {
		ents, _ := os.ReadDir(filepath.Join(javaPack, d))
		for _, e := range ents {
			add(filepath.Join(javaPack, d, e.Name()))
		}
	}
	slices.Sort(paths)
	return paths, nil
}

// recordProductInputs stats each product input once per test binary, so that go's test log holds
// them (see productInputs).
func recordProductInputs() {
	productInputs.once.Do(func() {
		for _, p := range productInputs.paths {
			_, _ = os.Stat(p)
		}
	})
}

// TestProductInputsCoverWhatJkIsBuiltFrom: the inputs the tests stat for go's test cache hold
// what jk compiles and embeds and the directories a new file would land in, not the tests' own
// files nor the docs.
func TestProductInputsCoverWhatJkIsBuiltFrom(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go on PATH")
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	paths, err := listProductInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		rel  string
		want bool
	}{
		{"go.mod", true},
		{"go.sum", true},
		{"cmd/jk", true},
		{"cmd/jk/main.go", true},
		{"internal/pipeline/run.go", true}, // a package the test binary does not import
		{"internal/gopack/plan.go", true},
		{"web/static/app.js", true}, // embedded
		{"e2e/casepack", true},
		{"packs/java/pack.json", true},
		{"internal/pipeline/activation_cache_test.go", false},
		{"e2e/harness_test.go", false},
		{"docs/plan.md", false},
	} {
		if got := slices.Contains(paths, filepath.Join(root, filepath.FromSlash(c.rel))); got != c.want {
			t.Errorf("%s: an input %v, want %v", c.rel, got, c.want)
		}
	}
}
