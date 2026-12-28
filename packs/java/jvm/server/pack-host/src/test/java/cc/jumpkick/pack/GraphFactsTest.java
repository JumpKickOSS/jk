// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.java.compiler.JavaCompileJob;
import cc.jumpkick.java.compiler.ZincJavaCompiler;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.ArrayList;
import java.util.List;
import java.util.jar.JarOutputStream;
import java.util.stream.Collectors;
import java.util.zip.ZipEntry;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class GraphFactsTest {

    @TempDir
    Path dir;

    private Path source(String rel, String text) throws IOException {
        Path p = dir.resolve("m").resolve(rel);
        Files.createDirectories(p.getParent());
        Files.writeString(p, text);
        return p;
    }

    private List<String> compile(List<Path> sources, Path state) throws IOException {
        GraphFacts.install();
        Path classes = state.resolve("classes");
        GraphFacts.Collected c = GraphFacts.begin(classes, dir.resolve("m"), List.of());
        try {
            JavaCompileJob job = new JavaCompileJob(
                    sources,
                    List.of(),
                    classes,
                    state.resolve("zinc"),
                    state.resolve("generated"),
                    25,
                    List.of(),
                    List.of());
            ZincJavaCompiler.Result r = ZincJavaCompiler.compileJava(job);
            assertThat(r.success()).as("%s", r.diagnostics()).isTrue();
            // The last report, as jkd lays it at the output before an incremental compile.
            Path out = dir.resolve("out/compile-graph.jsonl");
            GraphFacts.write(c, sources, out, GraphFacts.part(out));
            GraphFacts.publish(out);
            return Files.readAllLines(out, StandardCharsets.UTF_8);
        } finally {
            GraphFacts.end(classes);
        }
    }

    /**
     * One fragment per source, at the name's own span: overloads apart by their erased parameter
     * types, the constructor `new` and `this(…)` call, calls through the interface, the
     * implementation's overrides edge (an anonymous class's too, as a local), the supertype and the
     * annotation, a Javadoc link held by what it documents, a field write.
     */
    @Test
    void factsOfACompileAreTheGraphsExactTier() throws IOException {
        List<Path> sources = new ArrayList<>();
        sources.add(source("src/s/Shape.java", "package s;\n\npublic interface Shape {\n    double area();\n}\n"));
        sources.add(source("src/s/Tag.java", "package s;\n\npublic @interface Tag {}\n"));
        sources.add(source("src/s/Area.java", """
                package s;

                import java.util.List;

                /** Sums: see {@link #of(Shape)}. */
                public final class Area {
                    static double of(Shape s) { return s.area(); }
                    static double of(List<? extends Shape> all) { return 0; }
                    static double of(Shape... all) { return of(List.of(all)); }
                }
                """));
        sources.add(source("src/s/Sq.java", """
                package s;

                @Tag
                public class Sq implements Shape {
                    int n;
                    Sq(int n) { this.n = n; }
                    Sq() { this(1); }
                    @Override public double area() { n++; return Area.of(new Sq(2)) + new Shape() { public double area() { return 1; } }.area(); }
                }
                """));
        List<String> lines = compile(sources, dir.resolve("state"));
        assertThat(lines).hasSize(4);
        String sq = lines.stream()
                .filter(l -> l.startsWith("{\"unit\":\"src/s/Sq.java\""))
                .findFirst()
                .orElseThrow();
        String area = lines.stream()
                .filter(l -> l.startsWith("{\"unit\":\"src/s/Area.java\""))
                .findFirst()
                .orElseThrow();
        assertThat(GraphFacts.head(sq)).isNotNull();
        assertThat(area)
                .contains("\"java . . . s/Area#of(Shape).\"")
                .contains("\"java . . . s/Area#of(List).\"")
                .contains("\"java . . . s/Area#of(`Shape[]`).\"")
                .contains("\"rel\":\"reference\",\"span\":[5,23,25],\"ctx\":\"doc\"");
        assertThat(sq)
                .contains("\"java . . . s/Sq#`<init>`(int).\"")
                .contains("\"java . . . s/Sq#`<init>`().\"")
                .contains("\"java . . . s/Shape#area().\"")
                .contains("\"rel\":\"implements\"")
                .contains("\"rel\":\"overrides\"")
                .contains("\"rel\":\"write\"")
                .contains("\"ctx\":\"annotation\"")
                .contains("\"sub\":\"class\"")
                // the anonymous class's method is a local of the file, and overrides Shape.area too
                .containsPattern("\"local [0-9]+\"");
        assertThat(sq.split("\"rel\":\"overrides\"", -1)).hasSize(3);
        // this(1) calls the int constructor; new Sq(2) too.
        assertThat(sq.split("\"rel\":\"call\"", -1).length - 1).isGreaterThanOrEqualTo(4);
    }

    /**
     * A static import of a method name imports every overload of it, inherited ones too: one import
     * fact per member at the name (mockito's {@code import static org.mockito.Mockito.mock;}),
     * where javac resolves no single element and the syntactic tier's name match stayed.
     */
    @Test
    void aStaticImportOfAnOverloadedMethodImportsEachOverload() throws IOException {
        List<Path> sources = new ArrayList<>();
        sources.add(
                source("src/p/Base.java", "package p;\n\npublic class Base {\n    public static void help() {}\n}\n"));
        sources.add(source("src/p/Util.java", """
                package p;

                public final class Util extends Base {
                    private Util() {}
                    public static <T> T mock(Class<T> c) { return null; }
                    public static <T> T mock(Class<T> c, String name) { return null; }
                    public static void mock(int n) {}
                    public void notStatic() {}
                }
                """));
        sources.add(source("src/q/User.java", """
                package q;

                import static p.Util.help;
                import static p.Util.mock;

                public final class User {
                    Object make() { help(); return mock(String.class); }
                }
                """));
        List<String> lines = compile(sources, dir.resolve("state"));
        String user = lines.stream()
                .filter(l -> l.startsWith("{\"unit\":\"src/q/User.java\""))
                .findFirst()
                .orElseThrow();
        assertThat(user)
                .contains("\"java . . . p/Util#mock(Class).\"")
                .contains("\"java . . . p/Util#mock(`Class,String`).\"")
                .contains("\"java . . . p/Util#mock(int).\"")
                .contains("\"java . . . p/Base#help().\"")
                .doesNotContain("notStatic");
        // help, and mock's three overloads, each at the name in its import line.
        assertThat(user.split("\"rel\":\"import\",\"span\":\\[3,22,26\\]", -1)).hasSize(2);
        assertThat(user.split("\"rel\":\"import\",\"span\":\\[4,22,26\\]", -1)).hasSize(4);
    }

    /**
     * Past {@link JavacGraphNames#STATIC_IMPORT_MEMBERS} overloads a static import names none (the
     * syntactic tier links such a name to nothing): assertj's {@code assertThat}, 109 overloads in
     * 1,753 files, made 174,640 import edges.
     */
    @Test
    void aStaticImportOfManyOverloadsNamesNone() throws IOException {
        // STATIC_IMPORT_MEMBERS + 1 overloads: that(String), that(String, int), that(String, int, int), ...
        StringBuilder many = new StringBuilder("package p;\n\npublic final class Many {\n");
        for (int i = 0; i <= JavacGraphNames.STATIC_IMPORT_MEMBERS; i++) {
            many.append("    public static void that(String s");
            for (int a = 1; a <= i; a++) many.append(", int a").append(a);
            many.append(") {}\n");
        }
        many.append("}\n");
        List<Path> sources = new ArrayList<>();
        sources.add(source("src/p/Many.java", many.toString()));
        sources.add(source(
                "src/q/Uses.java",
                "package q;\n\nimport static p.Many.that;\n\nclass Uses {\n    void u() { that(\"x\"); }\n}\n"));
        List<String> lines = compile(sources, dir.resolve("state"));
        String uses = lines.stream()
                .filter(l -> l.startsWith("{\"unit\":\"src/q/Uses.java\""))
                .findFirst()
                .orElseThrow();
        assertThat(uses).doesNotContain("\"rel\":\"import\",\"span\":[3,22,26]").contains("\"rel\":\"call\"");
    }

    /** A source that names nothing (a package-info.java) still has its fragment: its package. */
    @Test
    void aPackageInfoHasItsPackage() throws IOException {
        List<Path> sources = new ArrayList<>();
        sources.add(source("src/p/package-info.java", "/** The p package. */\npackage p;\n"));
        sources.add(source("src/p/A.java", "package p;\n\nclass A {}\n"));
        List<String> lines = compile(sources, dir.resolve("state"));
        assertThat(lines).hasSize(2);
        assertThat(lines.stream()
                        .filter(l -> l.startsWith("{\"unit\":\"src/p/package-info.java\""))
                        .findFirst())
                .hasValueSatisfying(
                        l -> assertThat(l).contains("\"kind\":\"module\",\"sub\":\"package\",\"name\":\"p\""));
    }

    /** An incremental compile keeps the facts of the sources it did not compile again. */
    @Test
    void anIncrementalCompileKeepsTheFactsOfWhatItSkipped() throws IOException {
        Path a = source("src/a/A.java", "package a;\n\npublic class A {\n    public void run() {}\n}\n");
        Path b = source("src/a/B.java", "package a;\n\nclass B {\n    void go() { new A().run(); }\n}\n");
        Path state = dir.resolve("state");
        List<String> first = compile(List.of(a, b), state);
        Files.writeString(b, Files.readString(b) + "// edited\n");
        List<String> second = compile(List.of(a, b), state);
        assertThat(second).hasSize(2);
        assertThat(second.get(0)).isEqualTo(first.get(0)); // A: not compiled again, its facts kept
        assertThat(second.get(1)).isNotEqualTo(first.get(1));
        assertThat(GraphFacts.covers(dir.resolve("out/compile-graph.jsonl"))).isTrue();
        assertThat(second.stream().map(l -> GraphFacts.head(l)[0]).collect(Collectors.toList()))
                .containsExactly("src/a/A.java", "src/a/B.java");
    }

    /** A class's own {@code toString} is one the language calls: it overrides {@code Object}'s; an overload does not. */
    @Test
    void aMethodOfObjectIsOverridden() throws IOException {
        Path a = source("src/a/A.java", """
                package a;

                class A {
                    @Override public String toString() { return "a"; }
                    public String toString(int n) { return "a"; }
                    @Override public boolean equals(Object o) { return o == this; }
                }
                """);
        String facts = compile(List.of(a), dir.resolve("state")).getFirst();
        assertThat(facts).contains("java/lang/Object#toString().").contains("java/lang/Object#equals(Object).");
        assertThat(facts.split("\"rel\":\"overrides\"", -1)).hasSize(3);
    }

    /**
     * The last report's lines of other languages' facts (appended after javac's) leave an
     * incremental compile incremental; a missing report, or a javac line of another version, makes
     * it full.
     */
    @Test
    void coversReadsOnlyItsOwnLines() throws IOException {
        Path r = dir.resolve("previous.jsonl");
        assertThat(GraphFacts.covers(r)).isFalse();
        Files.writeString(
                r,
                "{\"unit\":\"src/K.kt\",\"tier\":\"exact\",\"extractor\":\"jvm-classes\",\"version\":\"9\",\"files\":[]}\n");
        assertThat(GraphFacts.covers(r)).isTrue();
        Files.writeString(
                r,
                GraphFacts.head(GraphFacts.EXTRACTOR, "0", "src/A.java", "sha256:00")
                                .finish() + "\n",
                StandardOpenOption.APPEND);
        assertThat(GraphFacts.covers(r)).isFalse();
    }

    /** A local jar replaced in place, or a repository's snapshot, has the coordinates it holds now. */
    @Test
    void aLibraryReplacedAtItsPathHasItsNewCoordinates() throws Exception {
        Path jar = dir.resolve("local.jar");
        library(jar, "g:old", "1.0");
        assertThat(GraphFacts.Artifacts.of(jar)).containsExactly("maven", "g:old", "1.0");
        library(jar, "g:new", "2.0");
        assertThat(GraphFacts.Artifacts.of(jar)).containsExactly("maven", "g:new", "2.0");
        Files.delete(jar);
        assertThat(GraphFacts.Artifacts.of(jar)).containsExactly("jar", "local.jar", "");
    }

    private static void library(Path jar, String ga, String version) throws IOException {
        String[] c = ga.split(":");
        try (JarOutputStream out = new JarOutputStream(Files.newOutputStream(jar))) {
            out.putNextEntry(new ZipEntry("META-INF/maven/" + c[0] + "/" + c[1] + "/pom.properties"));
            out.write(("groupId=" + c[0] + "\nartifactId=" + c[1] + "\nversion=" + version + "\n")
                    .getBytes(StandardCharsets.UTF_8));
        }
    }
}
