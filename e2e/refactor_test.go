package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// The rename and delete tools on the Java fixture, through jk mcp: each case builds a fresh copy,
// calls the tool, and checks what jkd wrote and said. Cases from the old engine's GraphRenameTest,
// RenameFieldTest, RenameTypeTest and SafeDeleteTest, as far as the fixture's code allows.
func TestJavaRefactor(t *testing.T) {
	e := javaEnv(t)
	start := func(t *testing.T) (string, *mcpClient) {
		t.Helper()
		e := e.sub(t)
		dir := fixture(t, "javagraph")
		if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
			t.Fatalf("build: %s", r)
		}
		c := e.mcpFor(t, dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		return dir, c
	}
	read := func(t *testing.T, dir, p string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	const square = "impl/src/main/java/shapes/impl/Square.java"
	const gallery = "impl/src/main/java/shapes/impl/Gallery.java"
	const circle = "impl/src/main/java/shapes/impl/Circle.java"
	const shape = "api/src/main/java/shapes/api/Shape.java"

	t.Run("an interface method, its implementations and every call through it", func(t *testing.T) {
		dir, c := start(t)
		out, isErr := c.tool("rename", map[string]any{"address": "Shape.area", "to": "surface", "dir": dir, "check": false})
		if isErr || !strings.Contains(out, "Renamed Shape.area to surface") || !strings.Contains(out, "Checked by JumpKick") {
			t.Fatalf("rename: %v\n%s", isErr, out)
		}
		for _, p := range []string{shape, square, circle, gallery} {
			if s := read(t, dir, p); strings.Contains(s, "area()") || !strings.Contains(s, "surface()") {
				t.Errorf("%s still names area() or lacks surface():\n%s", p, s)
			}
		}
		// The same call again changes nothing and says so.
		out, _ = c.tool("rename", map[string]any{"address": "Shape.area", "to": "surface", "dir": dir, "check": false})
		if !strings.Contains(out, "Already renamed") {
			t.Errorf("again: %s", out)
		}
	})

	t.Run("a type, its constructors, its file and every use", func(t *testing.T) {
		dir, c := start(t)
		out, isErr := c.tool("rename", map[string]any{"address": "Square", "to": "Box", "dir": dir, "check": true})
		if isErr || !strings.Contains(out, "Moved "+square) {
			t.Fatalf("rename: %v\n%s", isErr, out)
		}
		if _, err := os.Stat(filepath.Join(dir, square)); err == nil {
			t.Error("Square.java is still there")
		}
		box := read(t, dir, "impl/src/main/java/shapes/impl/Box.java")
		for _, want := range []string{"public class Box implements Shape", "public Box(double side)", "public Box()", "return new Box(side * 2)", "this(1)"} {
			if !strings.Contains(box, want) {
				t.Errorf("Box.java lacks %q:\n%s", want, box)
			}
		}
		if g := read(t, dir, gallery); strings.Contains(g, "Square") || !strings.Contains(g, "new Box(3)") {
			t.Errorf("Gallery.java:\n%s", g)
		}
		if !strings.Contains(out, "passed") {
			t.Errorf("check: no test line:\n%s", out)
		}
	})

	t.Run("a field and every read and write", func(t *testing.T) {
		dir, c := start(t)
		out, isErr := c.tool("rename", map[string]any{"address": "Square.side", "to": "edge", "dir": dir, "check": false})
		if isErr {
			t.Fatalf("rename: %s", out)
		}
		// The constructor's parameter assigned to the field goes with it.
		if !strings.Contains(out, "side → edge (parameter of Square(double), assigned to it)") {
			t.Errorf("rename does not name the parameter taken:\n%s", out)
		}
		s := read(t, dir, square)
		for _, want := range []string{"private final double edge;", "public Square(double edge) {", "this.edge = edge;", "return edge * edge;", "new Square(edge * 2)"} {
			if !strings.Contains(s, want) {
				t.Errorf("Square.java lacks %q:\n%s", want, s)
			}
		}
	})

	t.Run("a record component and its accessor", func(t *testing.T) {
		dir, c := start(t)
		out, isErr := c.tool("rename", map[string]any{"address": "Circle.radius", "to": "r", "dir": dir, "check": false})
		if isErr {
			t.Fatalf("rename: %s", out)
		}
		if s := read(t, dir, circle); !strings.Contains(s, "record Circle(double r)") || !strings.Contains(s, "r * r") {
			t.Errorf("Circle.java:\n%s", s)
		}
	})

	// A record's compact constructor assigns its implicit parameter, which is the component: it
	// goes with it, as an explicit constructor's parameter assigned to the field does; a with-er's,
	// passed on rather than assigned, is left and said.
	t.Run("a record component with its constructors' parameters", func(t *testing.T) {
		dir, c := start(t)
		const tag = "impl/src/main/java/shapes/impl/Tag.java"
		write(t, filepath.Join(dir, filepath.FromSlash(tag)), `package shapes.impl;

public record Tag(String label, int weight) {
    public Tag {
        label = label.trim();
    }

    public Tag(String label) {
        this(label, 1);
    }

    Tag withLabel(String label) {
        return new Tag(label, weight);
    }
}
`)
		out, isErr := c.tool("rename", map[string]any{"address": "Tag.label", "to": "name", "dir": dir, "check": false})
		t.Logf("rename Tag.label:\n%s", out)
		if isErr {
			t.Fatalf("rename: %s", out)
		}
		if !strings.Contains(out, "label → name (parameter of Tag(String,int), declared by it)") ||
			!strings.Contains(out, "label in Tag.withLabel(String) (not assigned to the field)") {
			t.Errorf("rename does not say which parameters went with the component and which stayed:\n%s", out)
		}
		s := read(t, dir, tag)
		for _, want := range []string{"record Tag(String name, int weight)", "name = name.trim();", "Tag withLabel(String label)"} {
			if !strings.Contains(s, want) {
				t.Errorf("Tag.java lacks %q:\n%s", want, s)
			}
		}
	})

	t.Run("refusals write nothing", func(t *testing.T) {
		dir, c := start(t)
		before := read(t, dir, square)
		for _, tc := range []struct{ address, to, want string }{
			{"Square.grow", "area", "already declares area"},
			{"Square.grow", "class", "reserved word"},
			{"Square.grow", "a.b.grow", `to move it to another type: call(tool="move", args={"address": "Square.grow", "to": "a.b"}).`},
			{"Square.nothing", "x", "no declaration"},
			{"Square.side", "resized", "already declares resized"},
		} {
			out, isErr := c.tool("rename", map[string]any{"address": tc.address, "to": tc.to, "dir": dir})
			if !isErr || !strings.Contains(out, tc.want) || !strings.Contains(out, "Nothing was edited") {
				t.Errorf("rename %s to %s: %v\n%s", tc.address, tc.to, isErr, out)
			}
		}
		if read(t, dir, square) != before {
			t.Error("a refusal edited Square.java")
		}
		// The call the member's refusal names, pasted, reaches move: its own refusal (no type a.b),
		// not one of the call's form.
		out, isErr := c.tool("call", map[string]any{"tool": "move", "args": map[string]any{"address": "Square.grow", "to": "a.b", "dir": dir}})
		if !isErr || !strings.Contains(out, "Nothing was moved: no type in this workspace is a.b.") {
			t.Errorf("the refusal's move call: %v\n%s", isErr, out)
		}
		if read(t, dir, square) != before {
			t.Error("the move call edited Square.java")
		}
	})

	t.Run("a rename that does not compile is undone whole", func(t *testing.T) {
		dir, c := start(t)
		before := read(t, dir, square)
		// Square grow() returning Square cannot be Object's int hashCode().
		out, isErr := c.tool("rename", map[string]any{"address": "Square.grow", "to": "hashCode", "dir": dir})
		if !isErr || !strings.Contains(out, "build failed") {
			t.Fatalf("rename: %v\n%s", isErr, out)
		}
		if read(t, dir, square) != before {
			t.Error("Square.java was not restored")
		}
		// The compiler's message and its line reach the agent (MCP), the person (plain output)
		// and a script (-O jsonl, stderr empty).
		const why, line = "cannot override hashCode() in java.lang.Object", "Square grow() {"
		if !strings.Contains(out, why) || !strings.Contains(out, line) {
			t.Errorf("MCP: the answer lacks the compiler's message or its line:\n%s", out)
		}
		e := e.sub(t)
		if r := e.jk(dir, "code", "rename", "Square.grow", "hashCode"); r.code == 0 || !strings.Contains(r.stderr, why) || !strings.Contains(r.stderr, line) {
			t.Errorf("plain: %s", r)
		}
		if r := e.jk(dir, "-O", "jsonl", "code", "rename", "Square.grow", "hashCode"); r.code == 0 || !strings.Contains(r.stdout, `"type":"code-rename"`) ||
			!strings.Contains(r.stdout, why) || r.stderr != "" {
			t.Errorf("-O jsonl: %s", r)
		}
		if read(t, dir, square) != before {
			t.Error("Square.java was not restored after the command-line renames")
		}
	})

	t.Run("a rename a local would shadow is undone by the proof", func(t *testing.T) {
		dir, c := start(t)
		p := "impl/src/main/java/shapes/impl/Counter.java"
		write(t, filepath.Join(dir, p), "package shapes.impl;\n\nclass Counter {\n    int total;\n\n    int add(int count) {\n        return total + count;\n    }\n}\n")
		before := read(t, dir, p)
		out, isErr := c.tool("rename", map[string]any{"address": "Counter.total", "to": "count", "dir": dir})
		if !isErr || !strings.Contains(out, "not the planned ones") {
			t.Fatalf("rename: %v\n%s", isErr, out)
		}
		if read(t, dir, p) != before {
			t.Error("Counter.java was not restored")
		}
	})

	t.Run("delete refuses while anything uses it and removes it when nothing does", func(t *testing.T) {
		dir, c := start(t)
		out, isErr := c.tool("delete", map[string]any{"address": "Square.area", "dir": dir})
		if !isErr || !strings.Contains(out, "overrides") {
			t.Errorf("delete an override: %v\n%s", isErr, out)
		}
		out, isErr = c.tool("delete", map[string]any{"address": "Area.of", "dir": dir})
		if !isErr || !strings.Contains(out, "Gallery.java:") {
			t.Errorf("delete a used method: %v\n%s", isErr, out)
		}
		out, isErr = c.tool("delete", map[string]any{"address": "Square.grow", "dir": dir})
		if isErr || !strings.Contains(out, "Deleted Square.grow") {
			t.Fatalf("delete an unused method: %v\n%s", isErr, out)
		}
		if s := read(t, dir, square); strings.Contains(s, "grow") || strings.Contains(s, "resized++") {
			t.Errorf("Square.java:\n%s", s)
		}
		out, isErr = c.tool("delete", map[string]any{"address": "GalleryTest.main", "dir": dir})
		if !isErr || !strings.Contains(out, "a runtime or tool calls") {
			t.Errorf("delete main: %v\n%s", isErr, out)
		}
	})

	t.Run("delete takes a type's file when the type is all it declares", func(t *testing.T) {
		dir, c := start(t)
		p := "impl/src/main/java/shapes/impl/Unused.java"
		write(t, filepath.Join(dir, p), "package shapes.impl;\n\n/** Nothing uses this. */\nfinal class Unused {\n    int x;\n}\n")
		out, isErr := c.tool("delete", map[string]any{"address": "Unused", "dir": dir})
		if isErr || !strings.Contains(out, p+" removed") {
			t.Fatalf("delete: %v\n%s", isErr, out)
		}
		if _, err := os.Stat(filepath.Join(dir, p)); err == nil {
			t.Error("Unused.java is still there")
		}
	})
}

// A workspace built through a link and refactored by its own path is one workspace: the facts the
// build recorded answer the rename (ticket JK-JM8HX: macOS's temporary directory is under the /var
// link, and jkd kept a graph per spelling, so the rename found no exact facts there).
func TestJavaRefactorThroughALink(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	link := filepath.Join(t.TempDir(), "ws")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	// The client in the link names it so (its shell's PWD), as a terminal cd'd through it does.
	r := e.run(link, []string{"PWD=" + link}, filepath.Join(bin, exe("jk")), "build")
	if r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
	}
	if r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	out, isErr := c.tool("rename", map[string]any{"address": "Shape.area", "to": "surface", "dir": dir, "check": false})
	if isErr || !strings.Contains(out, "Renamed Shape.area to surface") {
		t.Fatalf("rename: %v\n%s", isErr, out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "impl", "src", "main", "java", "shapes", "impl", "Gallery.java"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "area()") {
		t.Errorf("Gallery.java still calls area():\n%s", b)
	}
}

// The rename tool on Go modules in one home, each subtest a fresh copy of the tiny fixture and an
// MCP session of its own.
func TestGoRefactor(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	t.Run("across packages and through an interface", func(t *testing.T) { goRename(t, e.sub(t)) })
	t.Run("safe-edit tokens chain", func(t *testing.T) { goRefactorSHAChain(t, e.sub(t)) })
	t.Run("a file moved within its package and to another", func(t *testing.T) { goMoveFile(t, e.sub(t)) })
	t.Run("a type moved to another package", func(t *testing.T) { goMoveType(t, e.sub(t)) })
	t.Run("uses that write no name, and a module below", func(t *testing.T) { goUnnamedUses(t, e.sub(t)) })
	t.Run("moves in modules of their own", func(t *testing.T) { goNestedMoves(t, e.sub(t)) })
	t.Run("a project that does not build elsewhere", func(t *testing.T) { goBrokenElsewhere(t, e.sub(t)) })
	t.Run("a module whose path ends in a version", func(t *testing.T) { goVersionedNames(t, e.sub(t)) })
	t.Run("a module replaced by one of another path", func(t *testing.T) { goReplacedPath(t, e.sub(t)) })
	t.Run("an embedded method, an import left unused, a symbol id", func(t *testing.T) { goEmbedded(t, e.sub(t)) })
}

// goUnnamedUses: what uses a Go declaration without writing its name is in the answers of usages
// and refuses a delete, a type is renamed with the fields that embed it, and a module of its own
// below the member's, in no go.work, is not called proven by a build that does not read it.
func goUnnamedUses(t *testing.T, e *env) {
	dir := t.TempDir()
	for p, text := range map[string]string{
		"go.mod":     "module example.com/root\n\ngo 1.24\n",
		"root.go":    "package root\n\nimport \"sync\"\n\n// Base is embedded.\ntype Base struct{ ID int }\n\ntype Emb struct {\n\tBase\n\tsync.Mutex\n}\n\nfunc New() *Emb { return &Emb{Base: Base{1}} }\n\nfunc Use(e *Emb) int { e.Lock(); return e.ID }\n\nconst (\n\tA = iota\n\tB\n)\n\nfunc Only() int { return B }\n",
		"sub/go.mod": "module example.com/root/sub\n\ngo 1.24\n\nreplace example.com/root => ../\n\nrequire example.com/root v0.0.0\n",
		"sub/sub.go": "package sub\n\nimport \"example.com/root\"\n\nfunc Call() int { return root.New().Base.ID + root.Only() }\n",
		"far/go.mod": "module example.com/far\n\ngo 1.24\n\nrequire example.com/none v1.2.3\n",
		"far/far.go": "package far\n\nimport \"example.com/none\"\n\nfunc F() { none.Only() }\n",
	} {
		p = filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, p, text)
	}
	ask := func(ok bool, want []string, args ...string) {
		t.Helper()
		r := e.jk(dir, append([]string{"code"}, args...)...)
		for _, w := range want {
			if !strings.Contains(r.stdout+r.stderr, w) {
				t.Errorf("%v: want %q: %s", args, w, r)
			}
		}
		if (r.code == 0) != ok {
			t.Errorf("%v exited %d: %s", args, r.code, r)
		}
	}
	ask(true, []string{"root.go:15 (a member reached through it)"}, "usages", "Emb.Mutex")
	ask(true, []string{"(a value counted from its place)"}, "usages", "root.A")
	ask(false, []string{"Nothing was deleted", "the value of B would change"}, "delete", "root.A")
	ask(true, []string{"With it: Emb.Base -> Core", "the build does not cover sub (a project of its own)"}, "rename", "Base", "Core")
	ask(true, []string{"Renamed root.Only to Solo", "Not proven in far"}, "rename", "root.Only", "Solo")
	if b := read(t, filepath.Join(dir, "sub", "sub.go")); !strings.Contains(b, "root.New().Core.ID + root.Solo()") {
		t.Errorf("sub/sub.go:\n%s", b)
	}
}

