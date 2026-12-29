package javapack_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/packs/java/javatest"
)

// kotlinPackages are the compiler a member with kotlin = "2.4.21" builds with
// (packs/java/test-seed.sh seeds it).
var kotlinPackages = []string{
	"org/jetbrains/annotations/13.0",
	"org/jetbrains/kotlin/kotlin-build-tools-api/2.4.21",
	"org/jetbrains/kotlin/kotlin-build-tools-cri-impl/2.4.21",
	"org/jetbrains/kotlin/kotlin-build-tools-impl/2.4.21",
	"org/jetbrains/kotlin/kotlin-compiler-embeddable/2.4.21",
	"org/jetbrains/kotlin/kotlin-compiler-runner/2.4.21",
	"org/jetbrains/kotlin/kotlin-daemon-client/2.4.21",
	"org/jetbrains/kotlin/kotlin-daemon-embeddable/2.4.21",
	"org/jetbrains/kotlin/kotlin-reflect/1.6.10",
	"org/jetbrains/kotlin/kotlin-script-runtime/2.4.21",
	"org/jetbrains/kotlin/kotlin-stdlib/2.4.21",
	"org/jetbrains/kotlin/kotlin-tooling-core/2.4.21",
	"org/jetbrains/kotlinx/kotlinx-coroutines-core-jvm/1.8.0",
}

// kotlinTwins are two builders over one workspace: a build that keeps its state between edits, and
// one that keeps none, which says what the first must give.
type kotlinTwins struct {
	t          *testing.T
	root       string
	members    []string
	out, clean string
	b, ref     *builder
	onDisk     map[string]string
	how        map[string]int
}

// newKotlinTwins is a workspace of Java (j), Groovy (g) and Kotlin (s) members and the Kotlin one
// that reads them (k).
func newKotlinTwins(t *testing.T) *kotlinTwins {
	f := setup(t)
	packages := slices.Concat(javatest.FixturePackages, []string{"org/apache/groovy/groovy/6.0.0"}, kotlinPackages)
	slices.Sort(packages)
	f.stores = javatest.SeedLocal(t, t.TempDir(), slices.Compact(packages))
	w := &kotlinTwins{t: t, root: t.TempDir(), members: []string{"j", "g", "s", "k"}, out: filepath.Join(t.TempDir(), "out"),
		clean: filepath.Join(t.TempDir(), "out"), onDisk: map[string]string{}, how: map[string]int{}}
	write(t, filepath.Join(w.root, "jk.toml"), "name = \"twins\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\nkotlin = \"2.4.21\"\n\n[workspace]\nmembers = [\"j\", \"g\", \"s\", \"k\"]\n")
	for m, deps := range map[string]string{
		"j": "", "g": "groovy = { group = \"org.apache.groovy\", version = \"6.0.0\" }\n", "s": "",
		"k": "j.workspace = true\ng.workspace = true\ns.workspace = true\ngroovy = { group = \"org.apache.groovy\", version = \"6.0.0\" }\n",
	} {
		write(t, filepath.Join(w.root, m, "jk.toml"), fmt.Sprintf("name = %q\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\nkotlin = \"2.4.21\"\n\n[java.dependencies]\n%s", m, deps))
	}
	w.b = workspaceAt(t, f, w.root, w.members, func(c *pack.Config) { c.OutputRoot = w.out })
	w.ref = workspaceAt(t, f, w.root, w.members, func(c *pack.Config) { c.OutputRoot = w.clean })
	return w
}

