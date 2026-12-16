// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import javax.tools.DiagnosticCollector;
import javax.tools.JavaCompiler;
import javax.tools.JavaFileObject;
import javax.tools.StandardJavaFileManager;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;

/**
 * A type or file move's change as javac reads the tree: written to a copy of the case's tree, the
 * tree compiles and reads as the case says, or the move is refused with its reason.
 */
class TypeMovesTest {

    @TempDir
    Path dir;

    static final String M = "src/main/java/";
    static final String T = "src/test/java/";

    /**
     * One case: the tree, the move ("p.Foo -> t.Foo" for a type, "file:a -> b" for a file), and
     * either the refusal's words or, per file, lines it holds ("!" first: does not) after the change.
     */
    record Case(String name, Map<String, String> files, String move, String refused, Map<String, List<String>> after) {
        @Override
        public String toString() {
            return name;
        }
    }

    static Map<String, String> files(String... kv) {
        Map<String, String> m = new LinkedHashMap<>();
        m.put("jk.toml", "name = \"shop\"\n");
        for (int i = 0; i < kv.length; i += 2) m.put(kv[i], kv[i + 1]);
        return m;
    }

    static Map<String, List<String>> after(Object... kv) {
        Map<String, List<String>> m = new LinkedHashMap<>();
        for (int i = 0; i < kv.length; i += 2) {
            @SuppressWarnings("unchecked")
            List<String> l = (List<String>) kv[i + 1];
            m.put((String) kv[i], l);
        }
        return m;
    }

    static final String FOO = """
            package p;

            import java.util.List;

            /** Stock: see {@link Helper}. */
            public class Foo {
                public static final int CONST = 1;
                public Helper helper = new Helper();

                public static class Inner {}

                public int size(List<String> l) {
                    return l.size();
                }
            }
            """;

    static final String HELPER = "package p;\n\npublic class Helper {}\n";

