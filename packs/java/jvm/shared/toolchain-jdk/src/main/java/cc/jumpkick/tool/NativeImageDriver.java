// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.tool;

import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Forks;
import cc.jumpkick.host.GraalLauncher;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.SearchPath;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.function.Consumer;
import java.util.function.Function;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * Driver for GraalVM {@code native-image}: find the launcher ({@link #resolve}), assemble the
 * command, exec. Stdout/stderr go to a caller sink (e.g. {@code TaskContext::output}); does not
 * install GraalVM.
 */
public final class NativeImageDriver {

    /**
     * One run of {@code launcher}, the {@code native-image} the caller found with {@link #resolve}
     * in the environment the build was asked in. The run never searches for it: this process's own
     * {@code GRAALVM_HOME} and {@code PATH} are those of whichever shell started it.
     */
    public record Request(
            Path launcher,
            List<Path> classpath,
            @Nullable String mainClass,
            Path outputPath,
            List<String> extraArgs,
            boolean shared,
            @Nullable Path workingDir,
            boolean verbatim) {

        public Request {
            Objects.requireNonNull(launcher, "launcher");
            Objects.requireNonNull(outputPath, "outputPath");
            // An executable needs a main class; a shared library (--shared) has no entry point,
            // and a verbatim command carries its own (Quarkus enters through --features, not main).
            if (!shared && !verbatim) {
                Objects.requireNonNull(mainClass, "mainClass");
            }
            classpath = List.copyOf(classpath);
            extraArgs = List.copyOf(extraArgs);
        }

        public Request(
                Path launcher,
                List<Path> classpath,
                @Nullable String mainClass,
                Path outputPath,
                List<String> extraArgs,
                boolean shared) {
            this(launcher, classpath, mainClass, outputPath, extraArgs, shared, null, false);
        }

        /** An executable image with the given entry point. */
        public Request(Path launcher, List<Path> classpath, String mainClass, Path outputPath, List<String> extraArgs) {
            this(launcher, classpath, mainClass, outputPath, extraArgs, false);
        }

        /**
         * Run {@code args} exactly as given from {@code workingDir}. For frameworks that compute
         * their own native-image invocation — Quarkus writes the classpath, the entry feature, the
         * output name and every flag into {@code native-image.args}. jk supplies the toolchain and
         * runs it; rewriting a list the framework derived would only reintroduce guessing.
         *
         * @param outputPath where the produced binary ends up (the args name it themselves, so the
         *     caller moves it there afterwards)
         */
        public static Request verbatim(Path launcher, Path workingDir, List<String> args, Path outputPath) {
            return new Request(launcher, List.of(), null, outputPath, args, false, workingDir, true);
        }
    }

    /**
     * Receives structured progress events parsed from native-image's stdout. All callbacks are
     * invoked from the stdout-reader daemon thread.
     */
    public interface ProgressListener {
        /**
         * Called for each {@code [N/M] label} header line in native-image output, including the first.
         * When {@code current == 1} the caller should also grow the scope to account for all upcoming
         * steps.
         *
         * @param current step number (1-based)
         * @param total total steps declared by native-image (e.g. 8)
         * @param label human-readable step description with timing stripped and a trailing ASCII
         *     {@code ...} normalized to the unicode ellipsis {@code …} (e.g. {@code Performing
         *     analysis…})
         */
        void onStep(int current, int total, String label);

        /** Called once, on the thread that called {@link #run}, with the started process's id. */
        default void onStarted(long pid) {}
    }

    /** {@code [N/M] Some label...} — native-image step header (optional trailing timing columns). */
    private static final Pattern STEP_PATTERN = Pattern.compile("^\\[(\\d+)/(\\d+)]\\s+(.+?)(?:\\s{2,}.*)?$");

    /** CreateProcess caps a command line near 8191 chars; leave room for the quoting we only estimate. */
    private static final int ARG_FILE_THRESHOLD = 8000;

    /**
     * The GraalVM the remedy installs. The {@code =} makes the vendor bind: without it a request is a
     * preference, and any installed JDK of the line answers it.
     */
    private static final String INSTALLABLE = "=graalvm-ce-25";

    private NativeImageDriver() {}

    /** Exec native-image with no progress listener and a discarded output sink; return its exit code. */
    public static int run(Request request) throws IOException, InterruptedException {
        return run(request, null, null);
    }

    /**
     * Exec native-image; return its exit code.
     *
     * <p>The subprocess's stdout and stderr are forwarded line-by-line to {@code out} (both streams
     * share the sink, preserving the interleaved order the user would see on a console). stdout is
     * additionally parsed for {@code [N/M]} step headers; each header fires {@link
     * ProgressListener#onStep} on the stdout-reader thread. Callers typically buffer lines (for a
     * report file + optional console replay) rather than writing the console live — this driver
     * never touches {@code System.out}/{@code System.err}.
     *
     * <p>{@code listener} may be {@code null} — output still flows to {@code out} but no callbacks are
     * invoked. {@code out} may be {@code null} — output is then discarded. The sink is invoked from
     * the reader daemon threads, so callers must tolerate that.
     *
     * <p>On Windows a command line that is over-long or holds a character outside ASCII is handed
     * over as an {@code @argfile}, a temp file in the output directory removed on the way out; a
     * killed JVM leaves it behind. The class path is passed whole there too: the driver starts its
     * builder from argument files of its own (every GraalVM since 22.3), so its length never meets
     * CreateProcess's limit. Nothing stands for it: a jar whose {@code Class-Path} lists the entries
     * is read as file paths by some GraalVMs and as URIs by others (from 25.5), which leave out,
     * without a word, a jar on another drive.
     */
    public static int run(Request request, @Nullable ProgressListener listener, @Nullable Consumer<String> out)
            throws IOException, InterruptedException {
        Files.createDirectories(request.outputPath().toAbsolutePath().getParent());

        // Do NOT use inheritIO() — it writes directly to fd 1/2, escaping the view
        // layer entirely. Instead each stream is drained line-by-line into the
        // caller's sink (the engine's TaskContext::output), which renders output
        // above the TUI progress bar. No System.out/err, no reliance on a stream swap.
        Consumer<String> sink = (out == null) ? line -> {} : out;
        Path argFile = null;
        try {
            List<String> command = buildCommand(request);
            if (needsArgFile(command)) {
                argFile = Files.createTempFile(tempDir(request), "ni-args-", ".txt");
                command = withArgFile(command, argFile);
            }
            ProcessBuilder pb = new ProcessBuilder(command);
            sizeBuilderFromOwnLimit(pb.environment());
            if (request.workingDir() != null) pb.directory(request.workingDir().toFile());
            Process process = Forks.start(pb);
            if (listener != null) listener.onStarted(process.pid());
            try {
                Thread fwdOut = forwardStdout(process.getInputStream(), listener, sink);
                Thread fwdErr = forwardStream(process.getErrorStream(), sink);
                int exit = process.waitFor();
                fwdOut.join();
                fwdErr.join();
                return exit;
            } finally {
                if (process.isAlive()) process.destroyForcibly();
            }
        } finally {
            if (argFile != null) Files.deleteIfExists(argFile);
        }
    }

    /**
     * Has the driver size the builder JVM's heap at 85% of the memory it can see. A driver that
     * takes itself for uncontained passes {@code -XX:MaxRAMPercentage} as host-wide {@code
     * MemAvailable} over its total memory; the engine moves a worker into its capped group just
     * after it starts, so that total can be a cap below the host's free memory and the value above
     * 100, which the builder JVM refuses. The driver reads {@code CI} only for this choice and does
     * not pass it on to the builder.
     */
    static void sizeBuilderFromOwnLimit(Map<String, String> env) {
        env.put("CI", "true");
    }

    /**
     * Where the {@code @argfile} is written: the image's own output directory, so nothing leaks into
     * a shared temp dir.
     */
    private static Path tempDir(Request request) {
        Path parent = request.outputPath().toAbsolutePath().getParent();
        return parent != null ? parent : Path.of(".");
    }

    /**
     * Windows only: once the command approaches the CreateProcess cap, or holds a character outside
     * ASCII. The launcher reads its command line in the machine's ANSI code page, where a character
     * the page lacks becomes {@code ?}, and an argument file as UTF-8. Any other invocation keeps a
     * command line the user can copy out of a log and re-run.
     */
    static boolean needsArgFile(List<String> command) {
        return Os.isWindows()
                && (commandLineChars(command) > ARG_FILE_THRESHOLD
                        || command.stream().skip(1).anyMatch(a -> a.chars().anyMatch(c -> c > 0x7f)));
    }

    /** Rough CreateProcess command-line length (quoted the way the JVM typically does). */
    static int commandLineChars(List<String> command) {
        int n = 0;
        for (String a : command) {
            n += a.length() + 3; // space + possible quotes
        }
        return n;
    }

    /**
     * Rewrite {@code [binary, arg…]} to {@code [binary, -J…, @argFile]} after writing each other arg
     * on its own line (Java/Graal argfile form).
     */
    static List<String> withArgFile(List<String> command, Path argFile) throws IOException {
        StringBuilder body = new StringBuilder();
        List<String> out = new ArrayList<>();
        out.add(command.getFirst());
        for (int i = 1; i < command.size(); i++) {
            String a = command.get(i);
            // Builder JVM flags stay on the command line, where the engine sizes the builder's heap.
            if (a.startsWith("-J")) {
                out.add(a);
                continue;
            }
            body.append(argFileToken(a));
            body.append('\n');
        }
        Files.writeString(argFile, body.toString(), StandardCharsets.UTF_8);
        out.add("@" + argFile.toAbsolutePath());
        return List.copyOf(out);
    }

    /**
     * {@code arg} as one token of an argument file, always quoted: outside quotes the file's grammar
     * (java's own) ends a token at white space, opens a quoted run at a quote and a comment at a
     * {@code #}, wherever in the token it stands. Inside, only a backslash, the quote and a line's
     * end need a backslash.
     */
    static String argFileToken(String arg) {
        StringBuilder out = new StringBuilder("\"");
        for (int i = 0; i < arg.length(); i++) {
            char c = arg.charAt(i);
            switch (c) {
                case '\\', '"' -> out.append('\\').append(c);
                case '\n' -> out.append("\\n");
                case '\r' -> out.append("\\r");
                case '\f' -> out.append("\\f");
                default -> out.append(c);
            }
        }
        return out.append('"').toString();
    }

    /**
     * The {@code -o} value: native-image takes a basename and appends the platform executable suffix
     * itself, so handing it a path that already ends in {@code .exe} makes Windows write
     * {@code jk.exe.exe}. The request carries the on-disk name, which the presence probe and the
     * action cache need; the tool gets it back without the suffix it is about to add.
     */
    static String imageBasename(Path outputPath) {
        String s = outputPath.toAbsolutePath().toString();
        if (!Os.isWindows() || s.length() <= 4) return s;
        return s.regionMatches(true, s.length() - 4, ".exe", 0, 4) ? s.substring(0, s.length() - 4) : s;
    }

    /**
     * Assemble the {@code native-image} command line. Executable builds end with the main class;
     * shared-library builds ({@code --shared}) take no main class and let native-image derive {@code
     * lib<name>.<ext>} + headers from {@code -o}. Package-private for unit testing the assembly
     * without execing.
     */
    static List<String> buildCommand(Request request) {
        List<String> command = new ArrayList<>();
        command.add(request.launcher().toString());
        if (request.verbatim()) {
            command.addAll(request.extraArgs());
            return command;
        }
        command.add("-cp");
        command.add(Classpaths.join(request.classpath()));
        if (request.shared()) {
            command.add("--shared");
        }
        command.add("-o");
        command.add(imageBasename(request.outputPath()));
        command.add("--no-fallback");
        command.addAll(request.extraArgs());
        if (!request.shared()) {
            command.add(request.mainClass());
        }
        return command;
    }

    /**
     * Forward stdout to {@code sink} line-by-line, parsing {@code [N/M]} step headers and firing the
     * listener when found. stderr uses the simpler {@link #forwardStream} (no parsing needed).
     */
    private static Thread forwardStdout(InputStream in, @Nullable ProgressListener listener, Consumer<String> sink) {
        Thread t = new Thread(
                () -> {
                    try (BufferedReader br = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8))) {
                        String line;
                        while ((line = br.readLine()) != null) {
                            sink.accept(line);
                            if (listener != null) {
                                StepHeader step = parseStepHeader(line);
                                if (step != null) {
                                    listener.onStep(step.current(), step.total(), step.label());
                                }
                            }
                        }
                    } catch (IOException ignored) {
                    }
                },
                "native-image-stdout");
        t.setDaemon(true);
        t.start();
        return t;
    }

    private static Thread forwardStream(InputStream in, Consumer<String> sink) {
        Thread t = new Thread(
                () -> {
                    try (BufferedReader br = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8))) {
                        String line;
                        while ((line = br.readLine()) != null) {
                            sink.accept(line);
                        }
                    } catch (IOException ignored) {
                    }
                },
                "native-image-stderr");
        t.setDaemon(true);
        t.start();
        return t;
    }

    /**
     * Locate the {@code native-image} launcher, searching in order:
     *
     * <ol>
     *   <li>{@code javaHome}: the JDK the project builds with
     *   <li>{@code $GRAALVM_HOME}
     *   <li>every {@code $PATH} entry
     * </ol>
     *
     * <p>Which paths a home is searched at is {@link GraalLauncher}'s answer, not this class's: this
     * method owns the search POLICY (which homes, in what order) and {@code GraalLauncher} owns the
     * LAYOUT ({@code bin} vs {@code lib/svm/bin}, and the three filenames). Returns the first
     * candidate that exists as a regular file.
     *
     * <p>{@code env} is the environment of the shell that asked for the build, never this process's:
     * a daemon or a worker has the one of whichever shell started it, possibly days ago.
     */
    public static Optional<Path> resolve(@Nullable Path javaHome, Function<String, @Nullable String> env) {
        // 1. Project-pinned JDK
        Optional<Path> pinned = GraalLauncher.in(javaHome);
        if (pinned.isPresent()) return pinned;

        // 2. $GRAALVM_HOME
        String graalHome = env.apply("GRAALVM_HOME");
        if (graalHome != null && !graalHome.isBlank()) {
            Optional<Path> fromEnv = GraalLauncher.in(Path.of(graalHome));
            if (fromEnv.isPresent()) return fromEnv;
        }

        // 3. $PATH — where the launcher sits under an entry is GraalLauncher's business, not ours.
        for (String dir : SearchPath.entries(env.apply("PATH"))) {
            Path dirPath = SearchPath.path(dir);
            if (dirPath == null) continue;
            Optional<Path> onPath = GraalLauncher.onPathEntry(dirPath);
            if (onPath.isPresent()) return onPath;
        }

        return Optional.empty();
    }

    /**
     * A home the search looked in, and — when the caller knows it — where that home came from.
     *
     * <p>The origin is what makes the failure readable. A native build's home comes from one of
     * several tiers (the client's answer for the module, the request's {@code $GRAALVM_HOME}, an
     * installed Graal, the project's JDK), and a message naming only the home the last tier happened
     * to hand back reads as though nothing else was tried: {@code ~/.jdks/graalvm-25}, resolved by
     * the client and holding no launcher, went unmentioned while the message named the pinned
     * Temurin — a JDK nobody had asked for GraalVM from.
     */
    public record Candidate(@Nullable String origin, Path home) {
        public Candidate {
            Objects.requireNonNull(home, "home");
        }
    }

    /**
     * The failure for a search that found no launcher, naming every home it looked in and in the
     * order it looked — so the home the caller expected to work is in the message whether or not it
     * was the last one tried.
     */
    public static IOException notFoundError(List<Candidate> checked) {
        StringBuilder message = new StringBuilder(GraalLauncher.NAME)
                .append(" binary not found.\n  Checked (")
                .append(GraalLauncher.searchedDirs())
                .append("):\n");
        List<Path> shown = new ArrayList<>();
        for (Candidate c : checked) {
            // One line per home. Two tiers naming the same directory is normal — the project's JDK
            // is often the home the client resolved — and printing it twice reads like two searches.
            if (shown.contains(c.home())) continue;
            shown.add(c.home());
            message.append("    ").append(c.home());
            if (c.origin() != null) message.append(" — ").append(c.origin());
            message.append('\n');
        }
        return new IOException(message.append("    then $GRAALVM_HOME, and every PATH entry\n")
                .append("  Install a GraalVM, then set GRAALVM_HOME to the home the second command prints:\n")
                .append("    jk toolchain install jdk \"")
                .append(INSTALLABLE)
                .append("\"\n")
                .append("    jk toolchain home jdk \"")
                .append(INSTALLABLE)
                .append("\"")
                .toString());
    }

    /** Parsed {@code [N/M] label…} header, or {@code null} when the line is not a step header. */
    record StepHeader(int current, int total, String label) {}

    /**
     * Parse a native-image step header. Strips trailing timing columns and rewrites a trailing
     * ASCII {@code ...} to {@code …} so live TUI labels match the rest of the CLI.
     */
    static @Nullable StepHeader parseStepHeader(@Nullable String line) {
        if (line == null) return null;
        Matcher m = STEP_PATTERN.matcher(line);
        if (!m.matches()) return null;
        int current = Integer.parseInt(m.group(1));
        int total = Integer.parseInt(m.group(2));
        return new StepHeader(current, total, normalizeStepLabel(m.group(3).trim()));
    }

    /** Package-private for tests: trailing {@code ...} → {@code …}; already-ellipsis left alone. */
    static String normalizeStepLabel(String label) {
        if (label == null || label.isEmpty()) return "";
        if (label.endsWith("...")) {
            return label.substring(0, label.length() - 3) + "…";
        }
        return label;
    }
}
