// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.jar.Attributes;
import java.util.jar.JarEntry;
import java.util.jar.JarFile;
import java.util.jar.JarOutputStream;
import java.util.jar.Manifest;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What the worker makes of a program for its image. */
class ImageOpsTest {

    private static final Map<String, Object> UNSHIPPED = J.obj("Jar-Type", List.of("development-tool"));

    @TempDir
    Path dir;

    /**
     * A class two jars hold comes from the first of them, in the image as in the tests: the order is
     * written in the jar, never left to a directory's listing as {@code libs/*} leaves it.
     */
    @Test
    void theProgramsJarNamesTheRuntimeJarsInTheirResolvedOrder() throws Exception {
        List<Object> entries = List.of(entry("e0", "z-1.jar"), entry("e1", "a-1.jar"), entry("e2", "m-1.jar"));
        Path jar = jar("in.jar", null, "a.txt");
        run(
                J.obj("op", ImageOps.OP_JAR, "mainClass", "demo.Main", "entries", entries),
                List.of(input("jar", "jar", jar)),
                "jar",
                dir.resolve("shop.jar"));
        assertThat(attribute(dir.resolve("shop.jar"), Attributes.Name.CLASS_PATH))
                .isEqualTo("libs/z-1.jar libs/a-1.jar libs/m-1.jar");
        assertThat(attribute(dir.resolve("shop.jar"), Attributes.Name.MAIN_CLASS))
                .isEqualTo("demo.Main");
    }

    /** A framework's development jars are neither in the image nor on the program's class path. */
    @Test
    void whatAJarsManifestKeepsOutIsLeftOutOfBoth() throws Exception {
        Path classes = Files.createDirectories(dir.resolve("classes"));
        Files.writeString(classes.resolve("app.properties"), "x=1");
        Map<String, Object> release = entry("e0", "lib-1.jar");
        release.put("part", Images.RELEASED);
        Map<String, Object> sibling = entry("e2", "core-1-SNAPSHOT.jar");
        sibling.put("part", Images.MOVING);
        List<Object> entries = List.of(release, entry("e1", "dev-1.jar"), sibling);
        List<Object> inputs = new ArrayList<>(List.of(
                input("lib", "e0", jar("0", null, "a")),
                input("lib", "e1", jar("1", "development-tool", "b")),
                input("lib", "e2", jar("2", null, "c"))));
        Path libs = dir.resolve("sorted");
        run(J.obj("op", ImageOps.OP_LIBS, "entries", entries, Unshipped.SPEC, UNSHIPPED), inputs, "libs", libs);
        assertThat(libs.resolve("libs")).isDirectoryContaining(p -> p.endsWith("lib-1.jar"));
        assertThat(libs.resolve("snapshots")).isDirectoryContaining(p -> p.endsWith("core-1-SNAPSHOT.jar"));
        assertThat(dir.resolve("sorted").resolve("snapshots").resolve("dev-1.jar"))
                .doesNotExist();

        inputs.add(input("classes", "classes", classes));
        Path made = dir.resolve("shop.jar");
        run(
                J.obj(
                        "op",
                        ImageOps.OP_JAR,
                        "mainClass",
                        "demo.Main",
                        "attributes",
                        J.obj("Implementation-Version", "1.2"),
                        "entries",
                        entries,
                        Unshipped.SPEC,
                        UNSHIPPED),
                inputs,
                "jar",
                made);
        assertThat(attribute(made, Attributes.Name.CLASS_PATH)).isEqualTo("libs/lib-1.jar libs/core-1-SNAPSHOT.jar");
        assertThat(attribute(made, Attributes.Name.IMPLEMENTATION_VERSION)).isEqualTo("1.2");
    }

    /** Two artifacts of one file name both ship, the second told apart by its group. */
    @Test
    void twoJarsOfOneNameAreTwoFiles() {
        assertThat(Images.named(List.of(
                                shipped("com.a", "util-1.jar"),
                                shipped("com.b", "util-1.jar"),
                                shipped("com.b", "util-1.jar"),
                                shipped("com.c", "other-1.jar")))
                        .stream()
                        .map(Bundles.Entry::file))
                .containsExactly("util-1.jar", "com.b.util-1.jar", "2.com.b.util-1.jar", "other-1.jar");
    }

    @Test
    void theJvmsFlagsAreSplitAtWhiteSpace() {
        assertThat(Images.javaOpts(J.obj("JAVA_OPTS", "  -Xmx64m\t-XX:+UseSerialGC ")))
                .containsExactly("-Xmx64m", "-XX:+UseSerialGC");
        assertThat(Images.javaOpts(J.obj("JAVA_OPTS", " "))).isEmpty();
        assertThat(Images.javaOpts(J.obj())).isEmpty();
    }

    private static Bundles.Entry shipped(String group, String file) {
        return new Bundles.Entry(J.obj(), "e", file, group, "util", "1");
    }

    private static Map<String, Object> entry(String name, String file) {
        return J.obj("name", name, "file", file);
    }

    private static Map<String, Object> input(String role, String name, Path path) {
        return J.obj("role", role, "name", name, "path", path.toString());
    }

    private void run(Map<String, Object> spec, List<Object> inputs, String output, Path out) throws Exception {
        PackWorkerMain.Exec x = new PackWorkerMain.Exec(
                new Rpc(
                        InputStream.nullInputStream(),
                        new ByteArrayOutputStream(),
                        new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8)),
                "e1",
                J.obj("inputs", inputs, "outputs", List.of(J.obj("name", output, "path", out.toString()))));
        assertThat(ImageOps.run(x, J.str(spec, "op", ""), spec).status()).isEqualTo("succeeded");
    }

    private Path jar(String name, @Nullable String type, String entry) throws Exception {
        Manifest manifest = new Manifest();
        manifest.getMainAttributes().put(Attributes.Name.MANIFEST_VERSION, "1.0");
        manifest.getMainAttributes().put(Attributes.Name.MAIN_CLASS, "demo.Other");
        if (type != null) manifest.getMainAttributes().putValue("Jar-Type", type);
        Path jar = dir.resolve(name);
        try (JarOutputStream out = new JarOutputStream(Files.newOutputStream(jar), manifest)) {
            out.putNextEntry(new JarEntry(entry));
            out.closeEntry();
        }
        return jar;
    }

    private static @Nullable String attribute(Path jar, Attributes.Name name) throws Exception {
        try (JarFile f = new JarFile(jar.toFile())) {
            return f.getManifest().getMainAttributes().getValue(name);
        }
    }
}
