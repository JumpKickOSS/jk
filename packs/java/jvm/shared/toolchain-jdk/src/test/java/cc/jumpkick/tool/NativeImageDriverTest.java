// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.tool;

import static java.util.Objects.requireNonNull;
import static java.util.stream.Collectors.joining;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Os;
import java.io.File;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

class NativeImageDriverTest {

    private static final Path BIN = Path.of("/opt/graalvm/bin/native-image");

    @Test
    void the_not_found_message_names_every_home_the_search_looked_in_and_why() {
        Path resolved = Path.of("/jdks/graalvm-25");
        Path project = Path.of("/jdks/temurin-25.0.4.1");

        String message = requireNonNull(NativeImageDriver.notFoundError(List.of(
                        new NativeImageDriver.Candidate("the GraalVM the client resolved", resolved),
                        new NativeImageDriver.Candidate("the JDK this project builds with", project)))
                .getMessage());

        // The reported failure named only the last tier's home, so the GraalVM that was resolved
        // and rejected — the whole explanation — was the one home missing from it.
        assertThat(message).contains(resolved.toString(), "the GraalVM the client resolved");
        assertThat(message).contains(project.toString(), "the JDK this project builds with");
        assertThat(message.indexOf(resolved.toString()))
                .as("in the order the search tried them")
                .isLessThan(message.indexOf(project.toString()));
        assertThat(message)
                .contains(
                        "$GRAALVM_HOME",
                        "PATH",
                        "jk toolchain install jdk \"=graalvm-ce-25\"",
                        "jk toolchain home jdk");
    }

    @Test
    void a_home_two_tiers_both_named_is_printed_once() {
        Path one = Path.of("/jdks/temurin-25");
        String message = requireNonNull(NativeImageDriver.notFoundError(List.of(
                        new NativeImageDriver.Candidate("the client's answer", one),
                        new NativeImageDriver.Candidate("the project's JDK", one)))
                .getMessage());

        assertThat(message.split(Pattern.quote(one.toString()), -1))
                .as("one line per home: the same directory twice reads like two searches")
                .hasSize(2);
        assertThat(message).contains("the client's answer").doesNotContain("the project's JDK");
    }

    @Test
    void an_unlabelled_home_is_named_without_an_origin() {
        String message = requireNonNull(NativeImageDriver.notFoundError(
                        List.of(new NativeImageDriver.Candidate(null, Path.of("/jdks/temurin-25"))))
                .getMessage());

        assertThat(message).contains(Path.of("/jdks/temurin-25").toString());
        assertThat(message).doesNotContain(" — ");
    }

    /**
     * Without {@code CI}, a driver that started uncontained and then landed in a worker group capped
     * at 10.1 GiB, on a host with 10.58 GiB {@code MemAvailable}, hands its builder {@code
     * -XX:MaxRAMPercentage=104.8} (available over the cap), which HotSpot refuses. With it the
     * driver asks for 85% of what it sees.
     */
    @Test
    void the_driver_sizes_its_builder_from_its_own_memory_limit() {
        Map<String, String> env = new HashMap<>(Map.of("PATH", "/usr/bin"));

        NativeImageDriver.sizeBuilderFromOwnLimit(env);

        assertThat(env).containsEntry("CI", "true").containsEntry("PATH", "/usr/bin");
    }

    @Test
    void executable_command_ends_with_the_main_class_and_has_no_shared_flag() {
        var req = new NativeImageDriver.Request(
                BIN, List.of(Path.of("app.jar")), "com.example.Main", Path.of("target/widget"), List.of("--verbose"));
        List<String> cmd = NativeImageDriver.buildCommand(req);

        assertThat(cmd).doesNotContain("--shared");
        assertThat(cmd).contains("--no-fallback", "--verbose");
        assertThat(cmd.getLast()).isEqualTo("com.example.Main");
        assertThat(cmd)
                .containsSequence(
                        "-o", Path.of("target/widget").toAbsolutePath().toString());
    }

    @Test
    void shared_library_command_has_shared_flag_and_no_main_class() {
        var req = new NativeImageDriver.Request(
                BIN, List.of(Path.of("app.jar")), null, Path.of("target/libwidget"), List.of(), /*shared*/ true);
        List<String> cmd = NativeImageDriver.buildCommand(req);

        assertThat(cmd).contains("--shared");
        // No trailing main class: the command ends at the output / fixed flags.
        assertThat(cmd).doesNotContain("com.example.Main");
        assertThat(cmd.getLast()).isEqualTo("--no-fallback");
        assertThat(cmd)
                .containsSequence(
                        "-o", Path.of("target/libwidget").toAbsolutePath().toString());
    }

