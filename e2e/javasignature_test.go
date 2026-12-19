package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The signature tool on a Java workspace through the real binary: an interface method with its
// implementations (a class, a record, an anonymous class) and every call through it; an overload
// named by its parameter types, its arguments reordered; a varargs parameter made an array; a
// method reference that fixes its parameters, and a constructor, refused with the call to make.
func TestJavaSignature(t *testing.T) {
	e := javaEnv(t)
	start := func(t *testing.T, extra map[string]string) (*env, string) {
		t.Helper()
		e := e.sub(t)
		dir := fixture(t, "javagraph")
		for p, text := range extra {
			write(t, filepath.Join(dir, filepath.FromSlash(p)), text)
		}
		if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
			t.Fatalf("build: %s", r)
		}
		return e, dir
	}
	read := func(t *testing.T, dir, p string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	has := func(t *testing.T, dir, p string, want, not []string) {
		t.Helper()
		s := read(t, dir, p)
		for _, w := range want {
			if !strings.Contains(s, w) {
				t.Errorf("%s lacks %q:\n%s", p, w, s)
			}
		}
		for _, w := range not {
			if strings.Contains(s, w) {
				t.Errorf("%s still has %q:\n%s", p, w, s)
			}
		}
	}
	const (
		shape   = "api/src/main/java/shapes/api/Shape.java"
		area    = "api/src/main/java/shapes/api/Area.java"
		square  = "impl/src/main/java/shapes/impl/Square.java"
		circle  = "impl/src/main/java/shapes/impl/Circle.java"
		gallery = "impl/src/main/java/shapes/impl/Gallery.java"
	)

	t.Run("an interface method, its class, record and anonymous implementations, and every call", func(t *testing.T) {
		e, dir := start(t, nil)
		r := e.jk(dir, "code", "signature", "Shape.area", "double scale <- 1")
		if r.code != 0 || !strings.Contains(r.stdout, "Changed the parameters of Shape.area to (double scale)") || !strings.Contains(r.stdout, "Checked by JumpKick") {
			t.Fatalf("signature: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, shape, []string{"double area(double scale);", `" of area " + area(1);`}, []string{"area()"})
		has(t, dir, square, []string{"public double area(double scale) {"}, nil)
		has(t, dir, circle, []string{"public double area(double scale) {"}, nil)
		has(t, dir, gallery, []string{"public double area(double scale) {", "unit.area(1) + s.area(1);"}, []string{"area()"})
		has(t, dir, area, []string{"return s.area(1);"}, nil)
		// The same call again changes nothing and says so.
		if r := e.jk(dir, "code", "signature", "Shape.area", "scale"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "already declares these parameters") {
			t.Errorf("again: %s", r)
		}
	})

	// The bench (tks-ab3): an agent added the parameter to the declaration by hand, then asked. The
	// workspace does not compile, so its facts are not exact: refused, saying so and naming the
	// route that works, with the call.
	t.Run("a parameter added by hand first: refused, naming the route", func(t *testing.T) {
		e, dir := start(t, nil)
		before := read(t, dir, shape)
		write(t, filepath.Join(dir, filepath.FromSlash(shape)), strings.Replace(before, "double area();", "double area(double scale);", 1))
		r := e.jk(dir, "code", "signature", "Shape.area", "double scale <- 1", "--propagate")
		out := r.stdout + r.stderr
		if r.code == 0 || !strings.Contains(out, "the workspace does not build now") || !strings.Contains(out, "If a parameter added by hand broke it") ||
			!strings.Contains(out, "Try: jk code signature Shape.area 'double scale <- 1' --propagate=1") {
			t.Fatalf("signature after a hand edit: %s", r)
		}
	})

	t.Run("an overload by its parameter types, its arguments swapped; a varargs parameter made an array", func(t *testing.T) {
		e, dir := start(t, nil)
		r := e.jk(dir, "code", "signature", "Area.of(Shape,Shape)", "b", "a")
		if r.code != 0 || !strings.Contains(r.stdout, "1 declaration and 1 call in 2 files") || !strings.Contains(r.stdout, "Checked by JumpKick") {
			t.Fatalf("swap: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, area, []string{"public static double of(Shape b, Shape a) {", "return of(a) + of(b);"}, nil)
		has(t, dir, gallery, []string{"Area.of(s, c);", "{@link Area#of(Shape)}"}, nil)

		r = e.jk(dir, "code", "signature", "Area.of(Shape[])", "Shape[] shapes")
		if r.code != 0 || !strings.Contains(r.stdout, "Checked by JumpKick") {
			t.Fatalf("varargs to an array: %s\n%s", r, e.jkdLogTail())
		}
		has(t, dir, area, []string{"public static double of(Shape[] shapes) {"}, []string{"Shape... shapes"})
		has(t, dir, gallery, []string{"Area.of(new Shape[] {c, s, new Square()});"}, nil)
	})

	t.Run("a method reference fixes the parameters; a constructor is refused; each with the call to make", func(t *testing.T) {
		const sizes = "impl/src/main/java/shapes/impl/Sizes.java"
		e, dir := start(t, map[string]string{
			sizes: "package shapes.impl;\n\nimport java.util.function.IntUnaryOperator;\nimport shapes.api.Area;\nimport shapes.api.Op;\n\n" +
				"final class Sizes {\n    static final IntUnaryOperator DEPTH = Area::depth;\n    static final Op INC = x -> x + 1;\n\n    private Sizes() {}\n}\n",
			"api/src/main/java/shapes/api/Op.java": "package shapes.api;\n\npublic interface Op {\n    int apply(int x);\n}\n"})
		before := read(t, dir, area)
		r := e.jk(dir, "code", "signature", "Area.depth", "n", "int step <- 1")
		out := r.stdout + r.stderr
		if r.code == 0 || !strings.Contains(out, "1 use of Area.depth cannot follow a change of its parameters: a method reference") ||
			!strings.Contains(out, sizes+":8") || !strings.Contains(out, "Try: jk code usages Area.depth") {
			t.Errorf("a method reference: %s", r)
		}
		r = e.jk(dir, "code", "signature", "Square.Square(double)", "side", "int sides <- 4")
		out = r.stdout + r.stderr
		if r.code == 0 || !strings.Contains(out, "is the constructor of a class") || !strings.Contains(out, "Try: jk code usages") {
			t.Errorf("a constructor: %s", r)
		}
		// A lambda implements an interface's one method without naming it: the proof fails, and
		// the refusal says why and where to look.
		r = e.jk(dir, "code", "signature", "Op.apply", "x", "int step <- 1")
		out = r.stdout + r.stderr
		if r.code == 0 || !strings.Contains(out, "Maybe why: api/src/main/java/shapes/api/Op.java:4: it is the one abstract method of its interface") ||
			!strings.Contains(out, "Try: jk code usages") {
			t.Errorf("a lambda: %s", r)
		}
		if s := read(t, dir, "api/src/main/java/shapes/api/Op.java"); !strings.Contains(s, "int apply(int x);") {
			t.Errorf("Op.java was not restored:\n%s", s)
		}
		if read(t, dir, area) != before {
			t.Error("a refusal edited Area.java")
		}
		// A retype keeps the reference: it is proven by the build and kept.
		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		got, isErr := c.tool("code", map[string]any{"verb": "signature", "address": "Area.depth", "params": []string{"final int n"}, "dir": dir})
		if isErr || !strings.Contains(got, "Checked by JumpKick") {
			t.Fatalf("a retype through the code tool: %v\n%s\n%s", isErr, got, e.jkdLogTail())
		}
		has(t, dir, area, []string{"public static int depth(final int n) {"}, nil)
	})
}