// goTree is the files under a new directory, a verb of jk code run there, and the go command's
// vet of one of its modules.
func goTree(t *testing.T, e *env, files map[string]string) (dir string, ask func(ok bool, want []string, args ...string) string, vet func(module string)) {
	dir = t.TempDir()
	for p, text := range files {
		p = filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, p, text)
	}
	ask = func(ok bool, want []string, args ...string) string {
		t.Helper()
		r := e.jk(dir, append([]string{"code"}, args...)...)
		for _, w := range want {
			if !strings.Contains(r.stdout+r.stderr, w) {
				t.Errorf("%v: want %q: %s", args, w, r)
			}
		}
		if (r.code == 0) != ok {
			t.Errorf("%v exited %d: %s", args, r.code, r)
		}
		return r.stdout
	}
	vet = func(module string) {
		t.Helper()
		c := proc.Command("go", "vet", "./...")
		c.Dir = filepath.Join(dir, filepath.FromSlash(module))
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("go vet in %s: %v\n%s", module, err, out)
		}
	}
	return dir, ask, vet
}

// goBrokenElsewhere: a project that did not build before is refactored by whether the edits add an
// error, and the answer says it did not build; what a package that does not type-check does with the
// name is not known, so nothing is edited there or where such a package writes it.
func goBrokenElsewhere(t *testing.T, e *env) {
	files := map[string]string{
		"go.mod":     "module example.com/brk\n\ngo 1.24\n",
		"lib/lib.go": "package lib\n\nfunc Foo(a int) int { return a }\n\nfunc Unused() {}\n\ntype Box struct{ N int }\n\nfunc Other() {}\n",
		"app/app.go": "package app\n\nimport \"example.com/brk/lib\"\n\nfunc App() int { return lib.Foo(1) }\n",
		"bad/bad.go": "package bad\n\nfunc Bad() int { return undefinedName }\n",
	}
	broken := "the project did not build before "
	dir, ask, _ := goTree(t, e, files)
	first := "either (1 error, the first bad/bad.go:3: undefined: undefinedName)"
	ask(true, []string{"Renamed lib.Foo to Fob: 2 edits in 2 files", broken + "the edits " + first, "Nothing is left"}, "rename", "lib.Foo", "Fob")
	ask(true, []string{"Changed the parameters of lib.Fob", broken}, "signature", "lib.Fob", "a int", "b int <- 0")
	ask(true, []string{"Deleted lib.Unused", broken + "the delete " + first}, "delete", "lib.Unused")
	ask(true, []string{"Moved lib.Box to box.Box", broken + "the move " + first, "Not read, as it does not compile: bad"}, "rename", "lib.Box", "box.Box")
	ask(true, []string{"Moved lib/lib.go to lib/x.go", broken}, "rename", "file:lib/lib.go", "lib/x.go")
	if b := read(t, filepath.Join(dir, "app", "app.go")); !strings.Contains(b, "lib.Fob(1, 0)") {
		t.Errorf("app/app.go:\n%s", b)
	}
	// An error the edits add undoes them, whatever failed before.
	had := read(t, filepath.Join(dir, "lib", "x.go"))
	ask(false, []string{"Nothing was kept", "it did not have before", "redeclared", "every file was restored"}, "rename", "lib.Fob", "Other")
	ask(false, []string{"bad/bad.go does not type-check"}, "rename", "bad.Bad", "Good")
	// The package that does not type-check uses the name.
	write(t, filepath.Join(dir, "bad", "bad.go"), "package bad\n\nimport \"example.com/brk/lib\"\n\nvar b = undefinedName.Fob + lib.Fob(1, 2)\n")
	ask(false, []string{"bad/bad.go", "type-check"}, "rename", "lib.Fob", "Foo")
	ask(false, []string{"example.com/brk/bad does not compile here"}, "rename", "file:lib/x.go", "far/x.go")
	if b := read(t, filepath.Join(dir, "lib", "x.go")); b != had {
		t.Errorf("lib/x.go was not restored:\n%s", b)
	}

	// The tests alone do not compile: the build passes, and what they write is named.
	files["bad/bad.go"] = "package bad\n"
	files["lib/lib_test.go"] = "package lib\n\nimport \"testing\"\n\nfunc TestFoo(t *testing.T) { gone.Foo(Foo(1)) }\n"
	_, ask, _ = goTree(t, e, files)
	ask(true, []string{"Renamed lib.Foo to Fob", "Not proven at lib/lib_test.go:5", "Left to check by hand: lib/lib_test.go"}, "rename", "lib.Foo", "Fob")
	ask(true, []string{"Deleted lib.Unused"}, "delete", "lib.Unused")
}