    @Test
    @SuppressWarnings("NullAway") // the null is deliberate: an executable request must refuse it
    void executable_request_requires_a_main_class() {
        assertThat(catchThrowable(
                        () -> new NativeImageDriver.Request(BIN, List.of(), null, Path.of("target/x"), List.of())))
                .isInstanceOf(NullPointerException.class);
    }

    @Test
    void step_header_normalizes_trailing_ascii_dots_to_ellipsis() {
        // Graal prints "[N/M] Label..." — live TUI labels use the same … as the rest of jk.
        var step = requireNonNull(NativeImageDriver.parseStepHeader("[1/8] Initializing..."));
        assertThat(step.current()).isEqualTo(1);
        assertThat(step.total()).isEqualTo(8);
        assertThat(step.label()).isEqualTo("Initializing…");

        assertThat(requireNonNull(NativeImageDriver.parseStepHeader("[2/8] Performing analysis..."))
                        .label())
                .isEqualTo("Performing analysis…");
        assertThat(requireNonNull(NativeImageDriver.parseStepHeader("[5/8] Inlining methods..."))
                        .label())
                .isEqualTo("Inlining methods…");
        // Timing columns after two+ spaces are dropped; trailing ... still normalized.
        assertThat(requireNonNull(NativeImageDriver.parseStepHeader("[3/8] Building universe...      (1.2s @ 0.40GB)"))
                        .label())
                .isEqualTo("Building universe…");
        // Already-unicode ellipsis stays; non-headers are ignored.
        assertThat(requireNonNull(NativeImageDriver.parseStepHeader("[8/8] Creating image…"))
                        .label())
                .isEqualTo("Creating image…");
        assertThat(NativeImageDriver.parseStepHeader("not a step")).isNull();
    }

    @Test
    void normalize_step_label_rewrites_only_trailing_ascii_dots() {
        assertThat(NativeImageDriver.normalizeStepLabel("Initializing...")).isEqualTo("Initializing…");
        assertThat(NativeImageDriver.normalizeStepLabel("done")).isEqualTo("done");
        assertThat(NativeImageDriver.normalizeStepLabel("already…")).isEqualTo("already…");
        assertThat(NativeImageDriver.normalizeStepLabel("")).isEmpty();
    }

    @Test
    void with_arg_file_rewrites_to_at_file_and_preserves_args(@TempDir Path tmp) throws Exception {
        Path argFile = tmp.resolve("args.txt");
        List<String> longCmd = new ArrayList<>();
        longCmd.add(BIN.toString());
        longCmd.add("-cp");
        longCmd.add("a.jar" + File.pathSeparator + "b.jar");
        longCmd.add("-J-Xmx6g");
        longCmd.add("-o");
        longCmd.add(tmp.resolve("out").toString());
        longCmd.add("com.example.Main");

        List<String> rewritten = NativeImageDriver.withArgFile(longCmd, argFile);
        assertThat(rewritten)
                .as("builder JVM flags stay where the engine sizes the builder's heap")
                .containsExactly(BIN.toString(), "-J-Xmx6g", "@" + argFile.toAbsolutePath());
        String body = Files.readString(argFile);
        assertThat(body.lines())
                .containsExactly(
                        "-cp",
                        "a.jar" + File.pathSeparator + "b.jar",
                        "-o",
                        tmp.resolve("out").toString(),
                        "com.example.Main");
    }

    @Test
    void arg_file_is_used_only_past_the_command_line_cap_or_outside_ascii() {
        List<String> shortCmd = List.of(BIN.toString(), "-cp", "app.jar", "-o", "out", "com.example.Main");
        List<String> longCmd = new ArrayList<>(List.of(BIN.toString(), "-cp"));
        longCmd.add("C:\\repo\\libs\\artifact-1.2.3.jar;".repeat(300));

        List<String> outsideAscii =
                List.of(BIN.toString(), "-cp", "D:\\\u65e5\\app.jar", "-o", "out", "com.example.Main");

        String saved = System.getProperty("os.name");
        try {
            System.setProperty("os.name", "Windows 11");
            assertThat(NativeImageDriver.needsArgFile(shortCmd)).isFalse();
            assertThat(NativeImageDriver.needsArgFile(outsideAscii)).isTrue();
            assertThat(NativeImageDriver.needsArgFile(longCmd)).isTrue();
            // POSIX has no command-line cap worth working around, so length never trips the gate.
            System.setProperty("os.name", "Linux");
            assertThat(NativeImageDriver.needsArgFile(longCmd)).isFalse();
        } finally {
            System.setProperty("os.name", saved);
        }
    }