// lay makes tree the workspace's sources: "j/j/B.java" is member j's class j.B.
func (w *kotlinTwins) lay(tree map[string]string) {
	at := func(name string) string {
		member, rest, _ := strings.Cut(name, "/")
		lang := map[string]string{".java": "java", ".kt": "kotlin", ".groovy": "groovy"}[filepath.Ext(name)]
		return filepath.Join(w.root, member, "src", "main", lang, filepath.FromSlash(rest))
	}
	for name := range w.onDisk {
		if _, there := tree[name]; !there {
			if err := os.Remove(at(name)); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	for name, text := range tree {
		if w.onDisk[name] != text {
			write(w.t, at(name), text)
		}
	}
	w.onDisk = tree
}

// same builds both and fails when the Kotlin member of one is not the other's. It returns what
// the Kotlin compile did.
func (w *kotlinTwins) same(what string) (did, label string) {
	w.t.Helper()
	const id = "k:java:compile-kotlin"
	got, _ := w.b.build()
	label = strings.Join(w.b.labels()[id], " ")
	if err := os.RemoveAll(filepath.Join(w.clean, ".state")); err != nil {
		w.t.Fatal(err)
	}
	want, _ := w.ref.build()
	w.t.Logf("%s: %s %s; clean %s", what, got[id], label, want[id])
	built := func(did string) bool { return did == "ran" || did == "cached" }
	if built(got[id]) != built(want[id]) {
		for _, d := range w.ref.diagnostics() {
			w.t.Logf("clean: %s: %s", d.Severity, d.Message)
		}
		w.t.Fatalf("%s: %s, and clean %s", what, got[id], want[id])
	}
	switch {
	case !built(got[id]):
		w.how["failed"]++
		for _, d := range w.ref.diagnostics() {
			w.t.Logf("clean: %s: %s", d.Severity, d.Message)
		}
		return got[id], label
	case strings.Contains(label, "(incremental)"):
		w.how["incremental"]++
	case got[id] == "ran":
		w.how["full"]++
	}
	a, b := filesIn(w.t, filepath.Join(w.out, "k", "kotlin-classes")), filesIn(w.t, filepath.Join(w.clean, "k", "kotlin-classes"))
	if len(b) == 0 {
		w.t.Fatal("the clean build wrote no Kotlin class")
	}
	names := maps.Clone(a)
	maps.Copy(names, b)
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if a[name] != b[name] {
			_, has := a[name]
			_, should := b[name]
			w.t.Errorf("%s: %s is not what a clean build has (there: %t, in the clean one: %t)", what, name, has, should)
		}
	}
	return got[id], label
}

// Files beside those of a test's own, so that an edit of one is not one of all.
func bystanders(tree map[string]string) map[string]string {
	out := maps.Clone(tree)
	for i := range 6 {
		out[fmt.Sprintf("k/by/By%d.kt", i)] = fmt.Sprintf("package by\n\nclass By%d { fun by() = %d }\n", i, i)
	}
	for name, text := range map[string]string{"j/j/J.java": "package j; public class J {}\n", "g/g/G.groovy": "package g\nclass G {}\n", "s/s/S0.kt": "package s\n\nclass S0\n"} {
		if _, there := out[name]; !there {
			out[name] = text
		}
	}
	return out
}

// TestJavaKotlinFollowsWhatItReads: each way a Kotlin source uses a class of another member
// without its member's name in the source, after the class changed: the compile that keeps its state
// gives what one that keeps none does. A change of a method's body compiles no Kotlin again.
func TestJavaKotlinFollowsWhatItReads(t *testing.T) {
	w := newKotlinTwins(t)
	java := func(body string) string { return "package j; public class B { " + body + " }\n" }
	const nullable = "package org.jetbrains.annotations; import java.lang.annotation.*; @Retention(RetentionPolicy.CLASS) public @interface Nullable {}\n"
	const marked = "package org.jspecify.annotations; import java.lang.annotation.*; @Retention(RetentionPolicy.RUNTIME) @Target({ElementType.TYPE, ElementType.PACKAGE}) public @interface NullMarked {}\n"
	for _, c := range []struct{ name, file, before, after, use string }{
		{"getter's type", "j/j/B.java", java("public int getV() { return 1; }"), java("public long getV() { return 1; }"), "fun k(b: j.B) = b.v + 1L"},
		{"getter gone", "j/j/B.java", java("public int getV() { return 1; }"), java(""), "fun k(b: j.B) = b.v + 1L"},
		{"getter over an extension", "j/j/B.java", java(""), java("public int getV() { return 1; }"), "val j.B.v get() = 5\nfun k(b: j.B) = b.v"},
		{"is getter", "j/j/B.java", java("public boolean isV() { return true; }"), java("public Boolean isV() { return true; }"), "fun k(b: j.B) = b.isV"},
		{"setter", "j/j/B.java", java("public int getV() { return 1; } public void setV(int v) {}"), java("public int getV() { return 1; } public B setV(int v) { return this; }"), "fun k(b: j.B) { b.v = 3 }"},
		{"record", "j/j/R.java", "package j; public record R(int a) {}\n", "package j; public record R(long a) {}\n", "fun k(r: j.R) = r.a"},
		{"one method's parameter", "j/j/F.java", "package j; public interface F { int f(int a); }\n", "package j; public interface F { int f(long a); }\n", "val k = j.F { 1 }"},
		{"one method and a default", "j/j/F.java", "package j; public interface F { int f(int a); }\n", "package j; public interface F { int f(int a); default int g() { return 1; } }\n", "class K : j.F { override fun f(a: Int) = a }"},
		{"constant", "j/j/B.java", java("public static final int C = 1;"), java("public static final int C = 2;"), "import j.B.*\nfun k() = C"},
		{"static method", "j/j/B.java", java("public static int s() { return 1; }"), java("public static long s() { return 1; }"), "fun k() = j.B.s()"},
		{"constructor added", "j/j/B.java", java("public B(Object o) {}"), java("public B(Object o) {} public B(String s) {}"), "fun k() = j.B(\"\")"},
		{"overload added", "j/j/B.java", java("public String m(Object o) { return null; }"), java("public String m(Object o) { return null; } public int m(String o) { return 1; }"), "fun k(b: j.B) = b.m(\"\")"},
		{"supertype gone", "j/j/B.java", "package j; public class B implements Runnable { public void run() {} }\n", java("public void run() {}"), "fun r(r: Runnable) {}\nfun k(b: j.B) = r(b)"},
		{"default made abstract", "j/j/I.java", "package j; public interface I { default int d() { return 1; } }\n", "package j; public interface I { int d(); }\n", "class K : j.I"},
		{"enum's constant", "j/j/E.java", "package j; public enum E { A }\n", "package j; public enum E { A, B }\n", "fun k(e: j.E) = when (e) { j.E.A -> 1 }"},
		{"annotation's default", "j/j/N.java", "package j; public @interface N { int a() default 1; }\n", "package j; public @interface N { int a(); }\n", "@j.N class K"},
		{"nullness of a getter", "j/j/B.java", java("public String getS() { return null; }"), java("@org.jetbrains.annotations.Nullable public String getS() { return null; }"), "fun k(b: j.B) = b.s.length"},
		{"nullness of a package", "j/j/package-info.java", "package j;\n", "@org.jspecify.annotations.NullMarked package j;\n", "fun k(p: j.P) = p.s(null)"},
		{"Groovy property", "g/g/B.groovy", "package g\nclass B { int v }\n", "package g\nclass B { long v }\n", "fun k(b: g.B) = b.v + 1L"},
		{"Kotlin inline function", "s/s/S.kt", "package s\n\ninline fun f() = 1\n", "package s\n\ninline fun f() = 2\n", "fun k() = s.f()"},
		{"Kotlin constant", "s/s/S.kt", "package s\n\nconst val C = 1\n", "package s\n\nconst val C = 2\n", "fun k() = s.C"},
		{"Kotlin fun interface", "s/s/S.kt", "package s\n\nfun interface F { fun f(a: Int): Int }\n", "package s\n\nfun interface F { fun f(a: Int): Long }\n", "val k = s.F { 1 }"},
		{"Kotlin annotation asks for an opt-in", "s/s/S.kt", "package s\n\nannotation class X\n\n@X fun f() {}\n", "package s\n\n@RequiresOptIn annotation class X\n\n@X fun f() {}\n", "fun k() = s.f()"},
		{"fun interface of the member", "k/own/S.kt", "package own\n\nfun interface F { fun f(a: Int): Int }\n", "package own\n\nfun interface F { fun f(a: Int): Long }\n", "val k = own.F { 1 }"},
		{"annotation of the member asks for an opt-in", "k/own/S.kt", "package own\n\nannotation class X\n\n@X fun f() {}\n", "package own\n\n@RequiresOptIn annotation class X\n\n@X fun f() {}\n", "fun k() = own.f()"},
	} {
		tree := func(text string) map[string]string {
			return bystanders(map[string]string{c.file: text, "k/K.kt": c.use + "\n",
				"j/org/jetbrains/annotations/Nullable.java": nullable, "j/org/jspecify/annotations/NullMarked.java": marked,
				"j/j/P.java": "package j; public class P { public void s(String a) {} }\n"})
		}
		w.lay(tree(c.before))
		if did, _ := w.same(c.name + ", before"); did == "failed" {
			t.Fatalf("%s: does not compile to begin with", c.name)
		}
		w.lay(tree(c.after))
		w.same(c.name)
	}

	body := func(n int, own string) map[string]string {
		return bystanders(map[string]string{"j/j/B.java": java(fmt.Sprintf("public int getV() { Runnable r = new Runnable() { public void run() { System.gc(); int i = %d; } }; return %d; }", n, n)),
			"k/K.kt": "fun k(b: j.B) = b.v\n", "k/own/S.kt": "package own\n\nclass S { fun s() = " + own + " }\n"})
	}
	w.lay(body(1, "1"))
	w.same("bodies, before")
	w.lay(body(2, "1"))
	if did, label := w.same("a Java body"); did != "cached" {
		t.Errorf("an edit of a Java method's body compiled Kotlin again: %s %s", did, label)
	}
	w.lay(body(3, "2"))
	if _, label := w.same("a Java body and a Kotlin one"); !strings.Contains(label, "compiled 1 of ") {
		t.Errorf("an edit of a Kotlin method's body beside a Java one: %s, want one file compiled", label)
	}
}

// kotlinState is what the random test's sources are written from: each choice one of its texts.
type kotlinState map[string]int

var kotlinChoices = map[string][]string{
	"j.v":       {"public int getV() { return 1; }", "public long getV() { return 1; }", "public String getV() { return null; }", "public int v() { return 1; }"},
	"j.set":     {"", "public void setW(int w) {}", "public B setW(int w) { return this; }", "public void setW(long w) {}"},
	"j.is":      {"public boolean isOn() { return true; }", "public Boolean isOn() { return null; }"},
	"j.const":   {"1", "2", "Integer.parseInt(\"3\")"},
	"j.ctor":    {"", "public B(String s) {}"},
	"j.over":    {"", "public int m(String s) { return 1; }"},
	"j.null":    {"", "@org.jetbrains.annotations.Nullable "},
	"j.up":      {"public int getUp() { return 1; }", "public long getUp() { return 1; }", "protected int getUp() { return 1; }"},
	"j.sam":     {"int f(int a);", "int f(long a);", "long f(int a);", "int f(int a); default int g() { return 1; }"},
	"j.enum":    {"A, C", "A, C, D", "C, A"},
	"j.rec":     {"int a", "long a", "int a, int b"},
	"j.body":    {"1", "2", "3", "4"},
	"g.v":       {"int v", "long v", "String v"},
	"s.inline":  {"1", "2", "3"},
	"s.const":   {"1", "2"},
	"s.sam":     {"Int", "Long"},
	"s.default": {"a: Int = 1", "a: Int = 2", "a: Long = 1L", "b: Int = 1"},
	"s.v":       {"val v = 1", "val v = 1L", "var v = 1", "@JvmField val v = 1"},
	"k.sam":     {"Int", "Long"},
	"k.type":    {"1", "1L", "\"\""},
	"k.body":    {"1", "2", "3", "4"},
	"k.up":      {"", "override fun getUp() = 5"},
}

func (s kotlinState) sources() map[string]string {
	v := func(name string) string { return kotlinChoices[name][s[name]] }
	return bystanders(map[string]string{
		"j/org/jetbrains/annotations/Nullable.java": "package org.jetbrains.annotations; import java.lang.annotation.*; @Retention(RetentionPolicy.CLASS) public @interface Nullable {}\n",
		"j/j/A.java": "package j; public class A { " + v("j.up") + " }\n",
		"j/j/B.java": "package j; public class B extends A { public static final int C = " + v("j.const") + "; public B() {} public B(Object o) {} " + v("j.ctor") +
			"\n " + v("j.v") + "\n public int getW() { return " + v("j.body") + "; } " + v("j.set") + "\n " + v("j.is") + "\n public String m(Object o) { return null; } " + v("j.over") +
			"\n " + v("j.null") + "public String getText() { return null; } }\n",
		"j/j/F.java":   "package j; public interface F { " + v("j.sam") + " }\n",
		"j/j/E.java":   "package j; public enum E { " + v("j.enum") + " }\n",
		"j/j/R.java":   "package j; public record R(" + v("j.rec") + ") {}\n",
		"g/g/B.groovy": "package g\nclass B { " + v("g.v") + " }\n",
		"s/s/S.kt": "package s\n\ninline fun f() = " + v("s.inline") + "\nconst val C = " + v("s.const") + "\nfun interface F { fun f(a: Int): " + v("s.sam") +
			" }\nfun d(" + v("s.default") + ") {}\nclass V { " + v("s.v") + " }\n",
		"k/own/Own.kt":  "package own\n\nfun interface F { fun f(a: Int): " + v("k.sam") + " }\nfun t() = " + v("k.type") + "\n",
		"k/own/Sub.kt":  "package own\n\nopen class Sub : j.A() { fun b() = " + v("k.body") + "; " + v("k.up") + " }\n",
		"k/u/V.kt":      "package u\n\nval j.B.v get() = 'c'\nfun v(b: j.B) = b.v\n",
		"k/u/W.kt":      "package u\n\nval j.B.on get() = 1\nfun w(b: j.B) { println(b.w); println(b.isOn) }\n",
		"k/u/Set.kt":    "package u\n\nfun set(b: j.B) { b.w = 3 }\n",
		"k/u/Const.kt":  "package u\n\nfun c() = j.B.C + s.C\n",
		"k/u/Ctor.kt":   "package u\n\nfun ctor() = j.B(\"\")\nfun m(b: j.B) = b.m(\"\")\n",
		"k/u/Text.kt":   "package u\n\nfun t(b: j.B) = b.text.toString()\nfun l(b: j.B) = listOf(b.text)\n",
		"k/u/Up.kt":     "package u\n\nfun up(b: j.B, s: own.Sub) = \"${b.up}\" + s.up\n",
		"k/u/Sam.kt":    "package u\n\nval a = j.F { 1 }\nval b = s.F { 1 }\nval c = own.F { 1 }\n",
		"k/u/Enum.kt":   "package u\n\nfun e(e: j.E) = when (e) { j.E.A -> 1; j.E.C -> 2 }\n",
		"k/u/Rec.kt":    "package u\n\nfun r(r: j.R) = r.a\n",
		"k/u/Groovy.kt": "package u\n\nfun g(b: g.B) = b.v\n",
		"k/u/Sib.kt":    "package u\n\nfun s(v: s.V): Any { s.d(); return s.f() + v.v.toInt() }\nfun o() = own.t()\nfun p() = o()\n",
	})
}

// TestJavaKotlinRandomEditsAsClean makes random edits to a Kotlin member and to the Java, Groovy
// and Kotlin ones it reads, and holds each build that keeps its state against one that keeps none.
//
// JK_PACK_RANDOM_EDITS=<edits>[:<seed>] makes more of them, or others.
func TestJavaKotlinRandomEditsAsClean(t *testing.T) {
	edits, seed := 24, uint64(5)
	if v := os.Getenv("JK_PACK_RANDOM_EDITS"); v != "" {
		n, s, seeded := strings.Cut(v, ":")
		var err error
		if edits, err = strconv.Atoi(n); err != nil {
			t.Fatal(err)
		}
		if seeded {
			if seed, err = strconv.ParseUint(s, 10, 64); err != nil {
				t.Fatal(err)
			}
		}
	}
	w := newKotlinTwins(t)
	r := rand.New(rand.NewPCG(seed, 2))
	state := kotlinState{"j.set": 1}
	names := slices.Sorted(maps.Keys(kotlinChoices))
	w.lay(state.sources())
	if did, _ := w.same("the first build"); did == "failed" {
		t.Fatal("the first build fails")
	}
	green := maps.Clone(state)
	for i := range edits {
		// A red build keeps no state: what it was is mended before the next edit, as a person does.
		if i > 0 && w.b.n > 0 && !maps.Equal(green, state) {
			state = maps.Clone(green)
			w.lay(state.sources())
			w.same(fmt.Sprintf("edit %d, mended", i-1))
		}
		var said []string
		for range 1 + r.IntN(2) {
			name := pick(r, names)
			if r.IntN(3) == 0 {
				name = pick(r, []string{"k.body", "j.body"})
			}
			state[name] = r.IntN(len(kotlinChoices[name]))
			said = append(said, fmt.Sprintf("%s is %q", name, kotlinChoices[name][state[name]]))
		}
		w.lay(state.sources())
		if did, _ := w.same(fmt.Sprintf("edit %d (%s)", i, strings.Join(said, ", "))); did == "ran" || did == "cached" {
			green = maps.Clone(state)
		}
		if t.Failed() {
			t.FailNow() // the next edits would say it again
		}
	}
	t.Logf("compiles: %v", w.how)
	if w.how["incremental"] == 0 {
		t.Error("no compile was incremental: the test holds clean builds against clean builds")
	}
}
