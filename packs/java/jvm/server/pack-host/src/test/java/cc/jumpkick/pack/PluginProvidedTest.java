// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.plugin.manifest.PluginContributions.Provided;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A plugin's provided jars ({@code [[contribute.provided-classpath]]}, IntelliJ's): each scope
 * reaches its classpaths (compile-only the two compiles, test the test compile and the test JVMs,
 * test-runtime the test JVMs alone, compile all three), globbed out of a tool's directory in path
 * order, one keyed input per tool, never twice.
 */
class PluginProvidedTest {

    @TempDir
    Path tmp;

    @Test
    void eachScopeReachesItsClasspaths() throws IOException {
        Path ide = tmp.resolve("ide");
        Path util = touch(ide.resolve("lib/util.jar"));
        Path app = touch(ide.resolve("lib/app.jar"));
        Path module = touch(ide.resolve("lib/modules/editor.jar"));
        touch(ide.resolve("lib/readme.txt"));
        Path libs = tmp.resolve("libs");
        Path ideImpl = touch(libs.resolve("ide-impl.jar"));
        Path framework = touch(tmp.resolve("test-framework.jar"));
        Path annotations = touch(tmp.resolve("annotations.jar"));
        List<Provided> entries = List.of(
                new Provided("intellij-ide", List.of("lib/*.jar", "lib/modules/*.jar"), true, false, true),
                new Provided("intellij-libraries", List.of("*.jar"), false, true, false),
                new Provided("intellij-test-framework", List.of(), true, false, false),
                new Provided("annotations", List.of(), false, false, false));
        PluginProvided.Jars jars = PluginProvided.split(
                entries,
                Map.of(
                        "intellij-ide", ide,
                        "intellij-libraries", libs,
                        "intellij-test-framework", framework,
                        "annotations", annotations),
                "sort-lines");
        assertThat(jars.compile().paths()).containsExactly(ideImpl.toString(), annotations.toString());
        assertThat(jars.testCompile().paths())
                .containsExactly(ideImpl.toString(), framework.toString(), annotations.toString());
        assertThat(jars.testRuntime().paths())
                .containsExactly(
                        app.toString(),
                        util.toString(),
                        module.toString(),
                        framework.toString(),
                        annotations.toString());
        assertThat(jars.testRuntime().inputs()).hasSize(3);
        assertThat(jars.compile().spec()).hasSize(2);
        assertThat(PluginProvided.Lane.NONE.spec()).isNull();
    }

    @Test
    void aCompileAheadOfJavacIsKeyedOnTheProvidedToolsToo() {
        Object classpath = J.obj("role", "classpath", "package", "org.example:a:1");
        Object provided = J.obj("role", PluginProvided.ROLE, "name", "intellij-libraries", "digest", "sha256:ab");
        Object processor = J.obj("role", "processorpath", "package", "org.example:p:1");
        Object source = J.obj("role", "source", "glob", "src/main/java/**/*.java");
        List<Object> javac = List.of(source, classpath, processor, provided);
        assertThat(Langs.classpathOf(javac)).containsExactly(classpath, provided);
    }

    @Test
    void aToolThatDidNotResolveIsNamed() {
        assertThatThrownBy(() -> PluginProvided.split(
                        List.of(new Provided("intellij-ide", List.of(), true)), Map.of(), "sort-lines"))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("`intellij-ide`")
                .hasMessageContaining("sort-lines");
    }

    /** IntelliJ's test framework registers a launcher session listener: the launcher then loads beside it. */
    @Test
    void aJarThatPlugsIntoTheLauncherIsSeen() throws IOException {
        Path framework =
                jar("test-framework.jar", "META-INF/services/org.junit.platform.launcher.LauncherSessionListener");
        Path plain = jar("util.jar", "META-INF/services/java.nio.file.spi.FileSystemProvider");
        assertThat(PluginProvided.plugsIntoLauncher(new PluginProvided.Lane(List.of(), List.of(plain.toString()))))
                .isFalse();
        assertThat(PluginProvided.plugsIntoLauncher(
                        new PluginProvided.Lane(List.of(), List.of(plain.toString(), framework.toString()))))
                .isTrue();
        assertThat(PluginProvided.plugsIntoLauncher(PluginProvided.Lane.NONE)).isFalse();
    }

    private Path jar(String name, String entry) throws IOException {
        Path jar = tmp.resolve(name);
        try (OutputStream o = Files.newOutputStream(jar);
                JarOutputStream j = new JarOutputStream(o)) {
            j.putNextEntry(new JarEntry(entry));
            j.write("x.Impl\n".getBytes(StandardCharsets.UTF_8));
            j.closeEntry();
        }
        return jar;
    }

    private static Path touch(Path p) throws IOException {
        Files.createDirectories(p.getParent());
        Files.writeString(p, p.getFileName().toString());
        return p;
    }
}