    /** On Windows as elsewhere: nothing stands for the class path, which GraalVMs would read differently. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void on_windows_the_launcher_gets_every_class_path_entry(@TempDir Path tmp) throws Exception {
        Path launcher = tmp.resolve("native-image");
        Files.writeString(launcher, "#!/bin/sh\nprintf '%s\\n' \"$@\"\n");
        assertThat(launcher.toFile().setExecutable(true)).isTrue();
        List<Path> cp = List.of(tmp.resolve("classes"), tmp.resolve("lib.jar"));
        List<String> out = Collections.synchronizedList(new ArrayList<>());

        String saved = System.getProperty("os.name");
        try {
            System.setProperty("os.name", "Windows 11");
            NativeImageDriver.run(
                    new NativeImageDriver.Request(
                            launcher, cp, "demo.Main", tmp.resolve("out/app"), List.of(), false, null, false),
                    null,
                    out::add);
        } finally {
            System.setProperty("os.name", saved);
        }

        assertThat(out)
                .containsSubsequence(
                        "-cp", cp.stream().map(Path::toString).collect(joining(File.pathSeparator)), "demo.Main");
    }

    /**
     * The class path goes to native-image as it is, whatever its length: each jar under its own name
     * and on its own drive, where {@code --exclude-config} finds it.
     */
    @Test
    void a_long_class_path_reaches_the_driver_whole_through_the_arg_file(@TempDir Path tmp) throws Exception {
        List<Path> cp = new ArrayList<>();
        cp.add(tmp.resolve("classes"));
        for (int i = 0; i < 400; i++) cp.add(tmp.resolve("store").resolve("lib-" + i + ".jar"));
        List<String> command = NativeImageDriver.buildCommand(new NativeImageDriver.Request(
                Path.of("native-image.cmd"),
                cp,
                "demo.Main",
                tmp.resolve("app"),
                List.of("--exclude-config", "[/\\\\]\\Qlib-7.jar\\E$", "/META-INF/native-image/"),
                false,
                null,
                false));
        Path argFile = tmp.resolve("args.txt");

        assertThat(NativeImageDriver.withArgFile(command, argFile))
                .containsExactly("native-image.cmd", "@" + argFile.toAbsolutePath());
        assertThat(Files.readAllLines(argFile))
                .startsWith("-cp", cp.stream().map(Path::toString).collect(joining(File.pathSeparator)))
                .contains("[/\\\\]\\Qlib-7.jar\\E$");
    }

    /** A quote opens a quoted run in an argument file, and a {@code #} a comment: such a token is quoted itself. */
    @Test
    void an_arg_file_token_with_a_quote_or_a_leading_hash_is_quoted(@TempDir Path tmp) throws Exception {
        Path argFile = tmp.resolve("args.txt");
        NativeImageDriver.withArgFile(
                List.of("native-image.cmd", "C:\\O'Brien\\a.jar", "#x", "D:\\my libs\\b.jar", "D:\\é\\c.jar"), argFile);
        assertThat(Files.readAllLines(argFile))
                .containsExactly("\"C:\\\\O'Brien\\\\a.jar\"", "\"#x\"", "\"D:\\\\my libs\\\\b.jar\"", "D:\\é\\c.jar");
    }

    @Test
    void the_o_argument_drops_the_suffix_native_image_appends_itself() {
        Path bare = Path.of("target/clients/cli/jk");
        Path onDisk = Path.of("target/clients/cli/jk.exe");

        assertThat(NativeImageDriver.imageBasename(bare))
                .isEqualTo(bare.toAbsolutePath().toString());

        if (Os.isWindows()) {
            // The request carries the file that lands on disk; native-image must be given the
            // basename or it writes jk.exe.exe and the presence probe misses it.
            assertThat(NativeImageDriver.imageBasename(onDisk))
                    .isEqualTo(bare.toAbsolutePath().toString())
                    .doesNotEndWith(".exe");
        } else {
            // Nothing is appended off Windows, so a name is passed through exactly as given.
            assertThat(NativeImageDriver.imageBasename(onDisk))
                    .isEqualTo(onDisk.toAbsolutePath().toString());
        }
    }

    @Test
    void the_command_carries_the_basename_not_the_on_disk_name() {
        var req = new NativeImageDriver.Request(
                BIN, List.of(Path.of("app.jar")), "com.example.Main", Path.of("target/clients/cli/jk.exe"), List.of());
        List<String> cmd = NativeImageDriver.buildCommand(req);

        assertThat(cmd).containsSequence("-o", NativeImageDriver.imageBasename(Path.of("target/clients/cli/jk.exe")));
    }

    private static @Nullable Throwable catchThrowable(Runnable r) {
        try {
            r.run();
            return null;
        } catch (Throwable t) {
            return t;
        }
    }
}
