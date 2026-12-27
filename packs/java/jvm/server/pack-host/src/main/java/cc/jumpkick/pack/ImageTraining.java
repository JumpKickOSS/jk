// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.AotTraining;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.OwnerOnlyFiles;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.Processes;
import cc.jumpkick.host.SearchPath;
import cc.jumpkick.jsonl.MiniJson;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * The AOT cache of an image (JEP 514), trained by running the program as the image will, with the
 * image's own JVM: a cache loads only in the JVM that trained it, down to its system, architecture
 * and build. jkd hands over the base image ({@code image-base}): where this host runs its programs,
 * its files, whose {@code java} runs here; elsewhere, or when it does not start here, a container
 * engine runs the base.
 *
 * <p>What the JVM checks of each jar when it loads the cache is its path as given, its size and its
 * modification time. The program is laid out as in the image, run from the same relative paths, and
 * every file stamped with the time jkd gives an image's files ({@link #LAYER_TIME}).
 */
final class ImageTraining {

    private ImageTraining() {}

    /** The time of every file in an image's layers: one second past the epoch (docs/design/images.md). */
    static final FileTime LAYER_TIME = FileTime.fromMillis(1000);

    /** The cache, beside the program. */
    static final String CACHE_FILE = "app.aot";

    /** The recording the assembling run consumes; never shipped. */
    private static final String CONFIG_FILE = "app.aotconf";

    /** The role of the base image jkd adds, and what lies in it (protocol.RoleImageBase). */
    static final String ROLE_BASE = "image-base";

    /** How long a run may take to settle, and to stop once asked. */
    private static final Duration TRAIN_TIMEOUT = Duration.ofSeconds(300);

    /** How long the platform probe (a pull, then {@code java -version}) may take. */
    private static final Duration PROBE_TIMEOUT = Duration.ofSeconds(300);

    /** How long {@code java -version} gets before a JVM is judged not to run here. */
    private static final Duration VERSION_TIMEOUT = Duration.ofSeconds(60);

    /** The options a person's own environment gives every JVM, which the image's does not have. */
    private static final List<String> JVM_VARIABLES =
            List.of("JAVA_TOOL_OPTIONS", "JDK_JAVA_OPTIONS", "_JAVA_OPTIONS", "JAVA_HOME", "CLASSPATH");

    /** The base image: its name by digest, its platform, and its files where they run here. */
    record Base(String image, String platform, @Nullable Path root) {
        static Base read(Path dir) throws IOException {
            Object said = MiniJson.parse(Files.readString(dir.resolve("base.json")));
            Path root = dir.resolve("root");
            return new Base(
                    String.valueOf(MiniJson.str(said, "image")),
                    String.valueOf(MiniJson.str(said, "platform")),
                    Files.isDirectory(root) ? root : null);
        }
    }

    /**
     * How the program runs: from {@code app}, laid out and stamped as in the image, with the image's
     * flags and variables; {@code own} are the job's variables; {@code engine} the container engine
     * the project or the request names.
     */
    record Program(
            Path app,
            List<String> javaOpts,
            List<String> args,
            Map<String, String> env,
            Map<String, String> own,
            @Nullable String engine) {}

    /** Trains the cache of {@code p} in {@code p.app()} and proves the JVM takes it; answers the file. */
    static Path train(Base base, Program p, Path scratch, Consumer<String> log)
            throws IOException, InterruptedException {
        PathUtil.forEachRegularFile(p.app(), (f, attrs) -> Files.setLastModifiedTime(f, LAYER_TIME));
        Path cache = p.app().resolve(CACHE_FILE);
        Path java = base.root() == null ? null : findJava(base.root(), hostEnv(p.own()));
        if (java != null) {
            log.accept("training the AOT cache with the image's JVM, on this host");
            run(new OnHost(java, p), p, cache, List.of(), log);
            return cache;
        }
        String engine = p.engine() != null ? p.engine() : engineOn(ChildEnv.get(p.own(), "PATH"));
        if (engine == null) {
            throw new IOException("[java.image] aot-cache: the JVM of " + base.image() + " (" + base.platform()
                    + ") does not run on this host, and no container engine (docker, podman, nerdctl) is on PATH to"
                    + " train the cache in: install one, or set aot-cache = false"
                    + " (the image is the same, its start slower)");
        }
        Containers containers = new Containers(engine, ChildEnv.copyOf(p.own()));
        List<String> noCode = containers.probe(base);
        log.accept("training the AOT cache in a container of the base image" + (noCode.isEmpty() ? "" : ", emulated"));
        Path envFile = ContainerEnv.write(scratch.resolve("env"), p.env());
        try {
            run(containers.launcher(base, p, envFile), p, cache, noCode, log);
        } finally {
            if (envFile != null) Files.deleteIfExists(envFile);
        }
        return cache;
    }

