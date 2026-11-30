// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.runtime.PlannerCompile;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The processor-discovery rule: a compile with no declared processor path runs the processors its
 * compile classpath registers; a declared path is searched alone.
 */
class ClasspathProcessorsTest {

    @Test
    void discovers_jars_and_directories_that_register_a_processor(@TempDir Path tmp) throws IOException {
        Path processor = jar(tmp.resolve("lombok.jar"), true);
        Path library = jar(tmp.resolve("guava.jar"), false);
        Path sibling = Files.createDirectories(tmp.resolve("sibling-classes"));
        Files.createDirectories(sibling.resolve("META-INF/services"));
        Files.writeString(sibling.resolve(ClasspathProcessors.SERVICE), "com.example.Gen\n");
        Path plain = Files.createDirectories(tmp.resolve("plain-classes"));

        assertThat(ClasspathProcessors.discover(List.of(library, processor, plain, sibling, tmp.resolve("absent.jar"))))
                .containsExactly(processor, sibling);
    }

    @Test
    void the_discovered_path_is_the_whole_classpath_when_any_entry_registers(@TempDir Path tmp) throws IOException {
        Path core = jar(tmp.resolve("jmh-core.jar"), false);
        Path generator = jar(tmp.resolve("jmh-generator-annprocess.jar"), true);
        Path plain = Files.createDirectories(tmp.resolve("main-classes"));

        assertThat(ClasspathProcessors.discoveredPath(List.of(plain, generator, core)))
                .as("the generator's helpers in jmh-core ride along, in classpath order")
                .containsExactly(plain, generator, core);
        assertThat(ClasspathProcessors.discoveredPath(List.of(plain, core)))
                .as("no registration: no processor path")
                .isEmpty();
    }

    @Test
    void a_rewritten_jar_is_probed_again(@TempDir Path tmp) throws IOException {
        Path jar = jar(tmp.resolve("gen.jar"), false);
        assertThat(ClasspathProcessors.registersProcessor(jar)).isFalse();
        jar(jar, true);
        assertThat(ClasspathProcessors.registersProcessor(jar)).isTrue();
    }

    @Test
    void a_declared_processor_path_is_searched_alone(@TempDir Path tmp) throws IOException {
        Path lombok = jar(tmp.resolve("lombok.jar"), true);
        Path helper = jar(tmp.resolve("log4j-api.jar"), false);
        Path declared = jar(tmp.resolve("mapstruct-processor.jar"), true);

        assertThat(PlannerCompile.effectiveProcessorPath(List.of(), List.of(), List.of(helper, lombok)))
                .as("no declaration: the whole classpath is the processor path, as javac searches it")
                .containsExactly(helper, lombok);
        assertThat(PlannerCompile.effectiveProcessorPath(List.of(), List.of(), List.of(helper)))
                .as("a classpath registering no processor hands javac none")
                .isEmpty();
        assertThat(PlannerCompile.effectiveProcessorPath(List.of(declared), List.of(), List.of(helper, lombok)))
                .as("a declaration shadows the classpath's processors")
                .containsExactly(declared);
    }

    @Test
    void a_plugins_processors_join_whichever_path_the_module_has(@TempDir Path tmp) throws IOException {
        Path lombok = jar(tmp.resolve("lombok.jar"), true);
        Path helper = jar(tmp.resolve("log4j-api.jar"), false);
        Path declared = jar(tmp.resolve("mapstruct-processor.jar"), true);
        Path codegen = jar(tmp.resolve("helidon-codegen-apt.jar"), true);
        Path codegenHelper = jar(tmp.resolve("helidon-codegen.jar"), false);
        List<Path> contributed = List.of(codegen, codegenHelper);

        assertThat(PlannerCompile.effectiveProcessorPath(List.of(), contributed, List.of(helper)))
                .as("nothing declared or discovered: the plugin's processors alone")
                .containsExactly(codegen, codegenHelper);
        assertThat(PlannerCompile.effectiveProcessorPath(List.of(declared), contributed, List.of(helper, lombok)))
                .as("a declared path keeps its processors and gains the plugin's")
                .containsExactly(declared, codegen, codegenHelper);
        assertThat(PlannerCompile.effectiveProcessorPath(List.of(), contributed, List.of(helper, lombok)))
                .as("a contribution leaves discovery on: the classpath's processors still run")
                .containsExactly(helper, lombok, codegen, codegenHelper);
        assertThat(PlannerCompile.effectiveProcessorPath(List.of(codegen), contributed, List.of(helper)))
                .as("each jar once")
                .containsExactly(codegen, codegenHelper);
    }

    @Test
    void the_registered_processor_classes_are_read_from_a_jar_or_a_directory(@TempDir Path tmp) throws IOException {
        Path jar = jar(tmp.resolve("gen.jar"), true);
        Path dir = Files.createDirectories(tmp.resolve("classes"));
        Files.createDirectories(dir.resolve("META-INF/services"));
        Files.writeString(
                dir.resolve(ClasspathProcessors.SERVICE),
                "# the mapper\ncom.example.Mapper # trailing note\n\n  com.example.Validator  \n");

        assertThat(ClasspathProcessors.processorNames(jar)).containsExactly("com.example.Gen");
        assertThat(ClasspathProcessors.processorNames(dir))
                .containsExactly("com.example.Mapper", "com.example.Validator");
        assertThat(ClasspathProcessors.processorNames(jar(tmp.resolve("plain.jar"), false)))
                .isEmpty();
        assertThat(ClasspathProcessors.processorNames(tmp.resolve("absent.jar")))
                .isEmpty();
    }

    private static Path jar(Path file, boolean registersProcessor) throws IOException {
        try (OutputStream out = Files.newOutputStream(file);
                JarOutputStream jar = new JarOutputStream(out)) {
            jar.putNextEntry(new JarEntry("com/example/Marker.class"));
            jar.write(new byte[] {(byte) 0xCA, (byte) 0xFE, (byte) 0xBA, (byte) 0xBE});
            jar.closeEntry();
            if (registersProcessor) {
                jar.putNextEntry(new JarEntry(ClasspathProcessors.SERVICE));
                jar.write("com.example.Gen\n".getBytes(StandardCharsets.UTF_8));
                jar.closeEntry();
            }
        }
        return file;
    }
}
