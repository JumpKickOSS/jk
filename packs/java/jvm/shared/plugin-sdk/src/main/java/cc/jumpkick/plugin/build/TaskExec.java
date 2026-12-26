// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.build;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.TreeContent;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.plugin.PluginConfig;
import cc.jumpkick.plugin.ProjectFacts;
import cc.jumpkick.plugin.RepositoryRoute;
import cc.jumpkick.plugin.RuntimeEntry;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import java.io.BufferedReader;
import java.io.File;
import java.io.IOException;
import java.io.InputStreamReader;
import java.nio.charset.Charset;
import java.nio.charset.CharsetEncoder;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Optional;
import java.util.function.Consumer;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * What a {@link TaskSpec.Body} gets to work with, inside the plugin's worker JVM: the resolved
 * declared inputs, the scratch output root, progress labelling, and JDK tool forks — and nothing
 * about action keys, the CAS, or jk's directory layout.
 */
public interface TaskExec {

    /** The module's compiled classes dir (resources copied in) — {@link In#classes()}. */
    Path classesDir();

    /**
     * The module's compiled test classes dir (test resources copied in) — {@link In#testClasses()}.
     * A step that did not declare the input has none to read.
     */
    default Path testClassesDir() {
        throw new IllegalStateException("no test classes were handed to this step — declare In.testClasses()");
    }

    /**
     * The module's configured main source roots that exist — {@link In#sourceRoots()}. A step that
     * did not declare the input has none to read.
     */
    default List<Path> sourceRoots() {
        throw new IllegalStateException("no source roots were handed to this step — declare In.sourceRoots()");
    }

    /** The module's configured test source roots that exist — {@link In#sourceRoots()}. */
    default List<Path> testSourceRoots() {
        throw new IllegalStateException("no source roots were handed to this step — declare In.sourceRoots()");
    }

    /** The resolved production RUNTIME classpath — {@link In#runtimeClasspath()}. */
    List<Path> runtimeClasspath();

    /** The module's COMPILE classpath, {@code provided} artifacts included — {@link In#compileClasspath()}. */
    List<Path> compileClasspath();

    /**
     * Lock-ordered entries with real file names, coordinates and container dirs: the production
     * RUNTIME closure under {@link In#runtimeEntries()}, the test runtime closure under {@link
     * In#testRuntimeEntries()}. Empty unless one of them is declared.
     */
    List<RuntimeEntry> runtimeEntries();

    /**
     * Whether this build is a recompile — {@link In#recompile()}: the compile goal alone, as {@code
     * jk compile} and the rebuild {@code jk dev} runs on every change are, with a compile that wrote
     * classes (an edit to resources alone is not one). A step may take a cheaper
     * path then, as long as what it writes still runs (the Helidon binding step leaves the empty
     * binding, which falls back to discovery). False unless the step declared the input.
     */
    default boolean recompile() {
        return false;
    }

    /** The plugin's validated config table. */
    PluginConfig config();

    /** Read-only project facts (coords, resolved main, capability flags). */
    ProjectFacts project();

    /** The module's project dir — working directory for tool forks that read project files. */
    Path moduleDir();

    /** The scratch root the step's declared output dirs resolve under. */
    Path scratch();

    /**
     * {@code scratch/.jk-<name>}, created: a directory under the scratch root that is never an
     * action output, for a tool staged to run or an intermediate the outputs are made from.
     */
    default Path privateDir(String name) throws IOException {
        return Files.createDirectories(scratch().resolve(TreeContent.SCRATCH_PREFIX + name));
    }

    /**
     * An engine-supplied extra: a manifest-contributed {@code step-dependency} artifact, by its
     * artifact id — the fetched jar/binary's path. The author declares the coordinate in the
     * manifest and never learns where jk caches it.
     */
    Optional<Path> extra(String name);

    /** A chained step's output root ({@link In#stepOutput} input); empty when it did not run. */
    Optional<Path> stepOutput(String step);

    /**
     * The directories of the workspace siblings this module depends on that declare the plugin's
     * table, each the sibling's value under {@code configKey} (the schema default when its table
     * omits the key) resolved against the sibling's own dir, in dependency order — {@link
     * In#siblingProjectFiles}. Empty unless declared, and for a module outside a workspace.
     */
    List<Path> siblingFiles(String configKey);

