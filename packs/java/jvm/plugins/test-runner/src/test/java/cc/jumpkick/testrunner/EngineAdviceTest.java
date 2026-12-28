// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.ByteArrayOutputStream;
import java.io.DataOutputStream;
import java.io.IOException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;

/** Test classes no engine runs are said with the {@code jk add} their framework needs. */
class EngineAdviceTest {

    static Stream<Arguments> frameworks() {
        return Stream.of(
                Arguments.of("JUnit 4", "java/lang/Object", "Lorg/junit/Test;", "junit:junit"),
                Arguments.of("JUnit 4", "java/lang/Object", "Lorg/junit/runner/RunWith;", "junit:junit"),
                Arguments.of("JUnit 4", "junit/framework/TestCase", null, "junit:junit"),
                Arguments.of("TestNG", "java/lang/Object", "Lorg/testng/annotations/Test;", "org.testng:testng"),
                Arguments.of("Spock", "spock/lang/Specification", null, "org.spockframework:spock-core"),
                Arguments.of("Kotest", "io/kotest/core/spec/style/FunSpec", null, "io.kotest:kotest-runner-junit5"),
                Arguments.of(
                        "Jupiter",
                        "java/lang/Object",
                        "Lorg/junit/jupiter/api/Test;",
                        "org.junit.jupiter:junit-jupiter"));
    }

    @ParameterizedTest
    @MethodSource("frameworks")
    void the_command_names_the_framework_of_the_classes(
            String framework, String superName, @Nullable String word, String add, @TempDir Path root)
            throws IOException {
        write(root, "a/OneTest", superName, word);
        write(root, "a/TwoTest", superName, word);
        List<String> classes = List.of("a.OneTest", "a.TwoTest");
        try (URLClassLoader bare = new URLClassLoader(new URL[0], ClassLoader.getPlatformClassLoader())) {
            assertThat(EngineAdvice.lines(root, classes, bare))
                    .isEqualTo("\n  " + framework + " (a.OneTest, a.TwoTest): jk add " + add + " --test");
            assertThat(EngineAdvice.commands(root, classes, bare)).isEqualTo("jk add " + add + " --test");
        }
    }

    @Test
    void each_framework_has_its_line_and_a_class_that_says_none_has_the_last(@TempDir Path root) throws IOException {
        write(root, "a/OldTest", "java/lang/Object", "Lorg/junit/Test;");
        write(root, "a/NgTest", "java/lang/Object", "Lorg/testng/annotations/Test;");
        write(root, "a/OwnTest", "java/lang/Object", "Lorg/junit/platform/commons/annotation/Testable;");
        try (URLClassLoader bare = new URLClassLoader(new URL[0], ClassLoader.getPlatformClassLoader())) {
            assertThat(EngineAdvice.lines(root, List.of("a.OldTest", "a.NgTest", "a.OwnTest"), bare))
                    .isEqualTo("\n  JUnit 4 (a.OldTest): jk add junit:junit --test"
                            + "\n  TestNG (a.NgTest): jk add org.testng:testng --test"
                            + "\n  a.OwnTest: add the engine of the framework to [java.test-dependencies]");
        }
    }

    /** An engine that is there and found nothing is not what is missing. */
    @Test
    void a_framework_whose_engine_is_registered_has_no_command(@TempDir Path root) throws IOException {
        write(root, "a/NewTest", "java/lang/Object", "Lorg/junit/jupiter/api/Test;");
        assertThat(EngineAdvice.commands(root, List.of("a.NewTest"), EngineAdviceTest.class.getClassLoader()))
                .isNull();
    }

    @Test
    void the_version_is_the_one_in_the_name_of_the_jar() {
        assertThat(EngineAdvice.jarVersion(
                        "jar:file:/s/kotest-framework-api-jvm-5.9.1.jar!/io/kotest/core/spec/Spec.class"))
                .isEqualTo("5.9.1");
        assertThat(EngineAdvice.jarVersion(
                        "jar:file:/s/kotest-framework-engine-jvm-6.0.0.M4.jar!/io/kotest/core/spec/Spec.class"))
                .isEqualTo("6.0.0.M4");
        assertThat(EngineAdvice.jarVersion("file:/s/classes/io/kotest/core/spec/Spec.class"))
                .isNull();
        assertThat(EngineAdvice.jarVersion("null")).isNull();
    }

    /** A class file with a constant pool and no members: {@code word} stands in it as an annotation's type does. */
    private static void write(Path root, String name, String superName, @Nullable String word) throws IOException {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        DataOutputStream out = new DataOutputStream(bytes);
        out.writeInt(0xCAFEBABE);
        out.writeShort(0);
        out.writeShort(61);
        out.writeShort(6);
        out.writeByte(1);
        out.writeUTF(name);
        out.writeByte(7);
        out.writeShort(1);
        out.writeByte(1);
        out.writeUTF(superName);
        out.writeByte(7);
        out.writeShort(3);
        out.writeByte(1);
        out.writeUTF(word == null ? "unused" : word);
        out.writeShort(1);
        out.writeShort(2);
        out.writeShort(4);
        for (int i = 0; i < 4; i++) out.writeShort(0);
        Path file = root.resolve(name + ".class");
        Files.createDirectories(file.getParent());
        Files.write(file, bytes.toByteArray());
    }
}
