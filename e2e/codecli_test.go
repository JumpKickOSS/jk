package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// jk code's refactoring and reading verbs on the command line, as the earlier client had them:
// each asks the tool an agent asks (jkd's MCP), so the answer is the same text. A refactoring this
// jkd has no backend for fails and says so.
func TestJavaCodeVerbs(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	if r := e.jk(dir, "code", "read", "Area.of"); r.code != 0 || !strings.Contains(r.stdout, "public static double of(Shape s)") {
		t.Errorf("jk code read: %s", r)
	}
	if r := e.jk(dir, "code", "usages", "-t", "Area.of"); r.code != 0 || !strings.Contains(r.stdout, "Gallery") {
		t.Errorf("jk code usages -t: %s", r)
	}
	if r := e.jk(dir, "code", "find", "*", "-E", "Object", "-p", "public", "-t", "type"); r.code != 0 {
		t.Errorf("jk code find -p -E: %s", r)
	}
	if r := e.jk(dir, "code", "find", "*", "-I", "Shape"); r.code != 0 || !strings.Contains(r.stdout, "Square") || !strings.Contains(r.stdout, "Circle") {
		t.Errorf("jk code find -I Shape: %s", r)
	}
	r := e.jk(dir, "code", "rename", "Square.grow", "doubled")
	if r.code != 0 || !strings.Contains(r.stdout, "Renamed Square.grow to doubled") {
		t.Fatalf("jk code rename: %s", r)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "impl/src/main/java/shapes/impl/Square.java"))
	if !strings.Contains(string(b), "Square doubled()") {
		t.Errorf("Square.java after the rename:\n%s", b)
	}
	if r := e.jk(dir, "code", "delete", "Area.of"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Nothing was deleted") {
		t.Errorf("jk code delete of a used method: %s", r)
	}
	if r := e.jk(dir, "-O", "jsonl", "code", "delete", "Square.doubled"); r.code != 0 || !strings.Contains(r.stdout, `"type":"code-delete"`) {
		t.Errorf("jk code delete of an unused method: %s", r)
	}
}

// jk code move of a static method's every overload to another class, through the real build:
// the qualifier of every use names the new class (imported where it is not seen), the moved
// bodies' calls of each other stay, a documentation link follows, an import only the moved uses
// needed goes, and the rebuild proves it. A move the compiler would refuse is undone; an instance
// method is refused before anything is written.
func TestJavaMove(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	write(t, filepath.Join(dir, "api/src/main/java/shapes/api/Sums.java"), `package shapes.api;

/** Where the sums go. */
public final class Sums {
    private Sums() {}
}
`)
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
	if r := e.jk(dir, "code", "move", "Square.grow", "Gallery"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "instance member") {
		t.Errorf("an instance method: %s", r)
	}
	r := e.jk(dir, "code", "move", "Area.of", "Sums")
	if r.code != 0 || !strings.Contains(r.stdout, "Moved Area.of to") || !strings.Contains(r.stdout, "Checked by JumpKick") ||
		!strings.Contains(r.stdout, "Tests not run: a move needs only the proof above; jk test runs them.") {
		t.Fatalf("jk code move: %s", r)
	}
	area, sums, gallery := read("api/src/main/java/shapes/api/Area.java"), read("api/src/main/java/shapes/api/Sums.java"), read("impl/src/main/java/shapes/impl/Gallery.java")
	if strings.Contains(area, "of(") || !strings.Contains(area, "private Area() {}") {
		t.Errorf("Area.java:\n%s", area)
	}
	for _, want := range []string{"public static double of(Shape s)", "return of(a) + of(b);", "public static double of(Shape... shapes)", "import java.util.List;"} {
		if !strings.Contains(sums, want) {
			t.Errorf("Sums.java lacks %q:\n%s", want, sums)
		}
	}
	for _, want := range []string{"Sums.of(c)", "Sums.of(c, s)", "Sums.of(List.of(c, s))", "{@link Sums#of(Shape)}", "import shapes.api.Sums;"} {
		if !strings.Contains(gallery, want) {
			t.Errorf("Gallery.java lacks %q:\n%s", want, gallery)
		}
	}
	if strings.Contains(gallery, "import shapes.api.Area;") {
		t.Errorf("Gallery.java still imports Area:\n%s", gallery)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Errorf("the tree after the move: %s", r)
	}
	// impl's Gallery is no place for it while api uses it: api does not see impl. The build says
	// so and every file is put back.
	write(t, filepath.Join(dir, "api/src/main/java/shapes/api/Total.java"), "package shapes.api;\n\npublic final class Total {\n    private Total() {}\n\n    public static double of(Shape s) {\n        return Sums.of(s);\n    }\n}\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build with Total: %s", r)
	}
	before := read("api/src/main/java/shapes/api/Sums.java")
	if r := e.jk(dir, "code", "move", "Sums.of", "Gallery"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Nothing was kept") {
		t.Errorf("a move that cannot compile: %s", r)
	}
	if read("api/src/main/java/shapes/api/Sums.java") != before {
		t.Error("the failed move was not undone")
	}
}

// jk code pull-up of an instance method to the class its class extends: its uses bind there as
// written, so only the declaration moves; one that uses its class's own state is refused.
func TestJavaPullUp(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	impl := "impl/src/main/java/shapes/impl/"
	write(t, filepath.Join(dir, impl+"Base.java"), "package shapes.impl;\n\npublic abstract class Base {\n    protected double unit() {\n        return 1;\n    }\n}\n")
	write(t, filepath.Join(dir, impl+"Tile.java"), `package shapes.impl;

import java.util.List;

public class Tile extends Base {
    private int laid;

    /** Twice the unit, as many times as given. */
    public double twice(int times) {
        return List.of(times).size() * unit() * 2;
    }

    int lay() {
        return ++laid;
    }
}
`)
	write(t, filepath.Join(dir, impl+"Floor.java"), "package shapes.impl;\n\nfinal class Floor {\n    private Floor() {}\n\n    static double cover(Tile t) {\n        return t.twice(3);\n    }\n}\n")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	if r := e.jk(dir, "code", "pull-up", "Tile.lay"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "it uses Tile.laid") {
		t.Errorf("a method using its class's own field: %s", r)
	}
	r := e.jk(dir, "code", "pull-up", "Tile.twice")
	if r.code != 0 || !strings.Contains(r.stdout, "Pulled Tile.twice up to") {
		t.Fatalf("jk code pull-up: %s", r)
	}
	base, _ := os.ReadFile(filepath.Join(dir, impl+"Base.java"))
	tile, _ := os.ReadFile(filepath.Join(dir, impl+"Tile.java"))
	for _, want := range []string{"public double twice(int times)", "/** Twice the unit", "import java.util.List;"} {
		if !strings.Contains(string(base), want) {
			t.Errorf("Base.java lacks %q:\n%s", want, base)
		}
	}
	if strings.Contains(string(tile), "twice") || strings.Contains(string(tile), "import java.util.List;") {
		t.Errorf("Tile.java:\n%s", tile)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, impl+"Floor.java")); !strings.Contains(string(b), "t.twice(3)") {
		t.Errorf("Floor.java's call was edited:\n%s", b)
	}
}