    /**
     * The remote repositories this module resolves against, in resolve order and as the engine
     * routes them ({@link RepositoryRoute}) — {@link In#repositories()}. A step whose own
     * resolver fetches outside the lock asks exactly these; it never names Central itself. Empty
     * unless declared.
     */
    List<RepositoryRoute> repositories();

    /**
     * The resolved value of the plugin's secret key {@code key} ({@code secret = true} in its
     * schema, {@code signing.<key>} in a named group); empty when the module sets none. Never in
     * {@link #config()} or the step's key. NEVER echo a secret into labels, diagnostics or errors.
     */
    default Optional<String> secret(String key) {
        return Optional.empty();
    }

    /** As {@link #stepOutput} but required — a declared {@code In.stepOutput} is never absent. */
    default Path requireStepOutput(String step) {
        return stepOutput(step)
                .orElseThrow(() -> new IllegalStateException(
                        "step output not provided: " + step + " — declare it with In.stepOutput(...)"));
    }

    /** As {@link #extra}, throwing with the missing artifact id (for required tools). */
    default Path requireExtra(String name) {
        return extra(name)
                .orElseThrow(() -> new IllegalStateException(
                        "step-dependency `" + name + "` not provided; declare it in [[contribute.step-dependency]]"));
    }

    /**
     * Resolve (and create) a declared output dir under {@link #scratch()}. A {@code rel} that is
     * absolute, names the scratch itself or climbs out of it with {@code ..} is refused.
     */
    default Path outputDir(String rel) throws IOException {
        if (!PathUtil.isStrictlyBelow(rel)) {
            throw new IllegalArgumentException("output dir \"" + rel + "\" is not under the step's output root");
        }
        return Files.createDirectories(scratch().resolve(rel));
    }

    /** The JDK this build runs on — for {@link #tool} forks. */
    Path javaHome();

    /**
     * Whether this job forbids network access — the user's {@code --offline}, decided once by the
     * engine and stamped onto the spec at the fork. A worker that is about to reach out asks this
     * first and refuses, naming what it wanted; it must never consult {@code JK_OFFLINE} or a
     * system property, which inside a forked JVM describe the engine daemon's startup environment
     * rather than this job.
     */
    boolean offline();

    /** Progress label surfaced in the build UI. */
    void label(String text);

    /**
     * A body this step downloads itself, reported to the run's download board: open one per file
     * fetched outside the lock, and close it however the stream ends. See {@link Transfers}.
     */
    default Transfers.Transfer transfer(String label) {
        return Transfers.open(label);
    }

    /**
     * One located finding from the tool this step ran, reported as the step's own diagnostic:
     * {@code severity} is {@code error} or {@code warning}; {@code file} is module-relative or
     * absolute, null when the finding has no location; {@code line}/{@code col} are 1-based, 0 when
     * unknown. An error diagnostic does not fail the step by itself — a failing body throws.
     */
    void diagnostic(String severity, @Nullable String file, int line, int col, String message);

    /**
     * Something the step left out of what it built that the user has to act on — an artifact a
     * framework resolved but the step did not ship — reported as a {@value
     * PluginProtocol#SEVERITY_NOTICE} diagnostic. The engine puts a notice on every verdict, a
     * passing build's included, where a plain warning only rides the report; an engine that does
     * not know the severity reports it as the step's warning. Not for progress or chatter.
     */
    default void notice(String message) {
        diagnostic(PluginProtocol.SEVERITY_NOTICE, null, 0, 0, message);
    }

    /** A {@code bin/<name>} fork off {@link #javaHome()} ({@code java}, {@code javac}, …). */
    default ToolRun tool(String bin) {
        return new ToolRun(javaHome(), bin);
    }

    /** A fork of an arbitrary executable (a fetched native tool: aapt2, protoc, …). */
    default ToolRun tool(Path executable) {
        return new ToolRun(executable);
    }

    /** Convenience for the common case. */
    default ToolRun java() {
        return tool("java");
    }

