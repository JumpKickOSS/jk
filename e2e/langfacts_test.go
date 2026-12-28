package e2e

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// keepTree copies a fixture's tree as the test left it, and the logs of its jk home, to
// $JK_E2E_KEEP/<name> (debugging).
func keepTree(t *testing.T, e *env, dir, name string) {
	t.Helper()
	k := os.Getenv("JK_E2E_KEEP")
	if k == "" {
		return
	}
	dst := filepath.Join(k, name)
	os.RemoveAll(dst)
	if out, err := exec.Command("cp", "-a", dir, dst).CombinedOutput(); err != nil {
		t.Logf("keeping %s: %v %s", dir, err, out)
	}
	filepath.WalkDir(e.home, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".log") {
			if b, err := os.ReadFile(p); err == nil {
				os.WriteFile(filepath.Join(dst, strings.ReplaceAll(strings.TrimPrefix(p, e.home+"/"), "/", "_")), b, 0o644)
			}
		}
		return nil
	})
}

// Kotlin's exact facts come from the compile the build runs, as Java's do, and bind across the
// language boundary in both directions: a Java method only Kotlin calls, a Kotlin method only
// Java calls, a Java interface a Kotlin class implements, a Kotlin property Java reads. Each
// answer is complete (no Kotlin file is unread once built), and a rename across the boundary is
// proven by the rebuild.
func TestJavaGraphKotlinExact(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langfacts")
	defer keepTree(t, e, dir, "langfacts")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	usages := func(addr string, want ...string) string {
		t.Helper()
		r := e.jk(dir, "code", "usages", addr, "-v")
		out := r.stdout + r.stderr
		t.Logf("jk code usages %s (exit %d):\n%s", addr, r.code, out)
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("usages of %s do not name %q", addr, w)
			}
		}
		if !strings.Contains(out, "Complete:") {
			t.Errorf("usages of %s are not complete", addr)
		}
		return out
	}
	usages("JavaUtil.round2", "Shapes.kt:5")                          // Kotlin calls Java
	usages("Registry.register", "Report.java:11", "ShapesTest.kt:10") // Java and Kotlin call Kotlin
	usages("Shape.area", "Shapes.kt:18")                              // Kotlin calls a Java interface's method
	usages("Circle.area", "through Shape.area", "Shapes.kt:18")       // and overrides it
	usages("Circle", "Report.java:11", "ShapesTest.kt:10")
	usages("Registry.getCount", "Report.java:12")

	// A safe delete of a Java method only Kotlin calls must not go through.
	r := e.jk(dir, "code", "delete", "JavaUtil.round2")
	t.Logf("jk code delete JavaUtil.round2 (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	if j := readFile(t, filepath.Join(dir, "src/main/java/com/example/JavaUtil.java")); r.code == 0 || !strings.Contains(j, "round2(") {
		t.Errorf("a safe delete of a method Kotlin calls went through (exit %d)", r.code)
	}
	// A Kotlin method renamed: its declaration, the Java call and the Kotlin test's call.
	r = e.jk(dir, "code", "rename", "Registry.register", "enroll")
	t.Logf("jk code rename Registry.register enroll (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	if r.code != 0 {
		t.Errorf("the rename of a Kotlin method failed (exit %d)", r.code)
	}
	for f, want := range map[string]string{
		"src/main/kotlin/com/example/Shapes.kt":     "fun enroll(c: Circle)",
		"src/main/java/com/example/Report.java":     "reg.enroll(new Circle(r))",
		"src/test/kotlin/com/example/ShapesTest.kt": "reg.enroll(Circle(1.0))",
	} {
		if b := readFile(t, filepath.Join(dir, f)); !strings.Contains(b, want) {
			t.Errorf("after the rename %s does not hold %q:\n%s", f, want, b)
		}
	}
	// A Java method renamed: its Kotlin caller follows.
	r = e.jk(dir, "code", "rename", "JavaUtil.round2", "round4")
	t.Logf("jk code rename JavaUtil.round2 round4 (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	if b := readFile(t, filepath.Join(dir, "src/main/kotlin/com/example/Shapes.kt")); r.code != 0 || !strings.Contains(b, "JavaUtil.round4(") {
		t.Errorf("the rename of a Java method Kotlin calls (exit %d):\n%s", r.code, b)
	}
	// A Kotlin property renamed: its declaration, Kotlin's uses by name and Java's accessor calls.
	r = e.jk(dir, "code", "rename", "Registry.count", "amount")
	t.Logf("jk code rename Registry.count amount (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	for f, want := range map[string]string{
		"src/main/kotlin/com/example/Shapes.kt":     "var amount: Int = 0",
		"src/main/java/com/example/Report.java":     "reg.getAmount()",
		"src/test/kotlin/com/example/ShapesTest.kt": "reg.amount)",
	} {
		if b := readFile(t, filepath.Join(dir, f)); r.code != 0 || !strings.Contains(b, want) {
			t.Errorf("after the property rename (exit %d) %s does not hold %q:\n%s", r.code, f, want, b)
		}
	}
	if b := e.jk(dir, "build"); b.code != 0 {
		t.Errorf("the member does not build after the renames (exit %d):\n%s", b.code, tail(b.stdout+b.stderr, 20))
	}
}

// A compiler names the receiver's class in a call, whichever class or interface declares the member:
// kotlinc's and groovyc's calls through a subclass are uses of the declaration, across members, so
// that no answer about it says unused, a delete is refused and a rename follows them (JK-9AS9N).
func TestJavaGraphInheritedMembers(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langfactsinherited")
	defer keepTree(t, e, dir, "langfactsinherited")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	for _, c := range []struct {
		shape, address string
		sites, not     []string
	}{
		{"a Kotlin property's getter", "Entity.isNew", []string{"Uses.kt:4", "JavaUses.java:6"}, nil},
		{"its setter", "Entity.setId", []string{"Uses.kt:5"}, nil},
		{"the property", "Entity.id", []string{"Uses.kt:5"}, nil},
		{"a property one class up", "Named.getName", []string{"Uses.kt:12"}, nil},
		{"an override, the nearest", "Named.touch", []string{"Uses.kt:4"}, nil},
		{"what it overrides", "Entity.touch", nil, []string{"Uses.kt:4"}},
		{"a default argument", "Entity.reset", []string{"Uses.kt:6"}, nil},
		{"a generic parameter's override", "Named.keep", []string{"Uses.kt:7"}, nil},
		{"an interface's default, and through by", "Tagged.tag", []string{"Uses.kt:8", "Uses.kt:9", "JavaUses.java:5"}, nil},
		{"an interface's property", "Tagged.getLevel", []string{"Uses.kt:11"}, nil},
		{"a Java method", "Counter.bump", []string{"Uses.kt:10"}, nil},
		{"a Java field", "Counter.count", []string{"Uses.kt:11"}, nil},
		{"statically compiled Groovy, and through @Delegate", "Part.shown", []string{"Orders.groovy:8", "Orders.groovy:10", "Orders.groovy:17"}, nil},
		{"a trait's method", "Labelled.label", []string{"Orders.groovy:9"}, nil},
		{"a Groovy property", "Part.getCode", []string{"Orders.groovy:11"}, nil},
		{"a static method", "Part.total", []string{"Orders.groovy:18"}, nil},
	} {
		t.Run(c.shape, func(t *testing.T) {
			r := e.jk(dir, "code", "usages", c.address, "-v")
			out := r.stdout + r.stderr
			t.Logf("jk code usages %s (exit %d):\n%s", c.address, r.code, out)
			at := map[string]bool{}
			for _, ev := range events(t, e.jk(dir, "-O", "jsonl", "code", "usages", c.address).stdout) {
				if ev["type"] == "graph-site" {
					at[fmt.Sprintf("%s:%v", filepath.Base(fmt.Sprint(ev["file"])), ev["line"])] = true
				}
			}
			for _, s := range c.sites {
				if !at[s] {
					t.Errorf("no use at %s: %v", s, at)
				}
			}
			for _, s := range c.not {
				if at[s] {
					t.Errorf("a use at %s, which is another member's", s)
				}
			}
		})
	}
	model := filepath.Join(dir, "lib/src/main/kotlin/com/example/Model.kt")
	parts := filepath.Join(dir, "glib/src/main/groovy/com/example/Parts.groovy")
	for _, c := range [][3]string{{"Entity.isNew", model, "val isNew"}, {"Entity.reset", model, "fun reset"}, {"Tagged.tag", model, "fun tag"}, {"Part.shown", parts, "String shown()"}} {
		r := e.jk(dir, "code", "delete", c[0])
		t.Logf("jk code delete %s (exit %d):\n%s%s", c[0], r.code, r.stdout, r.stderr)
		if r.code == 0 || !strings.Contains(readFile(t, c[1]), c[2]) {
			t.Errorf("a delete of %s, used through a subclass, went through (exit %d)", c[0], r.code)
		}
	}
	// What nothing uses still goes.
	if r := e.jk(dir, "code", "delete", "Entity.unused"); r.code != 0 || strings.Contains(readFile(t, model), "unused") {
		t.Errorf("a delete of a method nothing uses (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	}
	for _, c := range [][4]string{
		{"Entity.reset", "clear", "fun clear(n: Int", "p.clear()"},
		{"Named.name", "title", "var title: String?", "return p.title"},
	} {
		r := e.jk(dir, "code", "rename", c[0], c[1])
		t.Logf("jk code rename %s %s (exit %d):\n%s%s", c[0], c[1], r.code, r.stdout, r.stderr)
		if k := readFile(t, filepath.Join(dir, "app/src/main/kotlin/com/example/Uses.kt")); r.code != 0 || !strings.Contains(readFile(t, model), c[2]) || !strings.Contains(k, c[3]) {
			t.Errorf("the rename of %s left its use through a subclass (exit %d):\n%s", c[0], r.code, k)
		}
	}
	if b := e.jk(dir, "build"); b.code != 0 {
		t.Errorf("the workspace does not build after the renames:\n%s", tail(b.stdout+b.stderr, 20))
	}
}

// Uses whose class does not say where they were written, or of what: a lambda handed to an inline
// function that keeps it, which kotlinc copies into a class of the function's file, and the
// properties dynamic Groovy reads and writes by name. Each is listed on its line, held by what it
// is written in, and an answer that rests on one nobody can place does not say complete.
func TestJavaGraphUsesWithoutAPlace(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langfactsinherited")
	defer keepTree(t, e, dir, "langfactsinherited")
	write := func(p, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, p), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const sorted, loose = "app/src/main/kotlin/com/example/Sorted.kt", "gapp/src/main/groovy/com/example/Props.groovy"
	write(sorted, `package com.example

class Sorted(val ps: List<Named>, val qs: List<Pet>) {
    fun a() = ps.sortedWith(compareBy { it.name })

    fun b() = qs.sortedWith(compareBy({ it.name }))

    fun c() = qs.map { it.name }

    fun d() = qs.sortedBy { it.name }

    fun e() = ps.sortedBy {
        it.reset()
    }

    inline fun by(crossinline f: (Named) -> Boolean) = ps.sortedBy { it.isNew && f(it) }

    fun g() = by { it.tag() == "t" }
}
`)
	write(loose, `package com.example

class Props {
    void go(q, Part p) {
        def b = new Bolt()
        b.code = 'a'
        println b.code
        p.code = 'b'
        q.code = 'c'
        println q?.code
        println([b]*.code)
        [1].each { println p.code }
        new Part(code: 'n')
        def m = [other: 1]
        m.other = 2
    }
}

class Other { String other }
`)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	usages := func(q string) (map[string]string, map[string]any) {
		t.Helper()
		r := e.jk(dir, "code", "usages", q, "-v")
		t.Logf("jk code usages %s (exit %d):\n%s%s", q, r.code, r.stdout, r.stderr)
		j := e.jk(dir, "-O", "jsonl", "code", "usages", q)
		at := map[string]string{}
		for _, ev := range events(t, j.stdout) {
			if ev["type"] == "graph-site" {
				at[fmt.Sprintf("%s:%v", filepath.Base(fmt.Sprint(ev["file"])), ev["line"])] = fmt.Sprint(ev["grade"])
			}
		}
		return at, summaryOf(t, j, "graph-usages")
	}
	for _, c := range []struct {
		address  string
		sites    map[string]string
		complete bool
	}{
		{"Named.getName", map[string]string{"Sorted.kt:4": "bound", "Sorted.kt:6": "bound", "Sorted.kt:8": "bound", "Sorted.kt:10": "bound", "Uses.kt:12": "bound"}, true},
		{"Entity.reset", map[string]string{"Sorted.kt:13": "bound", "Uses.kt:6": "bound"}, true},
		{"Entity.isNew", map[string]string{"Sorted.kt:16": "bound", "Uses.kt:4": "bound", "JavaUses.java:6": "bound"}, true},
		{"Tagged.tag", map[string]string{"Sorted.kt:18": "bound", "Uses.kt:8": "bound", "Uses.kt:9": "bound", "JavaUses.java:5": "bound"}, true},
		{"Part.setCode", map[string]string{"Props.groovy:6": "bound", "Props.groovy:8": "inferred", "Props.groovy:9": "inferred", "Props.groovy:13": "bound"}, false},
		{"Part.getCode", map[string]string{"Props.groovy:7": "bound", "Props.groovy:10": "inferred", "Props.groovy:11": "inferred", "Props.groovy:12": "inferred", "Orders.groovy:11": "bound"}, false},
		{"Other.other", nil, true}, // a map's key
	} {
		at, s := usages(c.address)
		if !maps.Equal(at, c.sites) || s["complete"] != c.complete {
			t.Errorf("usages %s: complete %v, sites\n%v\nwant %v\n%v", c.address, s["complete"], at, c.complete, c.sites)
		}
	}
	for _, c := range [][3]string{{"Part.code", "glib/src/main/groovy/com/example/Parts.groovy", "String code"}, {"Entity.reset", "lib/src/main/kotlin/com/example/Model.kt", "fun reset"}} {
		if r := e.jk(dir, "code", "delete", c[0], "--kind", "field"); r.code == 0 || !strings.Contains(readFile(t, filepath.Join(dir, c[1])), c[2]) {
			t.Errorf("a delete of %s went through (exit %d):\n%s", c[0], r.code, r.stdout)
		}
	}
	r := e.jk(dir, "code", "rename", "Named.name", "title")
	t.Logf("jk code rename (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	if k := readFile(t, filepath.Join(dir, sorted)); r.code != 0 || strings.Contains(k, "it.name") || strings.Count(k, "it.title") != 4 {
		t.Errorf("the rename left a use in a lambda:\n%s", k)
	}
	// So many declarations of the name that a use by name is listed under none: none is complete.
	many := "package com.example\n"
	for _, c := range "ABCDEF" {
		many += fmt.Sprintf("class Has%c { String code }\n", c)
	}
	write("gapp/src/main/groovy/com/example/Many.groovy", many)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	if at, s := usages("HasA.setCode"); len(at) != 0 || s["complete"] == true || !strings.Contains(fmt.Sprint(s["completeness"]), "Props.groovy:9") {
		t.Errorf("usages HasA.setCode: %v %v", at, s)
	}
}

// What kotlinc hides from the classes it writes, each shape with what its usages say: the use
// is listed, and the answer says complete only where every use was read. An inline function's or a
// constant's list may lack one, so it never does; an operator's and a delegate's are leads.
func TestJavaGraphKotlinHidden(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langfactshidden")
	defer keepTree(t, e, dir, "langfactshidden")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	for _, c := range []struct {
		shape, address, site string // site "" when no trace of the use is left
		complete             bool
		why                  string
	}{
		{"inline function", "twice", "Uses.kt:4", false, "the compiler may leave no trace of a use of"},
		{"inline reified function", "kindOf", "Uses.kt:5", false, "the compiler may leave no trace of a use of"},
		{"constant", "LIMIT", "", false, "the compiler may leave no trace of a use of"},
		{"default argument", "pad", "Uses.kt:6", true, ""},
		{"extension function", "shout", "Uses.kt:7", true, ""},
		{"value-class parameter", "pay", "Uses.kt:8", true, ""},
		{"@JvmName", "spelledInKotlin", "Uses.kt:9", false, "the compiler may leave no trace of a use of"},
		{"operator", "Grid.get", "Uses.kt:11", false, "matched by name"},
		{"delegated property", "Once.getValue", "Hidden.kt:15", false, "matched by name"},
		{"accessor from Java", "Grid.getSize", "Reader.java:5", true, ""},
		// kotlinc copies a Java constant too: its readers in Kotlin are leads found by name.
		{"Java constant, by its class", "Limits.CEILING", "Copies.kt:6", false, "inferred"},
		{"Java constant, inherited", "Limits.CEILING", "Copies.kt:10", false, "inferred"},
		{"Java constant, imported", "Limits.FLOOR", "Copies.kt:8", false, "inferred"},
		{"Java constant only Java reads", "Limits.UNREAD_BY_KOTLIN", "Reader.java:9", true, ""},
	} {
		t.Run(c.shape, func(t *testing.T) {
			r := e.jk(dir, "code", "usages", c.address, "-v")
			out := r.stdout + r.stderr
			t.Logf("jk code usages %s (exit %d):\n%s", c.address, r.code, out)
			if r.code != 0 || !strings.Contains(out, c.site) {
				t.Errorf("want a use at %s", c.site)
			}
			if got := strings.Contains(out, "\nComplete:"); got != c.complete || !strings.Contains(out, c.why) {
				t.Errorf("complete %v, want %v (because %q)", got, c.complete, c.why)
			}
		})
	}
	// A delete of one whose uses may be missing changes nothing.
	r := e.jk(dir, "code", "delete", "LIMIT")
	t.Logf("jk code delete LIMIT (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	if k := readFile(t, filepath.Join(dir, "src/main/kotlin/com/example/Hidden.kt")); r.code == 0 || !strings.Contains(k, "const val LIMIT") {
		t.Errorf("a safe delete of a constant Kotlin reads went through (exit %d)", r.code)
	}
}

// Groovy's facts: a statically compiled call is bound, and so is a dynamic one the code decides (a
// static call of the only method of its name and arity); Java calls Groovy, Groovy calls Java.
// TestJavaGraphGroovyDynamicCalls has the calls that stay dynamic.
func TestJavaGraphGroovyExact(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langfactsgroovy")
	defer keepTree(t, e, dir, "langfactsgroovy")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	r := e.jk(dir, "code", "usages", "Greeter.greet", "-v")
	out := r.stdout + r.stderr
	t.Logf("jk code usages Greeter.greet (exit %d):\n%s", r.code, out)
	if !strings.Contains(out, "Report.java:7") || !strings.Contains(out, "Complete:") {
		t.Errorf("usages of a Groovy method Java calls: want Report.java:7, complete")
	}
	r = e.jk(dir, "code", "usages", "Point.getX", "-v")
	out = r.stdout + r.stderr
	t.Logf("jk code usages Point.getX (exit %d):\n%s", r.code, out)
	if !strings.Contains(out, "Norm.groovy:8") || !strings.Contains(out, "Complete:") {
		t.Errorf("usages of a Java method statically compiled Groovy calls: want Norm.groovy:8, complete")
	}
	r = e.jk(dir, "code", "usages", "JavaUtil.shout", "-v")
	out = r.stdout + r.stderr
	t.Logf("jk code usages JavaUtil.shout (exit %d):\n%s", r.code, out)
	// Greeter's dynamic call is on a class literal (a static call) of the only method of its name
	// and arity: decided, so bound, as Norm's statically compiled one is.
	if !strings.Contains(out, "Greeter.groovy:5") || strings.Contains(out, "Greeter.groovy:5 (") || !strings.Contains(out, "Norm.groovy:12") {
		t.Errorf("usages of a Java method Groovy calls: want Greeter.groovy:5 (dynamic, decided: bound) and Norm.groovy:12 (static)")
	}
	if !strings.Contains(out, "Complete:") {
		t.Errorf("an answer resting on bound Groovy calls is not complete")
	}
	// A Groovy method renamed: its declaration and the Java call, proven by the rebuild.
	r = e.jk(dir, "code", "rename", "Greeter.greet", "welcome")
	t.Logf("jk code rename Greeter.greet welcome (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	for f, want := range map[string]string{
		"src/main/groovy/com/example/Greeter.groovy": "String welcome(String name)",
		"src/main/java/com/example/Report.java":      "new Greeter().welcome(name)",
	} {
		if b := readFile(t, filepath.Join(dir, f)); r.code != 0 || !strings.Contains(b, want) {
			t.Errorf("after the Groovy rename (exit %d) %s does not hold %q:\n%s", r.code, f, want, b)
		}
	}
}

// Dynamic Groovy in the scoreboard's shapes (JK-9MPQK, JK-3NRXM, JK-6HKDA): assertj's static
// import of a method of many overloads called on a def local assigned once from a string literal,
// and on a literal: bound from what the compiled code shows. spock-example's def field assigned
// once from new Publisher() and called as pub.send(...), in a method and in a closure: listed as
// inferred, since any other compile may write the property through its setter or by name; the
// same on a final field is bound (only its own class's initializer writes it). A call on a
// parameter is truly dynamic. The completeness line names every listed call as dynamic Groovy
// resolved at run time. A method only bound calls reach answers complete.
func TestJavaGraphGroovyDynamicCalls(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langfactsgroovydyn")
	defer keepTree(t, e, dir, "langfactsgroovydyn")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	// usages is the answer's text, its summary and its sites' grades by "file:line" (the
	// weakest when a line has several).
	usages := func(q string) (string, map[string]any, map[string]string) {
		t.Helper()
		r := e.jk(dir, "code", "usages", q, "-v")
		t.Logf("jk code usages %s (exit %d):\n%s%s", q, r.code, r.stdout, r.stderr)
		j := e.jk(dir, "-O", "jsonl", "code", "usages", q)
		grades := map[string]string{}
		for _, ev := range events(t, j.stdout) {
			if ev["type"] != "graph-site" {
				continue
			}
			k := fmt.Sprintf("%s:%v", filepath.Base(fmt.Sprint(ev["file"])), ev["line"])
			if g := fmt.Sprint(ev["grade"]); grades[k] == "" || grades[k] == "bound" {
				grades[k] = g
			}
		}
		return r.stdout + r.stderr, summaryOf(t, j, "graph-usages"), grades
	}
	out, s, grades := usages("Checks.check(String)")
	t.Logf("sites: %v", grades)
	if grades["UsesChecks.groovy:11"] != "bound" || grades["UsesChecks.groovy:12"] != "bound" {
		t.Errorf("check(actual) on a string local assigned once, and check(/literal/), are not bound: %v", grades)
	}
	if g := grades["UsesChecks.groovy:17"]; g != "ambiguous" && g != "inferred" {
		t.Errorf("check(v) on a parameter is not listed as a lead: %v", grades)
	}
	if !strings.Contains(fmt.Sprint(s["completeness"]), "1 call is dynamic Groovy (resolved at run time)") || s["complete"] == true {
		t.Errorf("the answer with a dynamic call does not name it, or says complete: %v\n%s", s, out)
	}
	_, s, grades = usages("Checks.only")
	if grades["UsesChecks.groovy:13"] != "bound" || s["complete"] != true {
		t.Errorf("usages Checks.only: want UsesChecks.groovy:13 bound and complete: %v %v", grades, s)
	}
	out, s, grades = usages("Publisher.send")
	t.Logf("sites: %v", grades)
	if grades["PubUser.groovy:8"] != "inferred" || grades["PubUser.groovy:12"] != "inferred" {
		t.Errorf("the calls on the property written once from new Publisher() are not listed inferred: %v", grades)
	}
	if grades["PubUser.groovy:20"] != "bound" {
		t.Errorf("the call on the final field written once from new Publisher() is not bound: %v", grades)
	}
	if grades["PubUser.groovy:16"] != "inferred" {
		t.Errorf("p.send on a parameter is not listed inferred: %v", grades)
	}
	if !strings.Contains(fmt.Sprint(s["completeness"]), "3 calls are dynamic Groovy (resolved at run time)") || s["complete"] == true {
		t.Errorf("the answer with dynamic calls does not name them, or says complete: %v\n%s", s, out)
	}
}

// A def property of one member's Groovy class, written once there from new Publisher(), that
// another member's code rewrites through the generated setter and by a dynamic property write
// (JK-6HKDA): the first member's compile never sees those writes, so its pub.send(...) is never
// presented as bound to Publisher.send (at run time it reaches the other member's override); it is
// listed as inferred and named in the completeness line. The final field's call stays bound.
func TestJavaGraphGroovyCrossMemberWrite(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langfactsgroovycross")
	defer keepTree(t, e, dir, "langfactsgroovycross")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	r := e.jk(dir, "code", "usages", "Publisher.send", "-v")
	out := r.stdout + r.stderr
	t.Logf("jk code usages Publisher.send (exit %d):\n%s", r.code, out)
	j := e.jk(dir, "-O", "jsonl", "code", "usages", "Publisher.send")
	grades := map[string]string{}
	for _, ev := range events(t, j.stdout) {
		if ev["type"] != "graph-site" {
			continue
		}
		k := fmt.Sprintf("%s:%v", filepath.Base(fmt.Sprint(ev["file"])), ev["line"])
		if g := fmt.Sprint(ev["grade"]); grades[k] == "" || grades[k] == "bound" {
			grades[k] = g
		}
	}
	t.Logf("sites: %v", grades)
	if g := grades["Holder.groovy:8"]; g == "bound" || g == "" {
		t.Errorf("pub.send on a property another member rewrites is %q, want listed and not bound: %v", g, grades)
	}
	if grades["Holder.groovy:12"] != "bound" {
		t.Errorf("fixed.send on a final field is not bound: %v", grades)
	}
	s := summaryOf(t, j, "graph-usages")
	if !strings.Contains(fmt.Sprint(s["completeness"]), "dynamic Groovy") || s["complete"] == true {
		t.Errorf("the answer does not name the dynamic call, or says complete: %v\n%s", s, out)
	}
}

// formatterDirs are the Maven directories of the formatters jk format resolves.
var formatterDirs = []string{"com/facebook/ktfmt", "com/google/googlejavaformat", "com/palantir/javaformat"}

// jk format offline with its formatters' jars not in the store fails saying so in words, not as
// the repository's exception.
func TestJavaFormatOfflineSaysWhy(t *testing.T) {
	e := langEnv(t, formatterDirs...)
	dir := fixture(t, "langmixed")
	// The project's own packages must be there and only the formatters' missing: a machine whose
	// stores lack them (a remote host's seed) fetches them first when the network is allowed.
	if os.Getenv("JK_E2E_NETWORK") == "1" {
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("online build first: %s", r)
		}
	}
	r := e.jk(dir, "--offline", "format", "--check")
	out := r.stdout + r.stderr
	t.Logf("jk --offline format --check (exit %d):\n%s", r.code, tail(out, 20))
	if r.code == 0 {
		t.Fatal("jk format passed offline without its formatters' jars")
	}
	if strings.Contains(out, "The project depends on") {
		t.Skip("this machine's stores lack the fixture's own packages (set JK_E2E_NETWORK=1 to fetch them first)")
	}
	if !strings.Contains(out, "jk is offline and the formatters' jars are not on this machine") || strings.Contains(out, "ArtifactNotFoundException") {
		t.Errorf("an offline format without its tools does not say why in words")
	}
}

// jk guard on a workspace whose [format] enforce formats first, offline with the formatters' jars
// not in the store: the format step fails, the guard's rules still judge the tree, and jk guard
// fails (a failed step fails the verb), where it exited 0.
func TestJavaGuardOfflineFormatFails(t *testing.T) {
	e := langEnv(t, formatterDirs...)
	dir := fixture(t, "langmixed")
	toml := filepath.Join(dir, "jk.toml")
	write(t, toml, readFile(t, toml)+"\n[format]\nenforce = true\n")
	if os.Getenv("JK_E2E_NETWORK") == "1" {
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("online build first: %s", r)
		}
	}
	if r := e.jk(dir, "--offline", "format", "--check"); r.code == 0 {
		t.Fatal("jk format passed offline without its formatters' jars")
	} else if strings.Contains(r.stdout+r.stderr, "The project depends on") {
		t.Skip("this machine's stores lack the fixture's own packages (set JK_E2E_NETWORK=1 to fetch them first)")
	}
	r := e.jk(dir, "--offline", "guard")
	out := r.stdout + r.stderr
	t.Logf("jk --offline guard (exit %d):\n%s", r.code, tail(out, 20))
	if r.code == 0 {
		t.Errorf("jk guard exited 0 after its format step failed")
	}
	if !strings.Contains(out, "jk is offline and the formatters' jars are not on this machine") {
		t.Errorf("the failed format step does not say why")
	}
}

// The fresh-facts step serves Kotlin as it serves Java: an edited Kotlin file, unread until it is
// built, is compiled by the question that touches it (no tests run), and the answer is exact
// again at the edited lines. The step's budget is 2 s; a Kotlin compile may take longer, and
// then the next question waits on the same build. The edit lands milliseconds after the build,
// before the graph has taken that build's facts: the file is still changed since its build (not
// a source no build compiles), so the step runs.
//
// The asks go on for two minutes, not a count: the step's compile took 0.6 s on the workstation,
// 3.7 s on four of its CPUs beside twenty busy processes, and outlasted ten asks (30 s) on CI's
// java job, where nothing said why. A compile slower than 10 s logs the end of jkd's log.
func TestJavaFreshFactsKotlin(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langfacts")
	var slow bool
	t.Cleanup(func() {
		if slow || t.Failed() {
			if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
				t.Logf("jkd's log, its end:\n%s", tail(string(b), 80))
			}
		}
	})
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", tail(r.stdout+r.stderr, 30))
	}
	shapes := filepath.Join(dir, "src/main/kotlin/com/example/Shapes.kt")
	write(t, shapes, strings.Replace(readFile(t, shapes), "package com.example\n", "package com.example\n\n// an edit above every line\n", 1))
	if r := e.jk(dir, "code", "usages", "JavaUtil.round2", "--no-fresh", "-v"); strings.Contains(r.stdout, "Complete:") {
		t.Errorf("--no-fresh after a Kotlin edit says complete:\n%s", r.stdout)
	}
	var out string
	compiling := false
	for i, start := 0, time.Now(); ; i++ {
		ask := time.Now()
		r := e.jk(dir, "code", "usages", "JavaUtil.round2", "-v")
		out = r.stdout + r.stderr
		t.Logf("ask %d after %v (%v):\n%s", i+1, time.Since(start).Round(time.Millisecond), time.Since(ask).Round(time.Millisecond), out)
		if !strings.Contains(out, "jkd is compiling") {
			break
		}
		compiling = true
		if slow = time.Since(start) > 10*time.Second; time.Since(start) > 2*time.Minute {
			break
		}
		time.Sleep(time.Second)
	}
	if !strings.Contains(out, "Shapes.kt:7") || !strings.Contains(out, "Complete:") {
		t.Errorf("after the fresh-facts step: want the Kotlin call at its new line Shapes.kt:7, complete")
	}
	// The answer that brings the step's facts says it compiled; when the compile outlasted the
	// asks that waited on it (a loaded runner: three asks of 2 s), the answer after it reads the
	// facts the step's build left, and an earlier answer said it was compiling.
	if !strings.Contains(out, "jkd compiled") && !compiling {
		t.Errorf("no answer says the step compiled the member")
	}
	// A rename right after another Kotlin edit: the facts are not fresh, so it builds first, and
	// the Kotlin call at its moved line follows the Java method.
	write(t, shapes, strings.Replace(readFile(t, shapes), "// an edit above every line\n", "// an edit above every line\n// and one more\n", 1))
	r := e.jk(dir, "code", "rename", "JavaUtil.round2", "round3")
	t.Logf("jk code rename JavaUtil.round2 round3 (exit %d):\n%s%s", r.code, r.stdout, r.stderr)
	if b := readFile(t, shapes); r.code != 0 || !strings.Contains(b, "JavaUtil.round3(") || strings.Contains(b, "round2") {
		t.Errorf("the rename after a Kotlin edit (exit %d):\n%s", r.code, b)
	}
}