// goVersionedNames: in a module whose path ends in a version every verb takes a declaration by the name
// of its package, as the code that uses it writes it.
func goVersionedNames(t *testing.T, e *env) {
	for _, module := range []string{"example.com/lib/v2", "gopkg.in/lib.v3"} {
		dir, ask, vet := goTree(t, e, map[string]string{
			"go.mod":          "module " + module + "\n\ngo 1.24\n",
			"lib.go":          "package lib\n\n// Foo is one.\nfunc Foo(a int) int { return a }\n\nfunc Unused() {}\n\ntype Box struct{ N int }\n\nfunc (Box) Get() int { return 1 }\n\ntype Crate struct{}\n",
			"sub/sub.go":      "package sub\n\nfunc F() {}\n",
			"cmd/app/main.go": "package main\n\nimport \"" + module + "\"\n\nvar _ = lib.Crate{}\n\nfunc main() { println(lib.Foo(1), lib.Box{}.Get()) }\n",
		})
		ask(true, []string{"1 site in 1 file", "cmd/app/main.go:7"}, "usages", "lib.Foo")
		ask(true, []string{"1 site in 1 file"}, "usages", "lib.Box.Get")
		ask(true, []string{"1 dependent in 1 file"}, "impact", "lib.Foo")
		ask(true, []string{"Changed the parameters of lib.Foo"}, "signature", "lib.Foo", "a int", "b int <- 0")
		ask(true, []string{"Renamed lib.Foo to Fob"}, "rename", "lib.Foo", "Fob")
		ask(true, []string{"Renamed lib.Box.Get to Take"}, "rename", "lib.Box.Get", "Take")
		ask(true, []string{"Deleted lib.Unused"}, "delete", "lib.Unused")
		ask(false, []string{"a type moves to another package by rename to its qualified name"}, "move", "lib.Crate", "sub.Crate")
		ask(true, []string{"Moved lib.Crate to sub.Crate"}, "rename", "lib.Crate", "sub.Crate")
		if b := read(t, filepath.Join(dir, "cmd", "app", "main.go")); !strings.Contains(b, "lib.Fob(1, 0), lib.Box{}.Take()") || !strings.Contains(b, "sub.Crate{}") {
			t.Errorf("%s: cmd/app/main.go:\n%s", module, b)
		}
		vet("")
	}
}