    /**
     * One tool subprocess: build args, run, get exit + combined output. <strong>The one process
     * fork in the plugin family</strong> — {@link #start()} owns the only {@code ProcessBuilder} a
     * plugin needs, so a plugin never hand-rolls argv assembly, the Windows {@code .exe} shape or
     * the stderr merge. Obtain one from your exec surface ({@link TaskExec#tool}, {@link
     * PackageIo#tool}, {@link PluginCommandExec#tool}); the constructors are public because a
     * plugin's own static helper is handed a {@code javaHome} or an executable path and has no exec
     * surface to ask — an owner a caller cannot reach is not an owner.
     */
    final class ToolRun {
        private final String executable;
        private final List<String> args = new ArrayList<>();
        private final Map<String, String> env = new LinkedHashMap<>();
        private @Nullable Path cwd;

        public ToolRun(Path javaHome, String bin) {
            this.executable = JdkFingerprint.tool(javaHome, bin).toString();
        }

        public ToolRun(Path executable) {
            this.executable = executable.toAbsolutePath().toString();
        }

        public ToolRun classpath(List<Path> entries) {
            args.add("-cp");
            args.add(Classpaths.join(entries));
            return this;
        }

        public ToolRun mainClass(String main) {
            args.add(main);
            return this;
        }

        public ToolRun args(List<String> more) {
            args.addAll(more);
            return this;
        }

        public ToolRun arg(String one) {
            args.add(one);
            return this;
        }

        public ToolRun cwd(Path dir) {
            this.cwd = dir;
            return this;
        }

        /** One child-environment entry, added to (not replacing) the inherited environment. */
        public ToolRun env(String name, String value) {
            env.put(name, value);
            return this;
        }

        /** As {@link #env(String, String)} for a whole table, in iteration order. */
        public ToolRun env(Map<String, String> more) {
            env.putAll(more);
            return this;
        }

        /**
         * The command line {@link #start()} forks, resolved head first: the absolute executable, or
         * the {@code javaHome} tool via {@link JdkFingerprint#tool} (which owns the Windows
         * {@code .exe} shape), then the args in call order. The one assembly — every fork below
         * builds its {@code ProcessBuilder} from this list.
         */
        public List<String> command() {
            return command(ChildEnv.toolMemory());
        }

        /**
         * {@link #command()} for a step whose processes are leased {@code memoryBytes} (0 for
         * unknown): a {@code java} launch is given its heap ceiling from it ({@link #heapCeiling}).
         */
        List<String> command(long memoryBytes) {
            List<String> command = new ArrayList<>();
            command.add(executable);
            if (inheritsUserHome(executable, args)) command.add("-Duser.home=" + System.getProperty("user.home"));
            if (isJava(executable) && !HostTemp.named(args)) command.add(HostTemp.jvmFlag());
            command.addAll(heapCeiling(executable, args, memoryBytes));
            command.addAll(args);
            return command;
        }

        /**
         * The share of its memory a forked JVM's heap may grow to: the pack's compiler JVMs' own
         * ({@code -XX:MaxRAMPercentage=70} of the memory they are leased).
         */
        static final int HEAP_PERCENT = 70;

        /** The arguments that set a JVM's heap ceiling, or the memory it derives one from. */
        private static final List<String> HEAP_FLAGS =
                List.of("-Xmx", "-XX:MaxHeapSize=", "-XX:MaxRAM=", "-XX:MaxRAMPercentage=", "-XX:MaxRAMFraction=");

        /**
         * The heap ceiling of a {@code java} launch whose step's processes are leased {@code
         * memoryBytes}: {@code -XX:MaxRAM} of it and {@code -XX:MaxRAMPercentage=}{@value
         * #HEAP_PERCENT}, as the pack sizes its own JVMs from their lease. With no ceiling a JVM takes
         * a quarter of the machine's memory, past what the step leased (R8 committed 1.04 GiB against
         * a 704 MiB lease). None when the lease is unknown, for another launcher, or when the args
         * set a heap or its memory themselves.
         */
        static List<String> heapCeiling(String executable, List<String> args, long memoryBytes) {
            if (memoryBytes <= 0) return List.of();
            if (!isJava(executable)) return List.of();
            for (String a : args) {
                for (String f : HEAP_FLAGS) {
                    if (a.startsWith(f)) return List.of();
                }
            }
            return List.of("-XX:MaxRAM=" + memoryBytes, "-XX:MaxRAMPercentage=" + HEAP_PERCENT);
        }