    static Stream<Case> cases() {
        return Stream.of(
                new Case(
                        "every kind of use",
                        files(
                                M + "p/Foo.java", FOO,
                                M + "p/Helper.java", HELPER,
                                M + "p/Same.java", "package p;\n\npublic class Same {\n    Foo f;\n}\n",
                                M + "q/Single.java",
                                        "package q;\n\nimport p.Foo;\n\npublic class Single {\n    Foo f;\n}\n",
                                M + "q/Star.java",
                                        "package q;\n\nimport p.*;\n\npublic class Star {\n    Foo f;\n    Helper h;\n}\n",
                                M + "q/Qual.java",
                                        "package q;\n\npublic class Qual {\n    p.Foo f;\n    p.Foo.Inner i;\n}\n",
                                M + "q/Stat.java",
                                        "package q;\n\nimport static p.Foo.CONST;\n\npublic class Stat {\n    int c = CONST;\n}\n",
                                M + "q/Nest.java",
                                        "package q;\n\nimport p.Foo.Inner;\n\npublic class Nest {\n    Inner i;\n}\n",
                                M + "q/Doc.java",
                                        "package q;\n\n/** See {@link p.Foo#size(java.util.List)}. */\npublic class Doc {}\n",
                                M + "t/There.java",
                                        "package t;\n\nimport p.Foo;\n\npublic class There {\n    Foo f;\n}\n",
                                T + "p/FooTest.java", "package p;\n\nclass FooTest {\n    Foo f = new Foo();\n}\n",
                                M + "p/DocOnly.java",
                                        "package p;\n\n/** See {@link Foo}. */\npublic class DocOnly {}\n"),
                        "p.Foo -> t.Foo",
                        "",
                        after(
                                M + "t/Foo.java",
                                List.of("package t;", "import p.Helper;", "public class Foo {"),
                                M + "p/Foo.java",
                                List.of("!"),
                                M + "p/Same.java",
                                List.of("package p;\n\nimport t.Foo;\n\npublic class Same {"),
                                M + "q/Single.java",
                                List.of("import t.Foo;", "!import p.Foo;"),
                                M + "q/Star.java",
                                List.of("import p.*;\nimport t.Foo;\n"),
                                M + "q/Qual.java",
                                List.of("t.Foo f;", "t.Foo.Inner i;"),
                                M + "q/Stat.java",
                                List.of("import static t.Foo.CONST;"),
                                M + "q/Nest.java",
                                List.of("import t.Foo.Inner;"),
                                M + "q/Doc.java",
                                List.of("{@link t.Foo#size(java.util.List)}"),
                                M + "t/There.java",
                                List.of("package t;\n\npublic class There {"),
                                T + "p/FooTest.java",
                                List.of("package p;\n\nimport t.Foo;\n\nclass FooTest {"),
                                M + "p/DocOnly.java",
                                List.of("{@link t.Foo}", "!import"),
                                "@notes",
                                List.of(
                                        "With it: its nested type Inner.",
                                        "Imports changed in 3 files, added in 3 files, dropped in 1 file."),
                                "@spellings",
                                List.of("{old=p.Foo, new=t.Foo}", "{old=p/Foo, new=t/Foo}"))),
                new Case(
                        "a protected member used from a subclass elsewhere, and from no subclass in the old package",
                        files(
                                M + "p/Foo.java",
                                        "package p;\n\npublic class Foo {\n    protected int n() {\n        return 1;\n    }\n}\n",
                                M + "q/Sub.java",
                                        "package q;\n\nimport p.Foo;\n\npublic class Sub extends Foo {\n    int m = n();\n}\n",
                                M + "p/Peer.java",
                                        "package p;\n\npublic class Peer {\n    int m = new Foo().n();\n}\n"),
                        "p.Foo -> t.Foo",
                        "src/main/java/p/Peer.java uses p.Foo.n(), which is protected; after the move to t it could not.",
                        after()),
                new Case(
                        "a short package name: the one ending in it, else beside the old one",
                        files(
                                M + "a/p/Foo.java",
                                "package a.p;\n\npublic class Foo {}\n",
                                M + "a/p/Use.java",
                                "package a.p;\n\npublic class Use {\n    Foo f;\n}\n"),
                        "a.p.Foo -> stock.Foo",
                        "",
                        after(
                                M + "a/stock/Foo.java",
                                List.of("package a.stock;"),
                                M + "a/p/Use.java",
                                List.of("import a.stock.Foo;"))),
                new Case(
                        "a name another on-demand import also gives: imported by name to stay unambiguous",
                        files(
                                M + "p/Foo.java", "package p;\n\npublic class Foo {}\n",
                                M + "u/Foo.java", "package u;\n\npublic class Foo {\n    public int u;\n}\n",
                                M + "t/Other.java", "package t;\n\npublic class Other {}\n",
                                M + "x/A.java",
                                        "package x;\n\nimport t.*;\nimport u.*;\n\npublic class A {\n    Foo f;\n    Other o;\n    int n = new Foo().u;\n}\n"),
                        "p.Foo -> t.Foo",
                        "",
                        after(M + "x/A.java", List.of("import u.*;\nimport u.Foo;\n"))),
                new Case(
                        "a name the new package would shadow: imported by name",
                        files(
                                M + "p/Foo.java", "package p;\n\npublic class Foo {}\n",
                                M + "u/Foo.java", "package u;\n\npublic class Foo {\n    public int u;\n}\n",
                                M + "t/B.java",
                                        "package t;\n\nimport u.*;\n\npublic class B {\n    int n = new Foo().u;\n}\n"),
                        "p.Foo -> t.Foo",
                        "",
                        after(M + "t/B.java", List.of("import u.*;\nimport u.Foo;\n"))),
                new Case(
                        "the moved type's own use of a name the new package declares",
                        files(
                                M + "p/Foo.java", "package p;\n\nimport u.*;\n\npublic class Foo {\n    Bar b;\n}\n",
                                M + "u/Bar.java", "package u;\n\npublic class Bar {}\n",
                                M + "t/Bar.java", "package t;\n\npublic class Bar {}\n"),
                        "p.Foo -> t.Foo",
                        "",
                        after(M + "t/Foo.java", List.of("import u.*;\nimport u.Bar;\n"))),
                new Case(
                        "the old package left empty: its on-demand imports go",
                        files(
                                M + "p/Foo.java", "package p;\n\npublic class Foo {}\n",
                                M + "q/Use.java",
                                        "package q;\n\nimport java.util.*;\nimport p.*;\n\npublic class Use {\n    Foo f;\n    List<String> l;\n}\n"),
                        "p.Foo -> t.Foo",
                        "",
                        after(M + "q/Use.java", List.of("!import p.*;", "import java.util.*;\nimport t.Foo;\n"))),
                new Case(
                        "a package-private type of the old package the moved type uses",
                        files(
                                M + "p/Foo.java",
                                "package p;\n\npublic class Foo {\n    Hidden h;\n}\n",
                                M + "p/Hidden.java",
                                "package p;\n\nclass Hidden {}\n"),
                        "p.Foo -> t.Foo",
                        "uses p.Hidden, which is package-private in p; after the move it could not.\nTry: make what is named public",
                        after()),
                new Case(
                        "a package-private member another file of the old package uses",
                        files(
                                M + "p/Foo.java",
                                        "package p;\n\npublic class Foo {\n    int count() {\n        return 0;\n    }\n}\n",
                                M + "p/Use.java",
                                        "package p;\n\npublic class Use {\n    int n = new Foo().count();\n}\n"),
                        "p.Foo -> t.Foo",
                        "src/main/java/p/Use.java uses p.Foo.count(), which is package-private; after the move to t it could not.",
                        after()),
                new Case(
                        "a package-private type used from its package",
                        files(
                                M + "p/Foo.java",
                                "package p;\n\nclass Foo {}\n",
                                M + "p/Use.java",
                                "package p;\n\npublic class Use {\n    Foo f;\n}\n"),
                        "p.Foo -> t.Foo",
                        "src/main/java/p/Use.java uses p.Foo, which is package-private; after the move to t it could not.",
                        after()),
                new Case(
                        "an override that would stop overriding",
                        files(
                                M + "p/Foo.java",
                                        "package p;\n\npublic class Foo {\n    public void run() {\n        hook();\n    }\n\n    void hook() {}\n}\n",
                                M + "p/Sub.java",
                                        "package p;\n\npublic class Sub extends Foo {\n    @Override\n    void hook() {}\n}\n"),
                        "p.Foo -> t.Foo",
                        "p.Sub.hook() overrides p.Foo.hook(), which is package-private",
                        after()),
                new Case(
                        "a name already in the new package",
                        files(
                                M + "p/Foo.java",
                                "package p;\n\npublic class Foo {}\n",
                                M + "t/Foo.java",
                                "package t;\n\npublic class Foo {}\n"),
                        "p.Foo -> t.Foo",
                        "t already declares Foo (src/main/java/t/Foo.java).\nTry: rename one of them first",
                        after()),
                new Case(
                        "a file of two top-level types",
                        files(M + "p/Foo.java", "package p;\n\npublic class Foo {}\n\nclass Extra {}\n"),
                        "p.Foo -> t.Foo",
                        "Try: move the file, which moves them all: jk code rename file:src/main/java/p/Foo.java src/main/java/t/",
                        after()),
                new Case(
                        "a rename with the move",
                        files(M + "p/Foo.java", "package p;\n\npublic class Foo {}\n"),
                        "p.Foo -> t.Bar",
                        "a move keeps the type's name, and t.Bar renames Foo to Bar.\nTry: rename it first (jk code rename p.Foo Bar)",
                        after()),
                new Case(
                        "the default package",
                        files(M + "Foo.java", "public class Foo {}\n"),
                        "Foo -> t.Foo",
                        "is in the default package",
                        after()),
                new Case(
                        "a generated source",
                        files(
                                M + "p/Foo.java",
                                "// Generated by a tool. DO NOT EDIT.\npackage p;\n\npublic class Foo {}\n"),
                        "p.Foo -> t.Foo",
                        "is generated (it says so)",
                        after()),
                new Case(
                        "a Kotlin source naming the type",
                        files(
                                M + "p/Foo.java",
                                "package p;\n\npublic class Foo {}\n",
                                "src/main/kotlin/k/Use.kt",
                                "package k\n\nval f = p.Foo()\n"),
                        "p.Foo -> t.Foo",
                        "src/main/kotlin/k/Use.kt names p.Foo, and jk edits Java sources only.",
                        after()),
                new Case(
                        "a package of another member",
                        files(
                                M + "p/Foo.java",
                                "package p;\n\npublic class Foo {}\n",
                                "lib/jk.toml",
                                "name = \"lib\"\n",
                                "lib/" + M + "t/Other.java",
                                "package t;\n\npublic class Other {}\n"),
                        "p.Foo -> t.Foo",
                        "would split the package across members",
                        after()),
                new Case(
                        "module-info: the export follows the type",
                        files(
                                M + "module-info.java", "module shop {\n    exports p;\n}\n",
                                M + "p/Foo.java", "package p;\n\npublic class Foo {}\n"),
                        "p.Foo -> t.Foo",
                        "",
                        after(M + "module-info.java", List.of("exports t;", "!exports p;"))),
                new Case(
                        "a file moved to another package's directory",
                        files(
                                M + "p/Foo.java",
                                "package p;\n\npublic class Foo {}\n\nclass FooHelp {}\n",
                                M + "p/Use.java",
                                "package p;\n\npublic class Use {\n    Foo f;\n}\n"),
                        "file:" + M + "p/Foo.java -> " + M + "t/Foo.java",
                        "",
                        after(M + "t/Foo.java", List.of("package t;"), M + "p/Use.java", List.of("import t.Foo;"))),
                new Case(
                        "a file renamed away from its type's name",
                        files(M + "p/Foo.java", "package p;\n\npublic class Foo {}\n"),
                        "file:" + M + "p/Foo.java -> " + M + "t/Bar.java",
                        "declares Foo, which names its file",
                        after()));
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("cases")
    void movesAsJavacReadsTheTree(Case c) throws Exception {
        Path root = dir.resolve("ws");
        for (Map.Entry<String, String> f : c.files().entrySet()) write(root.resolve(f.getKey()), f.getValue());
        String[] mv = c.move().split(" -> ");
        Map<String, Object> out;
        try {
            if (mv[0].startsWith("file:")) {
                out = TypeMoves.moveFile(root, mv[0].substring(5), mv[1], List.of());
            } else {
                String from = mv[0];
                String file = c.files().keySet().stream()
                        .filter(k -> k.endsWith("/" + from.replace('.', '/') + ".java") || k.equals(M + from + ".java"))
                        .findFirst()
                        .orElseThrow();
                out = TypeMoves.moveType(root, "java . . . " + from.replace('.', '/') + "#", file, mv[1], List.of());
            }
        } catch (TypeMoves.Refusal r) {
            assertThat(c.refused()).as("refused: %s", r.getMessage()).isNotEmpty();
            assertThat(r.getMessage()).contains(c.refused());
            return;
        }
        assertThat(c.refused()).as("moved, not refused: %s", out).isEmpty();
        apply(root, out, mv[0].startsWith("file:") ? List.of(J.obj("from", mv[0].substring(5), "to", mv[1])) : null);
        for (Map.Entry<String, List<String>> w : c.after().entrySet()) {
            if (w.getKey().startsWith("@")) {
                assertThat(String.valueOf(out.get(w.getKey().substring(1)))).contains(w.getValue());
                continue;
            }
            Path f = root.resolve(w.getKey());
            for (String line : w.getValue()) {
                if (line.equals("!")) {
                    assertThat(f).doesNotExist();
                } else if (line.startsWith("!")) {
                    assertThat(Files.readString(f)).doesNotContain(line.substring(1));
                } else {
                    assertThat(f).exists();
                    assertThat(Files.readString(f)).as("%s", w.getKey()).contains(line);
                }
            }
        }
        compiles(root);
    }

    /** The move's answer, written as jkd writes it: the edits by the path before the move, then the moves. */
    static void apply(Path root, Map<String, Object> out, List<Map<String, Object>> fileMoves) throws IOException {
        Map<String, List<Map<String, Object>>> byPath = new LinkedHashMap<>();
        for (Object o : (List<?>) out.get("edits")) {
            @SuppressWarnings("unchecked")
            Map<String, Object> e = (Map<String, Object>) o;
            byPath.computeIfAbsent((String) e.get("path"), k -> new ArrayList<>())
                    .add(e);
        }
        for (Map.Entry<String, List<Map<String, Object>>> f : byPath.entrySet()) {
            Path p = root.resolve(f.getKey());
            byte[] b = Files.readAllBytes(p);
            List<Integer> starts = new ArrayList<>(List.of(0));
            for (int i = 0; i < b.length; i++) if (b[i] == '\n') starts.add(i + 1);
            List<int[]> spans = new ArrayList<>();
            List<String> news = new ArrayList<>();
            for (Map<String, Object> e : f.getValue()) {
                int s = starts.get(((Number) e.get("line")).intValue() - 1) + ((Number) e.get("col")).intValue() - 1;
                int t = starts.get(((Number) e.get("endLine")).intValue() - 1)
                        + ((Number) e.get("endCol")).intValue()
                        - 1;
                assertThat(new String(b, s, t - s, StandardCharsets.UTF_8)).isEqualTo(e.get("old"));
                spans.add(new int[] {s, t, news.size()});
                news.add((String) e.get("new"));
            }
            spans.sort(Comparator.comparingInt((int[] x) -> -x[0]));
            String text = new String(b, StandardCharsets.UTF_8);
            byte[] cur = b;
            for (int[] x : spans) {
                byte[] n = news.get(x[2]).getBytes(StandardCharsets.UTF_8);
                byte[] next = new byte[cur.length - (x[1] - x[0]) + n.length];
                System.arraycopy(cur, 0, next, 0, x[0]);
                System.arraycopy(n, 0, next, x[0], n.length);
                System.arraycopy(cur, x[1], next, x[0] + n.length, cur.length - x[1]);
                cur = next;
            }
            assertThat(text).isNotNull();
            Files.write(p, cur);
        }
        List<Map<String, Object>> moves = new ArrayList<>();
        if (fileMoves != null) moves.addAll(fileMoves);
        else
            for (Object o : (List<?>) out.getOrDefault("moves", List.of())) {
                @SuppressWarnings("unchecked")
                Map<String, Object> m = (Map<String, Object>) o;
                moves.add(m);
            }
        for (Map<String, Object> m : moves) {
            Path to = root.resolve((String) m.get("to"));
            Files.createDirectories(to.getParent());
            Files.move(root.resolve((String) m.get("from")), to);
        }
    }

    /** Every Java source of the tree compiles (module-info apart: its module reads none of the others). */
    static void compiles(Path root) throws IOException {
        List<Path> sources;
        try (Stream<Path> s = Files.walk(root)) {
            sources = s.filter(p -> p.toString().endsWith(".java") && !p.endsWith("module-info.java"))
                    .toList();
        }
        JavaCompiler javac = ToolProvider.getSystemJavaCompiler();
        DiagnosticCollector<JavaFileObject> diags = new DiagnosticCollector<>();
        try (StandardJavaFileManager fm = javac.getStandardFileManager(diags, null, StandardCharsets.UTF_8)) {
            Path out = Files.createTempDirectory(root.getParent(), "classes");
            boolean ok = javac.getTask(
                            null,
                            fm,
                            diags,
                            List.of("-d", out.toString(), "-proc:none"),
                            null,
                            fm.getJavaFileObjectsFromPaths(sources))
                    .call();
            assertThat(ok).as("%s", diags.getDiagnostics()).isTrue();
        }
    }

    static void write(Path p, String text) throws IOException {
        Files.createDirectories(p.getParent());
        Files.writeString(p, text);
    }

    /** A refusal is graph/extract's answer as an error diagnostic; a call asking no move is an error. */
    @Test
    void refusalsAnswerAsErrorDiagnostics() throws IOException {
        Path root = dir.resolve("ws");
        write(root.resolve("jk.toml"), "name = \"shop\"\n");
        write(root.resolve(M + "p/Foo.java"), "package p;\n\npublic class Foo {}\n");
        Map<String, Object> out = TypeMoves.answer(J.obj(
                "root", root.toString(),
                "tier", "exact",
                "moveType", J.obj("symbol", "java . . . p/Foo#", "file", M + "p/Foo.java", "to", "t.Bar")));
        assertThat(out.toString()).contains("severity=error", "a move keeps the type's name");
        assertThat(TypeMoves.answer(J.obj(
                        "root", root.toString(),
                        "moves", J.list(J.obj("from", "README.md", "to", "docs/README.md")))))
                .doesNotContainKey("diagnostics");
        org.assertj.core.api.Assertions.assertThatThrownBy(
                        () -> TypeMoves.answer(J.obj("root", root.toString(), "files", J.list())))
                .hasMessageContaining("type or file move only");
    }

    @Test
    void qualifiedNameOfAGraphId() {
        assertThat(TypeMoves.qualifiedOf("java . . . com/acme/inventory/Inventory#"))
                .isEqualTo("com.acme.inventory.Inventory");
        assertThat(TypeMoves.qualifiedOf("java . . . a/Outer#Inner#")).isEqualTo("a.Outer.Inner");
    }

    @Test
    void editsBecomeSpansByLineAndByteColumn() {
        FileEdits f = new FileEdits("a.java", "é x;\nimport a.B;\n\nclass C {}\n");
        f.replace(2, 3, "y");
        f.insert(5, "import a.A;\n");
        assertThat(f.spanEdits()).hasSize(2);
        assertThat(f.spanEdits().getFirst().toString()).contains("line=1", "col=4", "endCol=5");
        assertThat(f.applied()).isEqualTo("é y;\nimport a.A;\nimport a.B;\n\nclass C {}\n");
        FileEdits g = new FileEdits("b.java", "package p;\n\nimport a.B;\n\nclass C {}\n");
        g.deleteLine(12, 23);
        assertThat(g.applied()).isEqualTo("package p;\n\nclass C {}\n");
    }
}