// goNestedMoves: a file and a type moved to another package take the uses in modules of their
// own with them, those the member's build does not cover too, and a move one of them could not
// follow is refused.
func goNestedMoves(t *testing.T, e *env) {
	dir, ask, vet := goTree(t, e, map[string]string{
		"go.mod":        "module example.com/root\n\ngo 1.24\n",
		"a/a.go":        "package a\n\n// F is one.\nfunc F() int { return 1 }\n",
		"b/b.go":        "package b\n\n// T is moved.\ntype T struct{ N int }\n\n// Rest stays.\nconst Rest = 1\n",
		"ext/go.mod":    "module example.com/root/ext\n\ngo 1.24\n\nreplace example.com/root => ../\n\nrequire example.com/root v0.0.0\n",
		"ext/ext.go":    "package ext\n\nimport (\n\t\"example.com/root/a\"\n\t\"example.com/root/b\"\n)\n\nfunc Call() b.T { return b.T{N: a.F() + b.Rest} }\n",
		"other/go.mod":  "module example.com/other\n\ngo 1.24\n\nreplace example.com/root => ../\n\nrequire example.com/root v0.0.0\n",
		"other/main.go": "package other\n\nimport \"example.com/root/a\"\n\nvar V = a.F()\n",
	})
	ask(true, []string{"Moved a/a.go to c/a.go", "ext/ext.go", "other/main.go", "the build does not cover"}, "rename", "file:a/a.go", "c/a.go")
	vet("ext")
	vet("other")
	ask(true, []string{"Moved b.T to", "ext/ext.go"}, "rename", "b.T", "example.com/root/d.T")
	vet(".")
	vet("ext")
	ask(false, []string{"would be internal to", "other/main.go"}, "rename", "file:c/a.go", "internal/a/a.go")
	vet("other")
	if b := read(t, filepath.Join(dir, "ext", "ext.go")); !strings.Contains(b, "func Call() d.T { return d.T{N: c.F() + b.Rest} }") {
		t.Errorf("ext/ext.go:\n%s", b)
	}
}

