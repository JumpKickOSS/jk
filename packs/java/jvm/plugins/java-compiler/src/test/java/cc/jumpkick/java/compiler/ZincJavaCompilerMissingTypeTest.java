// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import java.util.stream.Stream;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.api.io.TempDirDeletionStrategy;

/**
 * A library whose signatures name types no jar on the classpath has (the IntelliJ platform's test
 * framework names {@code com.intellij.rt.execution.junit.FileComparisonData}, of the IDE's launcher
 * jar): javac compiles against it, and the incremental analysis, which reflects over the library,
 * runs all the same. The library here names a missing type as a return type, a type argument, an
 * interface, a superclass and an exception.
 */
class ZincJavaCompilerMissingTypeTest {

    // The compiler keeps its file manager, and with it the library's jar, open for the next compile:
    // Windows refuses to delete the jar while it does.
    @TempDir(deletionStrategy = TempDirDeletionStrategy.IgnoreFailures.class)
    Path dir;

    private Path lib;
    private Path impl;
    private Path user;
    private Path other;

    @BeforeEach
    void project() throws IOException {
        library("package lib; public class GoneSuper {}", "package lib; public class Child extends GoneSuper {}");
        impl = write("src/a/Impl.java", "package a; public class Impl extends lib.Base { int value() { return 1; } }");
        user = write(
                "src/a/User.java",
                "package a; class User { Object o = new Object() { int v() { return (int) new Impl().value(); } }; }");
        other = write("src/a/Other.java", "package a; class Other { int n() { return 1; } }");
    }

    /** The library, its {@code Child} over a missing {@code GoneSuper}, both as given. */
    private void library(String goneSuperSource, String childSource) throws IOException {
        Path classes = dir.resolve("libclasses");
        Path gone = write("libsrc/lib/Gone.java", "package lib; public interface Gone {}");
        Path goneArg = write("libsrc/lib/GoneArg.java", "package lib; public interface GoneArg {}");
        Path goneSuper = write("libsrc/lib/GoneSuper.java", goneSuperSource);
        Path goneData = write("libsrc/lib/GoneData.java", "package lib; public interface GoneData {}");
        Path failure = write(
                "libsrc/lib/Failure.java",
                "package lib; public class Failure extends RuntimeException implements GoneData {}");
        Path child = write("libsrc/lib/Child.java", childSource);
        Path base = write("libsrc/lib/Base.java", """
                package lib;
                public abstract class Base {
                    public Gone[] gone() { return null; }
                    public java.util.List<GoneArg> args() { return null; }
                    public void check() throws Failure {}
                    public Child child() { return null; }
                }
                """);
        Files.createDirectories(classes);
        FixtureJavac.compile(classes, gone, goneArg, goneSuper, goneData, failure, child, base);
        lib = dir.resolve("lib.jar");
        try (JarOutputStream jar = new JarOutputStream(Files.newOutputStream(lib))) {
            for (String present : List.of("Failure", "Child", "Base")) {
                jar.putNextEntry(new JarEntry("lib/" + present + ".class"));
                jar.write(Files.readAllBytes(classes.resolve("lib/" + present + ".class")));
                jar.closeEntry();
            }
        }
    }

    @Test
    void an_edit_compiles_its_own_file_alone() throws IOException {
        ZincJavaCompiler.Result first = compile();

        assertThat(first.success()).as("diagnostics: %s", first.diagnostics()).isTrue();
        assertThat(first.diagnostics()).isEmpty();
        assertThat(first.compiledSources()).hasSize(3);
        assertThat(dir.resolve("work/zinc")).as("the analysis is kept").isRegularFile();

        ZincJavaCompiler.Result again = compile();
        assertThat(again.compiledSources()).as("nothing changed").isEmpty();
        assertThat(ZincJavaCompiler.planJava(job()).sources()).isEmpty();

        write("src/a/Other.java", "package a; class Other { int n() { return 2; } }");
        ZincJavaCompiler.Result edited = compile();
        assertThat(edited.success()).as("diagnostics: %s", edited.diagnostics()).isTrue();
        assertThat(edited.compiledSources()).containsExactly(other);
    }

    /** The class that extends the library's keeps its interface in the analysis: its users follow a change. */
    @Test
    void a_changed_signature_reaches_its_users() throws IOException {
        assertThat(compile().success()).isTrue();

        write("src/a/Impl.java", "package a; public class Impl extends lib.Base { long value() { return 1; } }");
        ZincJavaCompiler.Result edited = compile();

        assertThat(edited.success()).as("diagnostics: %s", edited.diagnostics()).isTrue();
        assertThat(edited.compiledSources()).containsExactlyInAnyOrder(impl, user);
    }

    /** What stands in for a missing type is the analysis's alone: a source that names the type fails. */
    @Test
    void a_source_that_names_the_missing_type_still_fails() throws IOException {
        assertThat(compile().success()).isTrue();

        write("src/a/Other.java", "package a; class Other { lib.Gone n() { return null; } }");
        ZincJavaCompiler.Result edited = compile();

        assertThat(edited.success()).isFalse();
        assertThat(edited.diagnostics())
                .anyMatch(d -> d.message().contains("lib.Gone") || d.message().contains("Gone"));
    }

    /** A type first missing in a later compile is stood in for then, and the compile stays incremental after it. */
    @Test
    void a_type_first_missing_later_is_stood_in_for_then() throws IOException {
        write("src/a/Impl.java", "package a; public class Impl { int value() { return 1; } }");
        assertThat(compile().success()).isTrue();
        assertThat(standIns()).isEmpty();

        write("src/a/Impl.java", "package a; public class Impl extends lib.Base { int value() { return 1; } }");
        ZincJavaCompiler.Result edited = compile();
        assertThat(edited.success()).as("diagnostics: %s", edited.diagnostics()).isTrue();
        assertThat(edited.compiledSources()).contains(impl).doesNotContain(other);
        assertThat(standIns()).isNotEmpty();

        assertThat(compile().compiledSources()).isEmpty();
    }

    /** A new version of the library uses a missing type as another kind of type: it is stood in for as that. */
    @Test
    void a_missing_interface_that_becomes_a_superclass_keeps_the_analysis() throws IOException {
        library(
                "package lib; public interface GoneSuper {}",
                "package lib; public class Child implements GoneSuper {}");
        assertThat(compile().success()).isTrue();

        library("package lib; public class GoneSuper {}", "package lib; public class Child extends GoneSuper {}");
        ZincJavaCompiler.Result upgraded = compile();

        assertThat(upgraded.success())
                .as("diagnostics: %s", upgraded.diagnostics())
                .isTrue();
        assertThat(upgraded.diagnostics()).isEmpty();
        assertThat(upgraded.compiledSources()).contains(impl);
        assertThat(compile().compiledSources()).isEmpty();
    }

    private List<Path> standIns() throws IOException {
        Path standIns = dir.resolve("work/missing-types");
        if (!Files.isDirectory(standIns)) return List.of();
        try (Stream<Path> files = Files.walk(standIns)) {
            return files.filter(Files::isRegularFile).toList();
        }
    }

    private JavaCompileJob job() {
        return new JavaCompileJob(
                List.of(impl, user, other),
                List.of(lib),
                dir.resolve("classes"),
                dir.resolve("work"),
                null,
                0,
                List.of(),
                List.of());
    }

    private ZincJavaCompiler.Result compile() {
        return ZincJavaCompiler.compileJava(job());
    }

    private Path write(String rel, String text) throws IOException {
        Path file = dir.resolve(rel);
        Files.createDirectories(file.getParent());
        return Files.writeString(file, text + "\n");
    }
}
