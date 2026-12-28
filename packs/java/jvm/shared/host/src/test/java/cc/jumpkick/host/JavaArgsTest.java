// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.nio.charset.Charset;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/** Argument files as a Western Windows' launchers read them: its code page is set for each case. */
class JavaArgsTest {

    private static final Charset ANSI = Charset.forName("windows-1252");
    private static final String INSIDE = "C:\\J\u00f6rg app\\a.jar";
    private static final String OUTSIDE = "C:\\\u65e5\u672c\\b.jar";

    private final String saved = System.getProperty("sun.jnu.encoding");

    @TempDir
    Path tmp;

    @BeforeEach
    void westernWindows() {
        System.setProperty("sun.jnu.encoding", "Cp1252");
    }

    @AfterEach
    void restore() {
        System.setProperty("sun.jnu.encoding", saved);
    }

    @ParameterizedTest
    @ValueSource(strings = {"/jdk/bin/java", "java.exe"})
    void java_reads_its_file_in_the_systems_encoding(String program) throws Exception {
        Path file = tmp.resolve("a.args");

        assertThat(JavaArgs.write(file, program, List.of("-cp", INSIDE))).containsExactly("@" + file.toAbsolutePath());

        assertThat(Files.readString(file, ANSI)).isEqualTo("\"-cp\"\n\"C:\\\\J\u00f6rg app\\\\a.jar\"\n");
    }

    /** No JDK's launcher asks Windows for paths past its limit; the prefix opens them all the same. */
    @Test
    void a_file_past_windows_path_limit_is_named_with_the_prefix_that_lifts_it() {
        String within = "C:\\" + "a".repeat(256);
        String past = within + "b";
        String share = "\\\\host\\" + "a".repeat(256);

        assertThat(JavaArgs.openable(within, true)).isEqualTo(within);
        assertThat(JavaArgs.openable(past, true)).isEqualTo("\\\\?\\" + past);
        assertThat(JavaArgs.openable("\\\\?\\" + past, true)).isEqualTo("\\\\?\\" + past);
        assertThat(JavaArgs.openable(share, true)).isEqualTo("\\\\?\\UNC\\host\\" + "a".repeat(256));
        assertThat(JavaArgs.openable("/" + past, false)).isEqualTo("/" + past);
    }

    /** On Windows the launcher itself says so: its file is past the limit there. */
    @Test
    void java_reads_a_file_in_a_deep_folder() throws Exception {
        restore();
        Path deep = tmp;
        while (deep.toString().length() < 280) deep = deep.resolve("d".repeat(40));
        Files.createDirectories(deep);
        String java = Path.of(System.getProperty("java.home"), "bin", "java").toString();
        List<String> command = new ArrayList<>(List.of(java));
        command.addAll(JavaArgs.write(deep.resolve("java.args"), java, List.of("-version")));

        Process p = ChildEnv.start(new ProcessBuilder(command).redirectErrorStream(true));

        assertThat(new String(p.getInputStream().readAllBytes(), StandardCharsets.UTF_8))
                .contains("version");
        assertThat(p.waitFor()).isZero();
    }

    /** Before JDK 18 their default charset is the system's, so they are told which one the file is in. */
    @ParameterizedTest
    @ValueSource(strings = {"javac", "javadoc.exe"})
    void the_compilers_read_theirs_as_utf8_whatever_its_letters(String program) throws Exception {
        Path file = tmp.resolve("a.args");

        assertThat(JavaArgs.write(file, program, List.of(OUTSIDE)))
                .containsExactly("-J-Dfile.encoding=UTF-8", "@" + file.toAbsolutePath());

        assertThat(Files.readString(file, StandardCharsets.UTF_8)).isEqualTo("\"C:\\\\\u65e5\u672c\\\\b.jar\"\n");
    }

    @Test
    void an_argument_java_cannot_read_is_refused_naming_the_path_and_the_letters() {
        String cp = String.join(Classpaths.SEPARATOR, "a.jar", "lib/\u65e5\u672c\u65e5.jar", "b.jar");

        assertThatThrownBy(() -> JavaArgs.write(tmp.resolve("a.args"), "java", List.of("-cp", cp)))
                .isInstanceOf(IOException.class)
                .hasMessage("lib/\u65e5\u672c\u65e5.jar: java cannot read it in the system encoding windows-1252,"
                        + " which lacks \u65e5 \u672c: use a folder or name without such letters");
        assertThat(tmp.resolve("a.args")).doesNotExist();
    }

    /** A JDK in a folder it cannot spell does not start: its own path is read like an argument. */
    @Test
    void a_command_line_is_refused_before_it_starts() {
        for (List<String> command : List.of(
                List.of("java", "-jar", OUTSIDE),
                List.of("jlink", "--output", OUTSIDE),
                List.of("/\u65e5\u672c/bin/java", "-version"))) {
            assertThatThrownBy(() -> ChildEnv.start(new ProcessBuilder(command)))
                    .isInstanceOf(IOException.class)
                    .hasMessageContaining("cannot read it in the system encoding windows-1252");
        }
    }

    /** Only the JDK's launchers are known to read theirs so. */
    @Test
    void other_programs_and_letters_the_encoding_has_pass() throws Exception {
        JavaArgs.check(List.of("notepad", OUTSIDE));
        JavaArgs.check(List.of("java", "-jar", INSIDE));
    }
}