// goReplacedPath: a module replaced by a directory whose own go.mod declares another path is one
// set of symbols: what its importers use under the one path is what its source declares.
func goReplacedPath(t *testing.T, e *env) {
	dir, ask, vet := goTree(t, e, map[string]string{
		"go.mod":      "module example.com/root\n\ngo 1.24\n",
		"root.go":     "package root\n",
		"lib/go.mod":  "module ex.com/lib/v2\n\ngo 1.24\n",
		"lib/lib.go":  "package lib\n\n// Parse is s.\nfunc Parse(s string) string { return s }\n\n// Idle is used by none.\nfunc Idle() {}\n",
		"use/go.mod":  "module example.com/use\n\ngo 1.24\n\nreplace ex.com/lib => ../lib\n\nrequire ex.com/lib v0.0.0\n",
		"use/main.go": "package main\n\nimport \"ex.com/lib\"\n\nfunc main() { println(lib.Parse(\"x\")) }\n",
		"two/go.mod":  "module example.com/two\n\ngo 1.24\n\nreplace ex.com/lib/v2 => ../lib\n\nrequire ex.com/lib/v2 v2.0.0\n",
		"two/main.go": "package main\n\nimport \"ex.com/lib/v2\"\n\nfunc main() { println(lib.Parse(\"y\")) }\n",
	})
	for _, address := range []string{"ex.com/lib.Parse", "ex.com/lib/v2.Parse"} {
		ask(true, []string{"lib/lib.go:4", "use/main.go", "two/main.go"}, "usages", address)
		ask(false, []string{"Nothing was deleted", "use/main.go:5", "two/main.go:5"}, "delete", address)
	}
	ask(true, []string{"Renamed ex.com/lib.Parse to Read", "use/main.go", "two/main.go"}, "rename", "ex.com/lib.Parse", "Read")
	ask(true, []string{"use/main.go", "two/main.go"}, "signature", "ex.com/lib/v2.Read", "s", "n int <- 1")
	ask(true, []string{"lib/more/lib.go", "use/main.go", "two/main.go"}, "rename", "file:lib/lib.go", "lib/more/lib.go")
	for _, m := range []string{"lib", "use", "two"} {
		vet(m)
	}
	for p, w := range map[string]string{"use/main.go": "\"ex.com/lib/more\"", "two/main.go": "\"ex.com/lib/v2/more\""} {
		if b := read(t, filepath.Join(dir, filepath.FromSlash(p))); !strings.Contains(b, w) || !strings.Contains(b, "more.Read(") {
			t.Errorf("%s:\n%s", p, b)
		}
	}
}

