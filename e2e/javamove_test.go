package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A Java type moved to another package through the real binary: the qualified rename moves Area
// from shapes.api to shapes.calc with every use across members, the class file and the import of
// the fixtures' source set; a resource naming its qualified name is listed and applied with also;
// a file moved to another package's directory moves its annotation type; a move a package-private
// member would break, and a rename with the move, are refused with the reason and a Try: line, and
// nothing moves.
func TestJavaMoveType(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	const props = "impl/src/main/resources/shapes.properties"
	if err := os.MkdirAll(filepath.Join(dir, "impl", "src", "main", "resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, filepath.FromSlash(props)), "sum = shapes.api.Area\nother = shapes.api.AreaUnit\n")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	read := func(p string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	gone := func(p string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err == nil {
			t.Errorf("%s is still there", p)
		}
	}

	r := e.jk(dir, "code", "rename", "shapes.api.Area", "shapes.calc.Sum")
	if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, "a move keeps the type's name") || !strings.Contains(out, "Try: rename it first") {
		t.Fatalf("a rename with the move: want a refusal: %s", r)
	}
	r = e.jk(dir, "code", "rename", "shapes.api.Area", "shapes.calc.Area")
	for _, w := range []string{"Moved shapes.api.Area to shapes.calc.Area", "Imports changed in 2 files", "api/src/main/java/shapes/calc/Area.java:1",
		"impl/src/main/java/shapes/impl/Gallery.java", "Mentions of the old name, not edited (1):", "c1 text " + props + ":1", "Checked by JumpKick: build #"} {
		if r.code != 0 || !strings.Contains(r.stdout, w) {
			t.Fatalf("type move: want %q: %s\n%s", w, r, e.jkdLogTail())
		}
	}
	gone("api/src/main/java/shapes/api/Area.java")
	if s := read("api/src/main/java/shapes/calc/Area.java"); !strings.HasPrefix(s, "package shapes.calc;\n\nimport java.util.List;\nimport shapes.api.Shape;\n") {
		t.Errorf("the moved file:\n%s", s)
	}
	if s := read("impl/src/main/java/shapes/impl/Gallery.java"); !strings.Contains(s, "import shapes.calc.Area;") || strings.Contains(s, "shapes.api.Area") {
		t.Errorf("Gallery.java:\n%s", s)
	}
	if s := read("impl/src/fixtures/java/shapes/impl/Shapes.java"); !strings.Contains(s, "import shapes.calc.Area;") {
		t.Errorf("the fixtures' Shapes.java:\n%s", s)
	}
	r = e.jk(dir, "code", "rename", "shapes.api.Area", "shapes.calc.Area", "--also", "c1")
	if r.code != 0 || !strings.Contains(r.stdout, "Applied c1") {
		t.Fatalf("also c1: %s", r)
	}
	if s := read(props); s != "sum = shapes.calc.Area\nother = shapes.api.AreaUnit\n" {
		t.Errorf("%s after also:\n%s", props, s)
	}

	r = e.jk(dir, "code", "rename", "file:api/src/main/java/shapes/api/Measured.java", "api/src/main/java/shapes/meta/Measured.java")
	if r.code != 0 || !strings.Contains(r.stdout, "Moved api/src/main/java/shapes/api/Measured.java to api/src/main/java/shapes/meta/Measured.java") ||
		!strings.Contains(r.stdout, "impl/src/main/java/shapes/impl/Circle.java") || !strings.Contains(r.stdout, "Checked by JumpKick: build #") {
		t.Fatalf("file move: %s\n%s", r, e.jkdLogTail())
	}
	gone("api/src/main/java/shapes/api/Measured.java")
	if s := read("api/src/main/java/shapes/meta/Measured.java"); !strings.HasPrefix(s, "package shapes.meta;\n") {
		t.Errorf("the moved file:\n%s", s)
	}
	if s := read("impl/src/main/java/shapes/impl/Circle.java"); !strings.Contains(s, "import shapes.meta.Measured;") {
		t.Errorf("Circle.java:\n%s", s)
	}
	// A dotted package name: the file keeps its name in that package's directory under its source
	// root; a name without the extension that is no package is refused.
	r = e.jk(dir, "code", "rename", "file:api/src/main/java/shapes/meta/Measured.java", "Metric")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "does not end in .java") {
		t.Fatalf("a bare name without the extension: want a refusal: %s", r)
	}
	r = e.jk(dir, "code", "rename", "file:api/src/main/java/shapes/meta/Measured.java", "shapes.metrics")
	if r.code != 0 || !strings.Contains(r.stdout, "Moved api/src/main/java/shapes/meta/Measured.java into package shapes.metrics: api/src/main/java/shapes/metrics/Measured.java") ||
		!strings.Contains(r.stdout, "Checked by JumpKick: build #") {
		t.Fatalf("file move to a package: %s\n%s", r, e.jkdLogTail())
	}
	gone("api/src/main/java/shapes/meta/Measured.java")
	if s := read("api/src/main/java/shapes/metrics/Measured.java"); !strings.HasPrefix(s, "package shapes.metrics;\n") {
		t.Errorf("the file moved to a package:\n%s", s)
	}
	if s := read("impl/src/main/java/shapes/impl/Circle.java"); !strings.Contains(s, "import shapes.metrics.Measured;") {
		t.Errorf("Circle.java after the move to a package:\n%s", s)
	}

	// Square's package-private grow() and resized, used from its package: refused, nothing moves.
	write(t, filepath.Join(dir, "impl", "src", "main", "java", "shapes", "impl", "Grower.java"),
		"package shapes.impl;\n\nfinal class Grower {\n    static Square twice(Square s) {\n        return s.grow();\n    }\n}\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	before := read("impl/src/main/java/shapes/impl/Square.java")
	r = e.jk(dir, "code", "rename", "shapes.impl.Square", "shapes.geom.Square")
	out := r.stdout + r.stderr
	if r.code == 0 || !regexp.MustCompile(`Grower\.java uses shapes\.impl\.Square\.grow\(\), which is package-private`).MatchString(out) ||
		!strings.Contains(out, "Try: make what is named public") {
		t.Fatalf("a package-private member: want a refusal: %s", r)
	}
	if read("impl/src/main/java/shapes/impl/Square.java") != before {
		t.Error("a refused move edited Square.java")
	}
}