    private static void run(
            AotTraining.Launcher launcher, Program p, Path cache, List<String> createFlags, Consumer<String> log)
            throws IOException, InterruptedException {
        AotTraining.trainAotCache(
                launcher,
                p.javaOpts(),
                p.args(),
                new AotTraining.Target(CACHE_FILE, cache),
                new AotTraining.Target(CONFIG_FILE, p.app().resolve(CONFIG_FILE)),
                createFlags,
                TRAIN_TIMEOUT,
                log);
    }

    /** {@code own} without what would change the image's JVM. */
    private static Map<String, String> hostEnv(Map<String, String> own) {
        Map<String, String> env = ChildEnv.copyOf(own);
        JVM_VARIABLES.forEach(env::remove);
        return env;
    }

    /** The image's JVM as a process of this host. */
    private record OnHost(Path java, Program p) implements AotTraining.Launcher {
        @Override
        public List<String> java(String runName) {
            return List.of(java.toString());
        }

        @Override
        public Path cwd() {
            return p.app();
        }

        @Override
        public Map<String, String> env() {
            Map<String, String> env = hostEnv(p.own());
            ChildEnv.putAll(env, p.env());
            return env;
        }

        @Override
        public boolean wholeEnv() {
            return true;
        }
    }

    /**
     * The {@code java} below {@code root} that starts here, the deepest first (a {@code
     * jre/bin/java} is a launcher of the one above it), or null: a base for another C library, or one
     * with no JVM.
     */
    static @Nullable Path findJava(Path root, Map<String, String> env) throws IOException {
        List<Path> found = new ArrayList<>();
        PathUtil.forEachRegularFile(root, (f, attrs) -> {
            if (f.endsWith(Path.of("bin", "java")) && attrs.size() > 0) found.add(f);
        });
        found.sort(Comparator.comparingInt(Path::getNameCount).reversed().thenComparing(Comparator.naturalOrder()));
        for (Path java : found) {
            try {
                ProcessBuilder pb = new ProcessBuilder(java.toString(), "-version").redirectErrorStream(true);
                if (Processes.capture(ChildEnv.replace(pb, env), VERSION_TIMEOUT)
                        .ok()) return java;
            } catch (IOException notHere) {
                // Its loader is not on this host.
            }
        }
        return null;
    }

    /** docker, podman or nerdctl, the first on {@code path}. */
    static @Nullable String engineOn(@Nullable String path) {
        for (String name : List.of("docker", "podman", "nerdctl")) {
            for (String entry : SearchPath.entries(path)) {
                Path dir = SearchPath.path(entry);
                if (dir == null) continue;
                for (String ext : List.of("", ".exe", ".cmd", ".bat")) {
                    if (PathUtil.isRunnable(dir.resolve(name + ext)))
                        return dir.resolve(name + ext).toString();
                }
            }
        }
        return null;
    }

    /** The training runs in containers of a base, by {@code engine} with {@code own} as its environment. */
    record Containers(String engine, Map<String, String> own) {

        /** How much longer than its grace a stop may take: the engine kills the container after it. */
        private static final Duration STOP_SLACK = Duration.ofSeconds(10);

        /**
         * Checks that the base's JVM runs here as its platform, and answers the flags that keep AOT
         * code out of the cache where it runs emulated: the code would be compiled for the emulator's
         * CPU, whose features (the hypervisor bit among them) a real one lacks, and a JVM told to
         * insist on the cache would refuse it.
         */
        List<String> probe(Base base) throws IOException {
            Processes.Captured run = capture(
                    List.of(
                            engine,
                            "run",
                            "--rm",
                            "--platform",
                            base.platform(),
                            base.image(),
                            "java",
                            "-XshowSettings:properties",
                            "-XX:+UnlockDiagnosticVMOptions",
                            "-XX:+PrintFlagsFinal",
                            "-version"),
                    PROBE_TIMEOUT);
            if (run.timedOut())
                throw new IOException("[java.image] aot-cache: " + engine + " did not start " + base.image() + " in "
                        + PROBE_TIMEOUT.toSeconds() + " s");
            String refusal = refusal(name(), base.platform(), run.exit(), run.output());
            if (refusal != null) throw new IOException("[java.image] aot-cache: " + refusal);
            return arch(System.getProperty("os.arch", "")).equals(arch(base.platform()))
                    ? List.of()
                    : noCodeFlags(run.output());
        }

        private String name() {
            return Path.of(engine).getFileName().toString();
        }