// goEmbedded: a method a type gains by embedding another is no use of it there: a signature
// leaves nothing to edit by hand, and a delete takes it. A delete drops the import only the deleted
// function used, and every refactoring takes the id a find lists.
func goEmbedded(t *testing.T, e *env) {
	dir, ask, vet := goTree(t, e, map[string]string{
		"go.mod":     "module example.com/box\n\ngo 1.24\n",
		"lib/lib.go": "package lib\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\ntype Box[T any] struct{ v T }\n\nfunc (b *Box[T]) Put(v T) { b.v = v }\n\nfunc (b *Box[T]) Idle() {}\n\ntype IntBox struct{ Box[int] }\n\n// Say says.\nfunc Say() { fmt.Println(os.Args) }\n\nfunc Env() string { return os.Getenv(\"X\") }\n",
		"main.go":    "package main\n\nimport \"example.com/box/lib\"\n\nfunc main() { b := &lib.IntBox{}; b.Put(3); println(lib.Env()) }\n",
	})
	const id = "go gomod example.com/box . `example.com/box/lib`/"
	if out := ask(true, []string{"Nothing is left"}, "signature", id+"Box#Put().", "v", "n int <- 1"); strings.Contains(out, "Not done") {
		t.Errorf("an edit by hand where none is needed: %s", out)
	}
	ask(true, []string{"Deleted"}, "delete", id+"Box#Idle().")
	ask(true, []string{"Deleted lib.Say", "the import of fmt"}, "delete", "lib.Say")
	ask(true, []string{"Renamed"}, "rename", id+"Box#Put().", "Set")
	ask(true, []string{"Moved"}, "rename", id+"Box#", "example.com/box/crate.Box")
	vet(".")
	if b := read(t, filepath.Join(dir, "main.go")); !strings.Contains(b, "b.Set(3, 1)") {
		t.Errorf("main.go:\n%s", b)
	}
}

