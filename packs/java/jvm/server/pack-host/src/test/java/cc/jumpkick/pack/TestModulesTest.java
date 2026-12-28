// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.jar.Attributes;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import java.util.jar.Manifest;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Tests that declare a module run as it (gson's {@code test-jpms}): the test classes and the
 * modules they require, transitively, on the module path; the rest on the class path.
 */
class TestModulesTest {

    @TempDir
    Path tmp;

    @Test
    void tests_without_a_descriptor_stay_on_the_class_path() throws IOException {
        Path tests = Files.createDirectories(tmp.resolve("test-classes"));
        Path lib = moduleJar("lib", "module lib { exports lib; }", "lib");
        assertThat(TestModules.of(tests, List.of(tests.toString(), lib.toString())))
                .isNull();
    }

    @Test
    void a_test_module_and_what_it_requires_go_on_the_module_path() throws IOException {
        // gson's: the explicit module its jar's versioned descriptor names, requires static
        // annotations left out; junit and truth automatic by their manifests; guava, which only
        // truth uses, and a plain classes tree stay on the class path.
        Path ann = automaticJar("ann.jar", "ann");
        Path lib = moduleJar(
                "com.google.gson", "module com.google.gson { requires static ann; exports lib; }", "lib", ann);
        Path junit = automaticJar("junit-4.13.2.jar", "junit");
        Path truth = automaticJar("truth-1.4.jar", "truth");
        Path guava = automaticJar("guava-33.jar", "com.google.common");
        Path plain = Files.createDirectories(tmp.resolve("classes"));
        Path tests = compiledModule(
                "test-classes",
                "module tests { requires com.google.gson; requires junit; requires truth; }",
                lib,
                junit,
                truth);
        List<String> cp = List.of(
                tests.toString(),
                plain.toString(),
                lib.toString(),
                ann.toString(),
                junit.toString(),
                truth.toString(),
                guava.toString());

        TestModules.Launch launch = TestModules.of(tests, cp);

        assertThat(launch).isNotNull();
        assertThat(launch.module()).isEqualTo("tests");
        assertThat(launch.modulePath())
                .containsExactly(tests.toString(), lib.toString(), junit.toString(), truth.toString());
        assertThat(launch.classPath()).containsExactly(plain.toString(), ann.toString(), guava.toString());
        assertThat(launch.exports())
                .as("no JUnit module on the module path, nothing to export")
                .isEmpty();
    }

    /** junit-pioneer: src/main and src/test each declare the module, and the tests see main's classes. */
    @Test
    void tests_that_declare_the_main_module_again_are_patched_with_its_classes() throws IOException {
        Path lib = automaticJar("junit-4.13.2.jar", "junit");
        Path main = compiledModule("classes", "module org.ex {}");
        Path jackson = automaticJar("jackson.jar", "jackson");
        Path tests = compiledModule(
                "test-classes", "module org.ex { requires junit; requires static jackson; }", lib, jackson);
        List<String> cp = List.of(tests.toString(), main.toString(), lib.toString(), jackson.toString());

        TestModules.Launch launch = TestModules.of(tests, cp);
        assertThat(launch).isNotNull();
        assertThat(launch.modulePath()).containsExactly(tests.toString(), lib.toString(), jackson.toString());
        assertThat(launch.classPath())
                .as("for the resources of packages the module does not open")
                .containsExactly(tests.toString(), main.toString());
        assertThat(TestModules.launchArgs(cp))
                .containsSequence("--add-modules", "ALL-MODULE-PATH")
                .containsSequence("--patch-module", "org.ex=" + main);

        Path descriptor = tmp.resolve("src-test-classes/module-info.java");
        assertThat(TestModules.patched(List.of("-parameters"), List.of(descriptor), List.of(main, lib)))
                .containsExactly("-parameters", "--patch-module", "org.ex=" + main);
        assertThat(TestModules.patched(List.of("-parameters"), List.of(descriptor), List.of(lib)))
                .containsExactly("-parameters");
    }

    @Test
    void the_sources_descriptor_says_whether_the_tests_are_a_module() throws IOException {
        Path root = Files.createDirectories(tmp.resolve("src/test/java"));
        assertThat(TestModules.declared(root)).isFalse();
        Files.writeString(root.resolve("module-info.java"), "module tests {}");
        assertThat(TestModules.declared(root)).isTrue();
    }

    /** A jar holding the compiled descriptor {@code source} and package {@code pkg}'s one class. */
    private Path moduleJar(String name, String source, String pkg, Path... modulePath) throws IOException {
        Path src = Files.createDirectories(tmp.resolve("src-" + name));
        Files.writeString(src.resolve("module-info.java"), source);
        Files.createDirectories(src.resolve(pkg));
        Files.writeString(src.resolve(pkg).resolve("A.java"), "package " + pkg + "; public class A {}");
        Path out = Files.createDirectories(tmp.resolve("out-" + name));
        javac(
                out,
                List.of(modulePath),
                src.resolve("module-info.java"),
                src.resolve(pkg).resolve("A.java"));
        Path jar = tmp.resolve(name + ".jar");
        try (JarOutputStream j = new JarOutputStream(Files.newOutputStream(jar))) {
            add(j, "module-info.class", out.resolve("module-info.class"));
            add(j, pkg + "/A.class", out.resolve(pkg).resolve("A.class"));
        }
        return jar;
    }

    private Path automaticJar(String file, String moduleName) throws IOException {
        Manifest mf = new Manifest();
        mf.getMainAttributes().put(Attributes.Name.MANIFEST_VERSION, "1.0");
        mf.getMainAttributes().putValue("Automatic-Module-Name", moduleName);
        Path jar = tmp.resolve(file);
        try (OutputStream o = Files.newOutputStream(jar);
                JarOutputStream j = new JarOutputStream(o, mf)) {
            j.putNextEntry(new JarEntry(moduleName.replace('.', '/') + "/"));
            j.closeEntry();
        }
        return jar;
    }

    private Path compiledModule(String dir, String source, Path... modulePath) throws IOException {
        Path src = Files.createDirectories(tmp.resolve("src-" + dir));
        Files.writeString(src.resolve("module-info.java"), source);
        Path out = Files.createDirectories(tmp.resolve(dir));
        javac(out, List.of(modulePath), src.resolve("module-info.java"));
        return out;
    }

    private static void javac(Path out, List<Path> modulePath, Path... sources) {
        List<String> args = new ArrayList<>(List.of("-d", out.toString()));
        if (!modulePath.isEmpty()) {
            args.add("--module-path");
            args.add(String.join(
                    File.pathSeparator, modulePath.stream().map(Path::toString).toList()));
        }
        for (Path s : sources) args.add(s.toString());
        int exit = ToolProvider.getSystemJavaCompiler().run(null, null, null, args.toArray(String[]::new));
        assertThat(exit).as("javac %s", args).isZero();
    }

    private static void add(JarOutputStream j, String name, Path file) throws IOException {
        j.putNextEntry(new JarEntry(name));
        Files.copy(file, j);
        j.closeEntry();
    }
}