        private Processes.Captured capture(List<String> command, Duration timeout) throws IOException {
            return Processes.capture(
                    ChildEnv.replace(new ProcessBuilder(command).redirectErrorStream(true), own), timeout);
        }

        AotTraining.Launcher launcher(Base base, Program p, @Nullable Path envFile) throws IOException {
            Map<String, String> env = ChildEnv.copyOf(own);
            ChildEnv.putAll(env, ContainerEnv.unfit(p.env()));
            String user = rootfulDocker() ? owner(p.app()) : null;
            List<String> mount = mount(p.app().toAbsolutePath(), Files.isDirectory(Path.of("/sys/fs/selinux")));
            return new AotTraining.Launcher() {
                @Override
                public List<String> java(String runName) {
                    return command(base, p, runName, user, envFile, mount);
                }

                @Override
                public Map<String, String> env() {
                    return env;
                }

                @Override
                public boolean wholeEnv() {
                    return true;
                }

                @Override
                public void requestStop(Process process, String runName, Duration grace) {
                    // Signalling the client that streams the output does not reliably reach PID 1 inside.
                    if (!ask(grace.plus(STOP_SLACK), "stop", "--time", String.valueOf(grace.toSeconds()), runName))
                        process.destroy();
                }

                @Override
                public void forceStop(String runName) {
                    ask(STOP_SLACK, "kill", runName);
                }
            };
        }

        /**
         * Everything up to and including {@code java}. The variables' values never appear here
         * ({@link ContainerEnv}): every user of the host can read a command line.
         */
        List<String> command(
                Base base, Program p, String name, @Nullable String user, @Nullable Path envFile, List<String> mount) {
            List<String> cmd =
                    new ArrayList<>(List.of(engine, "run", "--rm", "--platform", base.platform(), "--name", name));
            if (user != null) cmd.addAll(List.of("--user", user));
            cmd.addAll(mount);
            cmd.addAll(List.of("-w", Images.APP_DIR));
            cmd.addAll(ContainerEnv.args(p.env(), envFile));
            cmd.addAll(List.of(base.image(), "java"));
            return cmd;
        }

        /**
         * The program's directory at {@link Images#APP_DIR}. {@code --mount} and not {@code -v}, which
         * splits a path that holds a colon. Its value is one CSV record: a field with a comma or a quote
         * is quoted. With SELinux the directory is relabelled, which docker's {@code --mount} cannot do.
         */
        List<String> mount(Path app, boolean selinux) throws IOException {
            boolean docker = name().startsWith("docker");
            if (selinux && docker) {
                if (app.toString().indexOf(':') >= 0) {
                    throw new IOException("[java.image] aot-cache: docker with SELinux cannot mount " + app
                            + ": its path holds a colon; build in a directory without one, or with podman");
                }
                return List.of("-v", app + ":" + Images.APP_DIR + ":z");
            }
            String source = "source=" + app;
            if (source.indexOf(',') >= 0 || source.indexOf('"') >= 0) {
                source = '"' + source.replace("\"", "\"\"") + '"';
            }
            return List.of(
                    "--mount",
                    "type=bind," + source + ",target=" + Images.APP_DIR + (selinux ? ",relabel=shared" : ""));
        }

        private boolean ask(Duration timeout, String... args) {
            List<String> cmd = new ArrayList<>(List.of(engine));
            cmd.addAll(List.of(args));
            try {
                return !capture(cmd, timeout).timedOut();
            } catch (IOException e) {
                return false;
            }
        }

        /**
         * Whether the engine is a docker whose daemon runs as root: it would write the cache as root,
         * which the build could then neither stamp nor remove. Rootless engines map the container's
         * root to the person, whom {@code --user} would map elsewhere.
         */
        boolean rootfulDocker() {
            if (!name().startsWith("docker")) return false;
            try {
                Processes.Captured run =
                        capture(List.of(engine, "info", "--format", "{{.SecurityOptions}}"), Duration.ofSeconds(5));
                return run.timedOut() || !run.output().contains("rootless");
            } catch (IOException e) {
                return true;
            }
        }

        private static @Nullable String owner(Path file) {
            try {
                return Files.getAttribute(file, "unix:uid") + ":" + Files.getAttribute(file, "unix:gid");
            } catch (IOException | UnsupportedOperationException e) {
                return null;
            }
        }
    }