// goMoveFile: the rename of a file: address on a Go module: within its directory it just moves,
// proven by a build; to another directory its declarations move to that package, with every use
// requalified and the imports each file needs, proven by a build; a name that makes it a test,
// or a file the pack will not move (a //go:generate line), is refused in words that say what to
// do, and nothing moves.
func goMoveFile(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "calc", "twice.go"), "package calc\n\n// Twice is n + n.\nfunc Twice(n int) int { return Add(n, n) }\n")
	write(t, filepath.Join(dir, "cmd", "tiny", "main.go"), "// Command tiny prints a sum.\npackage main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/tiny/calc\"\n)\n\nfunc main() { fmt.Println(calc.Add(1, 2), calc.Twice(2)) }\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "code", "rename", "file:calc/calc.go", "arith.go")
	if r.code != 0 || !strings.Contains(r.stdout, "Moved calc/calc.go to calc/arith.go") || !strings.Contains(r.stdout, "Checked by JumpKick: build #") {
		t.Fatalf("move within the package: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "calc", "arith.go")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "calc", "calc.go")); err == nil {
		t.Fatal("calc/calc.go is still there")
	}
	for _, c := range []struct{ from, to, want string }{
		{"calc/arith.go", "arith_test.go", `"_test.go" would mark a test file`},
	} {
		r := e.jk(dir, "code", "rename", "file:"+c.from, c.to)
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, c.want) {
			t.Errorf("move to %s: want a refusal with %q: %s", c.to, c.want, r)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "calc", "arith.go")); err != nil {
		t.Fatalf("a refused move moved the file: %v", err)
	}
	r = e.jk(dir, "code", "rename", "file:calc/twice.go", "calc/more/twice.go")
	if r.code != 0 || !strings.Contains(r.stdout, "Moved calc/twice.go to calc/more/twice.go") || !strings.Contains(r.stdout, "cmd/tiny/main.go") || !strings.Contains(r.stdout, "Checked by JumpKick: build #") {
		t.Fatalf("move to another package: %s", r)
	}
	// The answer says what the moved file's edited lines now read and what stayed behind: the
	// agents ran head and ls for these after every move.
	if !strings.Contains(r.stdout, "calc/more/twice.go:1  package more") || !strings.Contains(r.stdout, "\ncalc/ still holds arith.go, calc_test.go.\n") {
		t.Errorf("the move does not say what the file now reads and what stayed: %s", r)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "calc", "more", "twice.go")); err != nil || !strings.Contains(string(b), "package more") || !strings.Contains(string(b), "return calc.Add(n, n)") {
		t.Fatalf("calc/more/twice.go: %v\n%s", err, b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "cmd", "tiny", "main.go")); !strings.Contains(string(b), "more.Twice(2)") || !strings.Contains(string(b), `"example.com/tiny/calc/more"`) {
		t.Fatalf("main.go after the move:\n%s", b)
	}
	// A package named by its import path: the file keeps its name in that package's directory,
	// and its importers name the package by its path (it once made example.com/tiny/stock.go and
	// imported "example.com/tiny/example.com/tiny"). A path outside the module, or one that
	// would make a directory named for a host, is refused and nothing moves.
	for _, c := range []struct{ to, want string }{
		{"other.com/stock", "other.com/stock is no package of this member, whose packages start example.com/tiny/"},
		{"example.com/tiny/stock.go", "would make a directory example.com, which reads as a host or a module's path"},
		{"stock", "stock is no directory and does not end in .go; give a path ending in .go (stock/twice.go), a directory ending in / (stock/) or a package's name."},
	} {
		r := e.jk(dir, "code", "rename", "file:calc/more/twice.go", c.to)
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, c.want) {
			t.Errorf("move to %s: want a refusal with %q: %s", c.to, c.want, r)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "calc", "more", "twice.go")); err != nil {
		t.Fatalf("a refused move moved the file: %v", err)
	}
	// Asked to check, the proof runs the pack's default check steps after its build (vet), and
	// says so: agents ran go vet after every move whose answer said it had not run. A finding in
	// the moved file is said with its place (it is in a file the change edited), and fails
	// nothing.
	twice := read(t, filepath.Join(dir, "calc", "more", "twice.go"))
	twice = strings.Replace(twice, "import \"example.com/tiny/calc\"", "import (\n\t\"fmt\"\n\n\t\"example.com/tiny/calc\"\n)", 1) + "\nfunc show() { fmt.Printf(\"%d\\n\", \"x\") }\n"
	writeFile(t, filepath.Join(dir, "calc", "more", "twice.go"), twice)
	r = e.jk(dir, "code", "rename", "file:calc/more/twice.go", "example.com/tiny/stock", "--check")
	if r.code != 0 || !strings.Contains(r.stdout, "Moved calc/more/twice.go into package example.com/tiny/stock: stock/twice.go") ||
		!regexp.MustCompile(`Checked by JumpKick: build #\d+ of the workspace root passed, vet included \(build #\d+: 1 finding in a file this change edited, stock/twice.go:\d+ `).MatchString(r.stdout) || strings.Contains(r.stdout, "check steps not run") {
		t.Fatalf("move to an import path: %s", r)
	}
	// The finding out again: a build runs the tests, whose vet fails on it.
	stock := read(t, filepath.Join(dir, "stock", "twice.go"))
	writeFile(t, filepath.Join(dir, "stock", "twice.go"), strings.Replace(stock, "\nfunc show() { fmt.Printf(\"%d\\n\", \"x\") }\n", "\nfunc show() { fmt.Println(\"x\") }\n", 1))
	if b, err := os.ReadFile(filepath.Join(dir, "stock", "twice.go")); err != nil || !strings.Contains(string(b), "package stock") {
		t.Fatalf("stock/twice.go: %v\n%s", err, b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "cmd", "tiny", "main.go")); !strings.Contains(string(b), "stock.Twice(2)") || !strings.Contains(string(b), `"example.com/tiny/stock"`) || strings.Contains(string(b), "example.com/tiny/example.com") {
		t.Fatalf("main.go after the move to an import path:\n%s", b)
	}
	for _, p := range []string{"example.com", "calc/more/twice.go"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p))); err == nil {
			t.Errorf("%s is there after the move", p)
		}
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after the move to an import path: %s", r)
	}
	write(t, filepath.Join(dir, "calc", "gen.go"), "package calc\n\n//go:generate echo hi\n\n// G is generated.\nconst G = 1\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r = e.jk(dir, "code", "rename", "file:calc/gen.go", "gen/gen.go")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "//go:generate line (line 3)") || !strings.Contains(r.stdout+r.stderr, "Try: move that line") {
		t.Fatalf("a file with go:generate: want a refusal: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "calc", "gen.go")); err != nil {
		t.Fatalf("a refused move moved the file: %v", err)
	}
}

// goMoveType: a type renamed to another package's qualified name moves there with its methods and
// constructor: a new package, the file moved whole when nothing else is in it, every use
// requalified, proven by a build; a move that renames too is refused, and nothing moves.
func goMoveType(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "calc", "sq.go"), "package calc\n\n// Sq is a square.\ntype Sq struct{ side int }\n\n// NewSq is a square of side s.\nfunc NewSq(s int) *Sq { return &Sq{side: s} }\n\n// Area is the square's.\nfunc (q *Sq) Area() int { return Mul(q.side, q.side) }\n")
	write(t, filepath.Join(dir, "cmd", "tiny", "main.go"), "// Command tiny prints a sum.\npackage main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/tiny/calc\"\n)\n\nfunc main() { fmt.Println(calc.Add(1, 2), calc.NewSq(2).Area()) }\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "code", "rename", "calc.Sq", "geo.Square")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "a move keeps the type's name (Sq)") {
		t.Fatalf("a move that renames: want a refusal: %s", r)
	}
	r = e.jk(dir, "code", "rename", "calc.Sq", "other.com/geo.Sq")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "other.com/geo is an import path outside module example.com/tiny") {
		t.Fatalf("a type to an import path outside the module: want a refusal: %s", r)
	}
	r = e.jk(dir, "code", "rename", "calc.Sq", "example.com/tiny/geo.Sq")
	for _, w := range []string{"Moved calc.Sq to example.com/tiny/geo.Sq", "New package geo in geo.", "With it: its method Area.", "With it: its constructor NewSq", "geo/sq.go", "cmd/tiny/main.go", "Checked by JumpKick: build #"} {
		if r.code != 0 || !strings.Contains(r.stdout, w) {
			t.Fatalf("type move: want %q: %s", w, r)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "calc", "sq.go")); err == nil {
		t.Fatal("calc/sq.go is still there")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "geo", "sq.go")); err != nil || !strings.Contains(string(b), "package geo") || !strings.Contains(string(b), "calc.Mul(q.side, q.side)") {
		t.Fatalf("geo/sq.go: %v\n%s", err, b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "cmd", "tiny", "main.go")); !strings.Contains(string(b), "geo.NewSq(2).Area()") || !strings.Contains(string(b), `"example.com/tiny/geo"`) {
		t.Fatalf("main.go after the move:\n%s", b)
	}
}

