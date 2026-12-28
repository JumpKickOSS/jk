// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.transform;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.plugin.testing.FakeBuildIo;
import java.io.File;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The step's body over the shared engine fake and a real run of {@link StubTransformer}. */
class TransformStepTest {

    @Test
    void the_tool_changes_a_copy_and_the_compilers_classes_stay_as_they_were(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = module(tmp);
        Path out = tmp.resolve("scratch/classes");
        FakeBuildIo.write(out.resolve("stale.class"), "of an earlier run");

        run(
                io,
                Map.of(
                        "inputs", List.of("conf/rules.txt"),
                        "jvm-args", List.of("-Dweave=${classes}"),
                        "env", Map.of("WEAVE", "on"),
                        "args", List.of("${in}", "${module.dir}/x", "${classes}", "${name}")));

        Path work = tmp.resolve("scratch/.jk-work").toAbsolutePath();
        String classes = work.resolve("target/classes").toString();
        assertThat(out.resolve("a/Kept.class")).hasContent("changed");
        assertThat(out.resolve("a/Added.class")).hasContent("added");
        assertThat(out.resolve("app.properties")).hasContent("k=v");
        assertThat(out.resolve("stale.class")).doesNotExist();
        assertThat(tmp.resolve("classes/a/Kept.class")).hasContent("javac");
        assertThat(tmp.resolve("classes/a/Added.class")).doesNotExist();
        assertThat(Files.readAllLines(out.resolve("argv.txt")))
                .containsExactly(work.resolve("conf/rules.txt").toString(), work + "/x", classes, "${name}");
        assertThat(out.resolve("property.txt")).hasContent(classes);
        assertThat(out.resolve("env.txt")).hasContent("on");
        assertThat(out.resolve("rules.txt")).hasContent("true");
        assertThat(out.resolve("other.txt")).as("a file no input names").hasContent("false");
        assertThat(work).doesNotExist();
        assertThat(io.labels()).containsExactly("weave (" + StubTransformer.class.getName() + ")");
    }

    @Test
    void the_modules_class_path_follows_the_tool_with_its_classes_first(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = module(tmp);
        Path lib = io.entry("lib-1.jar", "org.lib", "lib", "1");

        run(io, Map.of("classpath", "runtime", "args", List.of("--path=${classpath}")));

        String classes =
                tmp.resolve("scratch/.jk-work/target/classes").toAbsolutePath().toString();
        Path out = tmp.resolve("scratch/classes");
        assertThat(out.resolve("classpath.txt"))
                .content()
                .startsWith(tmp.resolve("weaver-1.jar").toString())
                .endsWith(File.pathSeparator + classes + File.pathSeparator + lib);
        assertThat(out.resolve("argv.txt")).hasContent("--path=" + classes + File.pathSeparator + lib);
    }

    @Test
    void the_class_path_asked_of_a_step_that_has_none_is_refused(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = module(tmp);
        assertThatThrownBy(() -> run(io, Map.of("args", List.of("${classpath}"))))
                .hasMessageContaining("[java.transform.weave] ${classpath}")
                .hasMessageContaining("set classpath = \"compile\"");
    }

    @Test
    void a_tool_that_throws_is_located_in_the_modules_source(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = module(tmp);
        FakeBuildIo.write(tmp.resolve("src/main/java/a/Writer.java"), "package a;");

        assertThatThrownBy(() -> run(io, Map.of("args", List.of("--throw"))))
                .hasMessageContaining("StubTransformer failed (exit 1): java.lang.IllegalStateException: no pool class")
                .hasMessageContaining("at org.lib.Pool.find(Pool.java:9)");
        assertThat(io.diagnostics())
                .containsExactly(
                        "error: src/main/java/a/Writer.java:3: java.lang.IllegalStateException: no pool class");
        assertThat(tmp.resolve("scratch/classes")).doesNotExist();
    }

    @Test
    void a_file_the_tool_names_in_its_folder_is_the_modules(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = module(tmp);
        run(io, Map.of("inputs", List.of("conf/*.txt"), "args", List.of("--at")));
        assertThat(io.diagnostics()).containsExactly("warning: conf/rules.txt:4: rule is odd");
        assertThat(tmp.resolve("scratch/classes/other.txt")).hasContent("true");
    }

    @Test
    void a_tool_that_leaves_no_classes_and_an_input_that_is_not_there_fail_the_step(@TempDir Path tmp)
            throws Exception {
        FakeBuildIo io = module(tmp);
        Files.delete(tmp.resolve("classes/app.properties"));
        assertThatThrownBy(() -> run(io, Map.of("args", List.of("--remove"))))
                .hasMessageContaining("removed the classes directory");
        assertThatThrownBy(() -> run(io, Map.of("inputs", List.of("tz/**"))))
                .hasMessageContaining("[java.transform.weave] inputs \"tz/**\" matches no file");
    }

    private static FakeBuildIo module(Path tmp) throws Exception {
        FakeBuildIo.write(tmp.resolve("classes/a/Kept.class"), "javac");
        FakeBuildIo.write(tmp.resolve("classes/app.properties"), "k=v");
        FakeBuildIo.write(tmp.resolve("conf/rules.txt"), "r");
        FakeBuildIo.write(tmp.resolve("conf/other.txt"), "o");
        return new FakeBuildIo(tmp, "transform").extra("weave", weaver(tmp.resolve("weaver-1.jar")));
    }

    /** The tool's jar: its one class. */
    private static Path weaver(Path jar) throws Exception {
        String entry = StubTransformer.class.getName().replace('.', '/') + ".class";
        try (JarOutputStream out = new JarOutputStream(Files.newOutputStream(jar));
                InputStream in =
                        requireNonNull(StubTransformer.class.getClassLoader().getResourceAsStream(entry))) {
            out.putNextEntry(new JarEntry(entry));
            in.transferTo(out);
            out.closeEntry();
        }
        return jar;
    }

    private static void run(FakeBuildIo io, Map<String, Object> values) throws Exception {
        Map<String, Object> all = new HashMap<>(values);
        all.put("tool", "org.acme:weaver:1");
        all.put("main", StubTransformer.class.getName());
        TransformStep.run(io, TransformEntry.fromConfig("weave", all));
    }
}