        /**
         * Whether a {@code java} launch is given this JVM's {@code user.home}: a JVM reads its own
         * from the password database, not {@code HOME}, so a tool forked by a plugin whose
         * {@code user.home} was set (a private home) would read the account's {@code ~/.m2} and git
         * config. Not when the args set it, and not for other launchers.
         */
        static boolean inheritsUserHome(String executable, List<String> args) {
            if (!isJava(executable)) return false;
            if (System.getProperty("user.home") == null) return false;
            for (String a : args) if (a.startsWith("-Duser.home=")) return false;
            return true;
        }

        /**
         * Start the child and hand it back, stderr merged into stdout on a pipe. {@link #run()}
         * and {@link #stream} are drains over this, and a plugin that needs its own drain — a
         * timeout, an early return on a marker line — takes the {@link Process} from here rather
         * than assembling a second launcher. {@link #start(ProcessBuilder.Redirect)} is the same
         * fork with the output sent elsewhere.
         */
        public Process start() throws IOException {
            return start(ProcessBuilder.Redirect.PIPE);
        }

        private static final int ARG_FILE_THRESHOLD = 28_000;

        /**
         * As {@link #start()}, with the child's combined output sent to {@code output} instead of
         * a pipe: a file ({@link ProcessBuilder.Redirect#appendTo}) for a child that keeps writing
         * after the plugin has returned — an emulator's log — where a pipe would need a reader for
         * the child's whole life and break its next write when that reader went away.
         */
        public Process start(ProcessBuilder.Redirect output) throws IOException {
            List<String> cmd = command();
            Path argFile = null;
            if (isJavaLauncher(cmd)) {
                // The launcher decodes its command line in the system encoding at any length, and
                // an argfile in its own charset, so an argument that charset cannot hold reaches
                // the child mangled either way: a classpath entry fails later as a missing class.
                boolean viaArgFile = needsArgFile(cmd);
                Charset charset = viaArgFile ? argFileCharset(cmd.get(0)) : systemCharset();
                String unreadable = unencodable(cmd, charset);
                if (unreadable != null) {
                    throw new IOException(
                            unreadable + ": " + Path.of(cmd.get(0)).getFileName()
                                    + " cannot read it in the system encoding " + charset.name());
                }
                if (viaArgFile) {
                    argFile = HostTemp.file("tool-args", ".txt");
                    cmd = writeArgFile(cmd, argFile, charset);
                }
            }
            // No terminal behind a tool a step forks: a passphrase or "overwrite?" prompt reads end
            // of input and fails at once, where an open pipe nobody writes would hang the step.
            ProcessBuilder pb = new ProcessBuilder(cmd)
                    .redirectErrorStream(true)
                    .redirectOutput(output)
                    .redirectInput(ProcessBuilder.Redirect.from(new File(Os.isWindows() ? "NUL" : "/dev/null")));
            if (cwd != null) pb.directory(cwd.toFile());
            ChildEnv.putAll(pb, env);
            if (argFile == null) return ChildEnv.start(pb);
            Path written = argFile;
            try {
                Process process = ChildEnv.start(pb);
                process.onExit().whenComplete((p, e) -> deleteQuietly(written));
                return process;
            } catch (IOException | RuntimeException e) {
                deleteQuietly(written);
                throw e;
            }
        }

        /**
         * The encoding the tool reads an {@code @argfile} in: javac decodes it with the default charset
         * (UTF-8), the {@code java} launcher passes its bytes through in the native (ANSI) code page.
         */
        private static Charset argFileCharset(String exe) {
            String name = Path.of(exe).getFileName().toString().toLowerCase(Locale.ROOT);
            return name.startsWith("javac") ? StandardCharsets.UTF_8 : systemCharset();
        }

        /** The native (ANSI) code page the launcher decodes its command line in. */
        private static Charset systemCharset() {
            String nativeEncoding = System.getProperty("native.encoding");
            try {
                return nativeEncoding == null ? Charset.defaultCharset() : Charset.forName(nativeEncoding);
            } catch (IllegalArgumentException e) {
                return Charset.defaultCharset();
            }
        }

