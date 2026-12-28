// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import java.util.stream.Stream;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A dependency whose jar carries its sources beside its classes (a GWT library, a sources jar on the
 * class path) is a dependency: javac reads its classes, never compiles its sources, however new they
 * are. Without a source path javac searches the class path for sources and puts what it compiled
 * into the module's own output.
 */
class SourcesOnTheClassPathTest {

    @TempDir
    Path dir;

    /** {@code x.D}, whose source is newer than its class and does not compile. */
    private Path dep;

    @BeforeEach
    void aJarWithSources() throws Exception {
        Path src = write("dep-src/x/D.java", "package x; public class D { public static int v() { return 1; } }");
        Path classes = Files.createDirectories(dir.resolve("dep-classes"));
        assertThat(ToolProvider.getSystemJavaCompiler()
                        .run(null, null, null, "-nowarn", "--release", "17", "-d", classes.toString(), src.toString()))
                .isZero();
        dep = dir.resolve("dep.jar");
        try (OutputStream out = Files.newOutputStream(dep);
                JarOutputStream jar = new JarOutputStream(out)) {
            entry(jar, "x/D.class", Files.readAllBytes(classes.resolve("x/D.class")), "2020-01-01T00:00:00Z");
            entry(jar, "x/D.java", "package x; public class D { gwt only }".getBytes(), "2021-01-01T00:00:00Z");
        }
    }

    @Test
    void a_module_on_the_class_path_compiles_none_of_them() throws Exception {
        Path a = write("src/a/A.java", "package a; public class A { int q = x.D.v(); }");

        assertCompiles(List.of(a), List.of(), "a/A.class");
    }

    @Test
    void a_module_with_processors_compiles_none_of_them() throws Exception {
        Path a = write("src/a/A.java", "package a; public class A { int q = x.D.v(); }");

        assertCompiles(List.of(a), List.of("-proc:full"), "a/A.class");
    }

    @Test
    void a_named_module_that_reads_the_class_path_compiles_none_of_them() throws Exception {
        Path info = write("src/module-info.java", "module m { }");
        Path a = write("src/a/A.java", "package a; public class A { int q = x.D.v(); }");

        assertCompiles(List.of(info, a), List.of("--add-reads", "m=ALL-UNNAMED"), "a/A.class", "module-info.class");
    }

    @Test
    void tests_patched_into_a_named_module_compile_none_of_them() throws Exception {
        Path info = write("main/module-info.java", "module m { exports a; }");
        Path a = write("main/a/A.java", "package a; public class A { }");
        Path main = Files.createDirectories(dir.resolve("main-classes"));
        assertThat(compile(List.of(info, a), List.of(), main, List.of()).success())
                .isTrue();
        Path test = write("test/a/ATest.java", "package a; class ATest extends A { int q = x.D.v(); }");

        Path out = dir.resolve("classes");
        ZincJavaCompiler.Result r = compile(
                List.of(test),
                List.of(main, dep),
                out,
                List.of("--patch-module", "m=" + dir.resolve("test"), "--add-reads", "m=ALL-UNNAMED"));

        assertThat(r.success()).as("%s", r.diagnostics()).isTrue();
        assertThat(classesIn(out)).containsExactly("a/ATest.class");
    }

    /** The source path a project names itself is searched, and is not the next module's. */
    @Test
    void a_source_path_the_options_name_is_that_compiles_alone() throws Exception {
        write("more/y/Y.java", "package y; public class Y { }");
        Path a = write("src/a/A.java", "package a; public class A { y.Y y; }");
        String more = dir.resolve("more").toString();

        ZincJavaCompiler.Result with =
                compile(List.of(a), List.of(), dir.resolve("with"), List.of("-sourcepath", more));
        ZincJavaCompiler.Result without = compile(List.of(a), List.of(), dir.resolve("without"), List.of());

        assertThat(with.success()).as("%s", with.diagnostics()).isTrue();
        assertThat(without.success()).isFalse();
    }

    private void assertCompiles(List<Path> sources, List<String> extra, String... made) throws Exception {
        Path out = dir.resolve("classes");
        ZincJavaCompiler.Result r = compile(sources, List.of(dep), out, extra);

        assertThat(r.success()).as("%s", r.diagnostics()).isTrue();
        assertThat(classesIn(out)).containsExactlyInAnyOrder(made);
    }

    private ZincJavaCompiler.Result compile(List<Path> sources, List<Path> classpath, Path out, List<String> extra) {
        return ZincJavaCompiler.compileJava(new JavaCompileJob(
                sources,
                classpath,
                out,
                out.resolveSibling(out.getFileName() + "-work"),
                out.resolveSibling(out.getFileName() + "-gen"),
                17,
                extra,
                List.of()));
    }

    private static List<String> classesIn(Path out) throws IOException {
        List<String> names = new ArrayList<>();
        try (Stream<Path> files = Files.walk(out)) {
            files.filter(Files::isRegularFile)
                    .forEach(f -> names.add(out.relativize(f).toString().replace('\\', '/')));
        }
        names.removeIf(n -> !n.endsWith(".class"));
        return names;
    }

    private static void entry(JarOutputStream jar, String name, byte[] bytes, String modified) throws IOException {
        JarEntry entry = new JarEntry(name);
        entry.setLastModifiedTime(FileTime.from(Instant.parse(modified)));
        jar.putNextEntry(entry);
        jar.write(bytes);
        jar.closeEntry();
    }

    private Path write(String rel, String body) throws IOException {
        Path file = dir.resolve(rel);
        Files.createDirectories(file.getParent());
        return Files.writeString(file, body);
    }
}
