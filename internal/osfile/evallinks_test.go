package osfile

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// evalSymlinksUses is every use of filepath.EvalSymlinks outside tests, by file, with how many
// there are and why each is right. It refuses a path through a Windows junction, so a caller that
// resolves a path uses EvalLinks (or RealPath, for one that may not exist); add an entry only for a
// use that must not follow junctions.
var evalSymlinksUses = map[string]struct {
	n   int
	why string
}{
	"internal/osfile/evallinks_other.go":   {1, "EvalLinks itself where there are no junctions"},
	"internal/osfile/evallinks_windows.go": {1, "EvalLinks' fallback on a volume with no DOS name; evalByName makes a junction an error, which EvalSymlinks does not when it is the last element"},
}

func TestEvalSymlinksIsNotUsed(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if de.IsDir() {
			// Not this module's Go: hidden directories, fixtures, the Java tree, outputs.
			if n := de.Name(); rel != "." && (strings.HasPrefix(n, ".") || n == "testdata" || n == "node_modules" || rel == "packs/java/jvm" || rel == "target") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, use := range evalSymlinks(f) {
			got[rel]++
			if a := evalSymlinksUses[rel]; got[rel] > a.n {
				t.Errorf("%s:%d: filepath.EvalSymlinks refuses a path through a Windows junction: use osfile.EvalLinks, or list the use in evalSymlinksUses with why it must not follow one",
					rel, fset.Position(use.Pos()).Line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for f, a := range evalSymlinksUses {
		if got[f] < a.n {
			t.Errorf("evalSymlinksUses[%q] allows %d uses, the file has %d: lower or remove the entry", f, a.n, got[f])
		}
	}
}

// evalSymlinks is every mention of path/filepath's EvalSymlinks in f, called or passed on, under
// whatever name f imports the package.
func evalSymlinks(f *ast.File) []ast.Node {
	name := ""
	for _, im := range f.Imports {
		if p, _ := strconv.Unquote(im.Path.Value); p == "path/filepath" {
			name = "filepath"
			if im.Name != nil {
				name = im.Name.Name
			}
		}
	}
	if name == "" {
		return nil
	}
	var out []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SelectorExpr:
			if x, ok := n.X.(*ast.Ident); ok && x.Name == name && n.Sel.Name == "EvalSymlinks" {
				out = append(out, n)
			}
		case *ast.Ident:
			if name == "." && n.Name == "EvalSymlinks" {
				out = append(out, n)
			}
		}
		return true
	})
	return out
}

func TestEvalSymlinksIsFound(t *testing.T) {
	for _, c := range []struct {
		src  string
		want int
	}{
		{"import \"path/filepath\"\nvar f, _ = filepath.EvalSymlinks(p)", 1},
		{"import fp \"path/filepath\"\nvar f = fp.EvalSymlinks", 1},
		{"import . \"path/filepath\"\nvar f, _ = EvalSymlinks(p)", 1},
		{"import \"path/filepath\"\nvar f = filepath.Clean(p) // filepath.EvalSymlinks", 0},
		{"import filepath \"example.test/other\"\nvar f = filepath.EvalSymlinks", 0},
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", "package x\n"+c.src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(evalSymlinks(f)); got != c.want {
			t.Errorf("%q: %d uses found, want %d", c.src, got, c.want)
		}
	}
}