        /**
         * The first argument {@code charset} cannot encode, narrowed to the element of a path list
         * that holds the character; null when every argument encodes.
         */
        private static @Nullable String unencodable(List<String> cmd, Charset charset) {
            CharsetEncoder encoder = charset.newEncoder();
            for (int i = 1; i < cmd.size(); i++) {
                String arg = cmd.get(i);
                if (encoder.canEncode(arg)) continue;
                for (String element : arg.split(Pattern.quote(Classpaths.SEPARATOR), -1)) {
                    if (!encoder.canEncode(element)) return element;
                }
                return arg;
            }
            return null;
        }

        private static void deleteQuietly(Path file) {
            try {
                Files.deleteIfExists(file);
            } catch (IOException ignored) {
                // a temp file; the OS temp sweep is the backstop
            }
        }

        /** A {@code java} or {@code javac} launcher with arguments: the tools that read an argfile. */
        private static boolean isJava(String executable) {
            String exe = Path.of(executable).getFileName().toString().toLowerCase(Locale.ROOT);
            return exe.equals("java") || exe.equals("java.exe");
        }

        private static boolean isJavaLauncher(List<String> cmd) {
            if (cmd.size() <= 1) return false;
            String exe = Path.of(cmd.get(0)).getFileName().toString().toLowerCase(Locale.ROOT);
            return exe.equals("java") || exe.equals("java.exe") || exe.equals("javac") || exe.equals("javac.exe");
        }

        /** Whether a launcher's command line goes through an argfile. */
        private static boolean needsArgFile(List<String> cmd) {
            // Every OS: a classpath or a class list past the threshold is one exec away from E2BIG
            // on macOS and Linux too, not only past Windows' command-line limit.
            int chars = 0;
            for (String a : cmd) chars += a.length() + 3;
            return chars > ARG_FILE_THRESHOLD;
        }

        /** One argument per line; quoted when it holds whitespace, a quote or a backslash, or starts a comment. */
        private static List<String> writeArgFile(List<String> cmd, Path argFile, Charset charset) throws IOException {
            StringBuilder body = new StringBuilder();
            for (int i = 1; i < cmd.size(); i++) {
                String a = cmd.get(i);
                if (a.isEmpty()
                        || a.startsWith("#")
                        || a.indexOf(' ') >= 0
                        || a.indexOf('\t') >= 0
                        || a.indexOf('"') >= 0
                        || a.indexOf('\'') >= 0
                        || a.indexOf('\\') >= 0) {
                    body.append('"')
                            .append(a.replace("\\", "\\\\").replace("\"", "\\\""))
                            .append('"');
                } else {
                    body.append(a);
                }
                body.append('\n');
            }
            Files.writeString(argFile, body.toString(), charset);
            return List.of(cmd.get(0), "@" + argFile.toAbsolutePath());
        }

        /** Fork and drain: exit code + combined stdout/stderr. */
        public Result run() throws IOException, InterruptedException {
            StringBuilder output = new StringBuilder();
            int exit = stream(line -> output.append(line).append('\n'));
            return new Result(exit, output.toString());
        }

        /**
         * Fork and drain line by line into {@code sink} (blank lines included, no trailing
         * newline), returning the exit code. For output a plugin reports as it arrives instead of
         * buffering — an {@code adb install}'s progress, a tool's log.
         */
        public int stream(Consumer<String> sink) throws IOException, InterruptedException {
            Process process = start();
            try {
                try (BufferedReader reader =
                        new BufferedReader(new InputStreamReader(process.getInputStream(), StandardCharsets.UTF_8))) {
                    @Nullable String line;
                    // A forked JVM's download reports go to the run's board, not to its output.
                    while ((line = reader.readLine()) != null) {
                        if (line.startsWith(TRANSFER_PREFIX)) {
                            Transfers.forward(line.substring(TRANSFER_PREFIX.length()));
                        } else {
                            sink.accept(line);
                        }
                    }
                }
                return process.waitFor();
            } finally {
                if (process.isAlive()) process.destroyForcibly();
            }
        }

        public record Result(int exit, String output) {}

        /** The reading end of {@link Transfers#FORKED_PREFIX}: a forked JVM's download report. */
        static final String TRANSFER_PREFIX = "##JKXFER:";
    }
}