// goRename: the rename tool on a Go module: a function used across packages, and an interface
// method with its implementation and the call through it, from the Go pack's exact facts.
func goRename(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "calc", "shape.go"), "package calc\n\n// Shape has an area.\ntype Shape interface{ Area() int }\n\n// Sq is a square.\ntype Sq struct{ S int }\n\n// Area is the square's.\nfunc (q Sq) Area() int { return q.S * q.S }\n\n// Total is s's area.\nfunc Total(s Shape) int { return s.Area() }\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	out, isErr := c.tool("rename", map[string]any{"address": "calc.Add", "to": "Plus", "dir": dir, "check": true})
	if isErr || !strings.Contains(out, "Checked by JumpKick") {
		t.Fatalf("rename Add: %v\n%s", isErr, out)
	}
	if s := read("cmd/tiny/main.go"); !strings.Contains(s, "calc.Plus(1, 2)") {
		t.Errorf("main.go:\n%s", s)
	}
	if s := read("calc/calc.go"); !strings.Contains(s, "func Plus(a, b int)") {
		t.Errorf("calc.go:\n%s", s)
	}
	// Not asked to check, with nothing matched by name only: the compile is the proof, no test runs,
	// and the answer says so with the call that runs them.
	n := len(e.runRecords(t, dir))
	out, isErr = c.tool("rename", map[string]any{"address": "Shape.Area", "to": "Size", "dir": dir})
	if isErr || !strings.Contains(out, "Tests not run: a rename needs only the proof above; build() runs them.") {
		t.Fatalf("rename Shape.Area: %s", out)
	}
	for _, rec := range e.runRecords(t, dir)[n:] {
		if rec.Verb == "test" {
			t.Errorf("a rename not asked to check ran the tests: %+v", rec)
		}
	}
	if s := read("calc/shape.go"); strings.Contains(s, "Area()") || !strings.Contains(s, "func (q Sq) Size() int") || !strings.Contains(s, "s.Size()") {
		t.Errorf("shape.go:\n%s", s)
	}
	out, isErr = c.tool("rename", map[string]any{"address": "calc.Mul", "to": "func", "dir": dir})
	if !isErr || !strings.Contains(out, "reserved word") {
		t.Errorf("rename to a keyword: %v\n%s", isErr, out)
	}
}

// goRefactorSHAChain: safe-edit tokens on a real rename: read ends with the file's sha; a rename given a sha the
// file no longer has refuses and edits nothing; one given the current sha renames and ends with
// new_sha of the files the session holds a sha of, which the next rename takes as its base with
// no read between.
func goRefactorSHAChain(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	shaOf := regexp.MustCompile(`calc/calc\.go@([0-9a-f]{12})`)
	out, isErr := c.tool("skill", map[string]any{"tool": "read", "args": map[string]any{"address": "calc.Add", "dir": dir}})
	m := shaOf.FindStringSubmatch(out)
	if isErr || m == nil || !strings.Contains(out, "\nsha calc/calc.go@") {
		t.Fatalf("read: %q", out)
	}
	calc := filepath.Join(dir, "calc", "calc.go")
	before, err := os.ReadFile(calc)
	if err != nil {
		t.Fatal(err)
	}
	write(t, calc, string(before)+"\n// touched\n")
	out, isErr = c.tool("rename", map[string]any{"goal": "rename Add", "address": "calc.Add", "to": "Plus", "base_sha": "calc/calc.go@" + m[1]})
	if after, _ := os.ReadFile(calc); !isErr || !strings.HasPrefix(out, "base_sha mismatch: calc/calc.go is now @") || strings.Contains(string(after), "Plus") {
		t.Fatalf("stale base_sha: %v %q", isErr, out)
	}
	write(t, calc, string(before))
	t0 := time.Now()
	out, isErr = c.tool("rename", map[string]any{"goal": "rename Add", "address": "calc.Add", "to": "Plus", "base_sha": "calc/calc.go@" + m[1]})
	t.Logf("rename with base_sha in %v: %q", time.Since(t0).Round(time.Millisecond), out)
	m = shaOf.FindStringSubmatch(out)
	// new_sha names the file the session read, whose sha it holds, and not main.go, edited too
	// but never read: no sha of it to pass back.
	if isErr || m == nil || !strings.Contains(out, "\nnew_sha calc/calc.go@") || strings.Contains(out, "cmd/tiny/main.go@") {
		t.Fatalf("rename: %v %q", isErr, out)
	}
	out, isErr = c.tool("rename", map[string]any{"goal": "rename Plus", "address": "calc.Plus", "to": "Sum", "base_sha": "calc/calc.go@" + m[1]})
	if b, _ := os.ReadFile(calc); isErr || !strings.Contains(string(b), "func Sum(a, b int)") {
		t.Fatalf("chained rename: %v %q", isErr, out)
	}
}
