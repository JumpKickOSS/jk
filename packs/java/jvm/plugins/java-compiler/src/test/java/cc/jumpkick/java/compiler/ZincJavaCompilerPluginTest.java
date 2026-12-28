// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** A javac plugin named in the options is found on the processor path and receives its options. */
class ZincJavaCompilerPluginTest {

    @Test
    void a_plugin_option_with_spaces_reaches_javac_as_one_argument(@TempDir Path dir) throws Exception {
        Path src = Files.createDirectories(dir.resolve("src"));
        Files.writeString(src.resolve("A.java"), "package a; public class A {}");
        Path record = dir.resolve("probe.txt");
        // javac's plugin syntax: one argument, whitespace-separated inside — the worker must not
        // split it, and javac must see the plugin on the processor path, where its jar lives.
        String option = "-Xplugin:" + ProbePlugin.NAME + " " + record + " -Xep:NullAway:ERROR alpha";

        ZincJavaCompiler.Result r = ZincJavaCompiler.compileJava(new JavaCompileJob(
                List.of(src.resolve("A.java")),
                List.of(),
                dir.resolve("classes"),
                dir.resolve("zinc-work"),
                null,
                25,
                List.of(option),
                probeProcessorPath(dir)));

        assertThat(r.success()).as(r.diagnostics().toString()).isTrue();
        assertThat(Files.readAllLines(record)).containsExactly("-Xep:NullAway:ERROR", "alpha");
    }

    /**
     * Error Prone's classes come from a kept loader, not one built per compile: the second compile on
     * the same path finds the plugin's class as the first left it, so the JIT's work on Error Prone,
     * and through it NullAway, is done once per loader. Any other plugin starts each compile anew:
     * what its static fields hold is not known. The plugin is compiled here, so no loader above the
     * processor path's can hand out its class (javac's own loader asks the application's first).
     */
    @ParameterizedTest
    @CsvSource({"ErrorProne, 2", "JkInitCount, 1"})
    void only_error_prones_classes_outlive_a_compile(String plugin, String second, @TempDir Path dir) throws Exception {
        List<Path> processorPath = initCountPlugin(dir.resolve("init-count"), plugin);
        Path record = dir.resolve("inits.txt");
        for (String name : List.of("A", "B")) {
            Path src = Files.createDirectories(dir.resolve("src-" + name));
            Files.writeString(src.resolve(name + ".java"), "package a; public class " + name + " {}");
            ZincJavaCompiler.Result r = ZincJavaCompiler.compileJava(new JavaCompileJob(
                    List.of(src.resolve(name + ".java")),
                    List.of(),
                    dir.resolve("classes-" + name),
                    dir.resolve("zinc-work-" + name),
                    null,
                    25,
                    List.of("-Xplugin:" + plugin + " " + record),
                    processorPath));
            assertThat(r.success()).as(r.diagnostics().toString()).isTrue();
        }
        assertThat(Files.readAllLines(record)).containsExactly("1", second);
    }

    /**
     * A plugin that counts, in a static field, the tasks it was initialised for and appends the
     * count to the file its option names, compiled into {@code root} with its service registration.
     */
    private static List<Path> initCountPlugin(Path root, String name) throws IOException {
        Path src = Files.createDirectories(root.resolveSibling("init-count-src").resolve("probe"));
        Files.writeString(src.resolve("InitCount.java"), """
                package probe;
                import java.nio.file.*;
                public final class InitCount implements com.sun.source.util.Plugin {
                    private static int inits;
                    public String getName() { return "NAME"; }
                    public void init(com.sun.source.util.JavacTask task, String... args) {
                        int n;
                        synchronized (InitCount.class) { n = ++inits; }
                        try {
                            Files.writeString(Path.of(args[0]), n + "\\n", StandardOpenOption.CREATE, StandardOpenOption.APPEND);
                        } catch (java.io.IOException e) {
                            throw new java.io.UncheckedIOException(e);
                        }
                    }
                }
                """.replace("NAME", name));
        ByteArrayOutputStream errors = new ByteArrayOutputStream();
        int rc = ToolProvider.getSystemJavaCompiler()
                .run(
                        null,
                        errors,
                        errors,
                        "-d",
                        root.toString(),
                        src.resolve("InitCount.java").toString());
        assertThat(rc).as("the plugin compiles: %s", errors).isZero();
        Path services = Files.createDirectories(root.resolve("META-INF/services"));
        Files.writeString(services.resolve("com.sun.source.util.Plugin"), "probe.InitCount\n");
        return List.of(root);
    }

    /** Its own processor path: {@code -processorpath} in the options keeps javac's own loader. */
    @Test
    void a_processor_path_the_options_name_keeps_javacs_own_loader() {
        assertThat(SharedProcessorPath.javacReadsPath(List.of("-Xlint:all"))).isTrue();
        assertThat(SharedProcessorPath.javacReadsPath(List.of("-processorpath", "x.jar")))
                .isFalse();
        assertThat(SharedProcessorPath.javacReadsPath(List.of("--processor-module-path", "m")))
                .isFalse();
        assertThat(SharedProcessorPath.javacReadsPath(List.of("-XDaccessInternalAPI")))
                .isFalse();
    }

    /**
     * A processor-path directory holding {@link ProbePlugin}'s class and its {@code META-INF/services}
     * registration, laid out the way its jar would be. Assembled from classpath resources, so it
     * does not depend on where the test harness put the compiled test classes.
     */
    private static List<Path> probeProcessorPath(Path dir) throws IOException {
        Path root = dir.resolve("probe-plugin");
        String classFile = ProbePlugin.class.getName().replace('.', '/') + ".class";
        try (InputStream in = ProbePlugin.class.getClassLoader().getResourceAsStream(classFile)) {
            assertThat(in)
                    .as("the probe's class bytes are on the test classpath")
                    .isNotNull();
            Path target = root.resolve(classFile);
            Files.createDirectories(target.getParent());
            Files.copy(in, target);
        }
        Path services = Files.createDirectories(root.resolve("META-INF/services"));
        Files.writeString(services.resolve("com.sun.source.util.Plugin"), ProbePlugin.class.getName() + "\n");
        return List.of(root);
    }
}