    /**
     * Reads the platform probe: null when the base's JVM ran as {@code platform}, the reason when the
     * engine cannot run that platform here or ran another's JVM. Any other failure (a pull, a login)
     * is said with what the engine said.
     */
    static @Nullable String refusal(String engine, String platform, int exit, String output) {
        for (String line : output.split("\n")) {
            String t = line.strip();
            if (!t.startsWith("os.arch = ")) continue;
            String ran = arch(t.substring("os.arch = ".length()));
            return ran.equals(arch(platform))
                    ? null
                    : engine + " ran the " + ran + " JVM when asked for " + platform
                            + ", so the cache would be trained for another platform than the image's";
        }
        if (output.toLowerCase(Locale.ROOT).contains("exec format error"))
            return engine + " on this host cannot run " + platform + " programs (exec format error)";
        return "could not start the base image's java for " + platform + " (exit " + exit + "):\n"
                + AotTraining.tail(output);
    }

    /**
     * The flags that keep AOT code out of a cache, from a {@code -XX:+PrintFlagsFinal} listing: every
     * {@code AOT…Caching} switch the JVM has, turned off. None for a JVM without them, which stores
     * no code to begin with.
     */
    static List<String> noCodeFlags(String flagsFinal) {
        List<String> off = new ArrayList<>();
        for (String line : flagsFinal.split("\n")) {
            String[] f = line.strip().split("\\s+");
            if (f.length >= 3 && f[0].equals("bool") && f[1].matches("AOT\\w*Caching") && f[2].equals("="))
                off.add("-XX:-" + f[1]);
        }
        if (!off.isEmpty()) off.addFirst("-XX:+UnlockDiagnosticVMOptions");
        return List.copyOf(off);
    }

    /** The architecture of {@code os/arch}, or of a JVM's {@code os.arch}, as an image names it. */
    static String arch(String platform) {
        String a = platform.substring(platform.indexOf('/') + 1).strip().toLowerCase(Locale.ROOT);
        return switch (a) {
            case "x86_64" -> "amd64";
            case "aarch64" -> "arm64";
            default -> a;
        };
    }

    /** The job's environment, or the worker's for a job that has none. */
    static Map<String, String> jobEnv(PackWorkerMain.Exec x) {
        Map<String, String> job = x.jobEnv();
        return job == null ? ProcessEnv.all() : job;
    }

    /**
     * How the training runs' variables reach a container without showing on the engine's command
     * line: an owner-only file it reads with {@code --env-file}, one {@code NAME=VALUE} line each,
     * which docker, podman and nerdctl read literally. A value a line cannot carry intact (a line
     * break, white space at its end, which nerdctl trims, more than their line readers take) is named
     * with {@code -e NAME} and read from the engine's own environment.
     */
    static final class ContainerEnv {

        private ContainerEnv() {}

        /** A line under this many bytes fits the 64 KiB line reader of every engine. */
        private static final int MAX_LINE_BYTES = 60_000;

        private static void checkName(String name) throws IOException {
            boolean bad = name.isEmpty() || name.startsWith("#") || name.indexOf('=') >= 0 || name.indexOf('\0') >= 0;
            if (bad || name.chars().anyMatch(Character::isWhitespace))
                throw new IOException("[image] env: a container cannot be given a variable named `" + name + "`");
        }

        static boolean fitsFile(String name, String value) {
            if (value.indexOf('\n') >= 0 || value.indexOf('\r') >= 0) return false;
            if (!value.isEmpty()) {
                int last = value.codePointBefore(value.length());
                if (Character.isWhitespace(last) || Character.isSpaceChar(last) || last == 0x85) return false;
            }
            return (name + "=" + value).getBytes(StandardCharsets.UTF_8).length < MAX_LINE_BYTES;
        }

        static Map<String, String> unfit(Map<String, String> env) {
            Map<String, String> out = new LinkedHashMap<>(env);
            env.forEach((name, value) -> {
                if (fitsFile(name, value)) out.remove(name);
            });
            return out;
        }

        /** The variables that fit, in a new owner-only file in {@code dir}; null when none does. */
        static @Nullable Path write(Path dir, Map<String, String> env) throws IOException {
            StringBuilder lines = new StringBuilder();
            for (Map.Entry<String, String> e : env.entrySet()) {
                checkName(e.getKey());
                if (fitsFile(e.getKey(), e.getValue()))
                    lines.append(e.getKey()).append('=').append(e.getValue()).append('\n');
            }
            if (lines.isEmpty()) return null;
            Path file = dir.resolve("training.vars");
            OwnerOnlyFiles.write(dir, file, lines.toString());
            return file;
        }

        static List<String> args(Map<String, String> env, @Nullable Path file) {
            List<String> out = new ArrayList<>();
            if (file != null)
                out.addAll(List.of("--env-file", file.toAbsolutePath().toString()));
            for (String name : unfit(env).keySet()) out.addAll(List.of("-e", name));
            return out;
        }
    }
}
