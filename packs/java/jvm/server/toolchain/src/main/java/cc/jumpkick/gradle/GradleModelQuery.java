// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.PassthroughEnv;
import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.compat.ToolProgress;
import cc.jumpkick.compat.ToolProvisioning;
import cc.jumpkick.compat.ToolRegistry;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Forks;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.PickedUpOptions;
import cc.jumpkick.host.Processes;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.http.Http;
import cc.jumpkick.jdk.InstalledJdk;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jdk.JdkEnsure;
import cc.jumpkick.jdk.JdkInstallListener;
import cc.jumpkick.mvn.PomImporter;
import cc.jumpkick.resolver.stall.StallWatch;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.List;
import java.util.Locale;
import java.util.concurrent.TimeUnit;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * Reads a Gradle build's project model by running Gradle itself in a fork: the distribution the
 * wrapper names (else jk's default) is provisioned the way {@code jk gradle} provisions it — a
 * verified download, or a healthy install already on the machine — and launched on a JDK it can
 * run on, with the init script {@code jk-import-model.init.gradle} that writes the evaluated model
 * as JSON — a JDK provisioned first when none installed falls in the distribution's range. The
 * engine's heap holds none of Gradle; the init script's {@code jk-import:} lines count the projects
 * configured and described, and a fork whose output stands still for the resolve stall window is
 * stopped and refused with what it was doing, as a lock's resolve is.
 */
public final class GradleModelQuery implements GradleBuildImport.ModelSource {

    /** The launcher command, the JDK it runs on, and the words the progress line uses for it. */
    public record Launch(List<String> command, @Nullable Path javaHome, String label) {}

    /** Provisions Gradle for {@code buildRoot} and says how to run it; {@code progress} hears what was provisioned. */
    public interface Launcher {
        Launch launch(Path buildRoot, Consumer<String> progress) throws IOException, InterruptedException;
    }

    /** The init script, on the engine's classpath. */
    static final String INIT_SCRIPT = "/cc/jumpkick/gradle/jk-import-model.init.gradle";

    /** The task the init script registers on the root project. */
    static final String MODEL_TASK = ":jkImportModel";

    /** How many of the fork's last lines the failure message may quote. */
    private static final int TAIL_LINES = 40;

    private final Launcher launcher;
    private final Path tmpDir;
    private final Clock clock;
    private final long stallWindowMs;

    GradleModelQuery(Launcher launcher, Path tmpDir, Clock clock, long stallWindowMs) {
        this.launcher = launcher;
        this.tmpDir = tmpDir;
        this.clock = clock;
        this.stallWindowMs = stallWindowMs;
    }

    /**
     * The query the engine runs: Gradle provisioned under {@code toolsRoot} through {@code http},
     * scratch files under {@code tmpDir}, the stall window from {@code JK_RESOLVE_TIMEOUT_MS}.
     */
    public static GradleModelQuery provisioning(
            Path toolsRoot, Http http, ToolProvisioning.Policy policy, Path tmpDir) {
        return provisioning(toolsRoot, http, policy, tmpDir, ToolProgress.NONE);
    }

    /** As above, drawing the Gradle distribution's download on {@code downloads}. */
    public static GradleModelQuery provisioning(
            Path toolsRoot, Http http, ToolProvisioning.Policy policy, Path tmpDir, ToolProgress downloads) {
        return new GradleModelQuery(
                provisioningLauncher(toolsRoot, http, policy, downloads),
                tmpDir,
                Clock.SYSTEM,
                StallWatch.envWindowMs());
    }

    /**
     * As above, the distribution's download through {@code fetcher} (a daemon that holds the
     * network), and Gradle's user home at {@code gradleUserHome} when it is not null ({@code
     * --gradle-user-home}) with this process's {@code user.home}: a host whose {@code user.home} is
     * not the account's keeps Gradle's caches and daemon logs there too.
     */
    public static GradleModelQuery provisioning(
            Path toolsRoot,
            Http http,
            ToolProvisioning.Policy policy,
            Path tmpDir,
            ToolProvisioning.Fetcher fetcher,
            @Nullable Path gradleUserHome) {
        return new GradleModelQuery(
                provisioningLauncher(toolsRoot, http, policy, ToolProgress.NONE, fetcher, gradleUserHome),
                tmpDir,
                Clock.SYSTEM,
                StallWatch.envWindowMs());
    }

    private static Launcher provisioningLauncher(
            Path toolsRoot, Http http, ToolProvisioning.Policy policy, ToolProgress downloads) {
        return provisioningLauncher(toolsRoot, http, policy, downloads, ToolProvisioning.Fetcher.DIRECT, null);
    }

    private static Launcher provisioningLauncher(
            Path toolsRoot,
            Http http,
            ToolProvisioning.Policy policy,
            ToolProgress downloads,
            ToolProvisioning.Fetcher fetcher,
            @Nullable Path gradleUserHome) {
        return (buildRoot, progress) -> {
            ToolDistribution dist = new GradleResolver().resolve(buildRoot);
            ToolProvisioning.Result result = ToolProvisioning.provision(
                    dist, new ToolRegistry(toolsRoot.toAbsolutePath()), http, policy, downloads, fetcher);
            if (result.source() != ToolProvisioning.Result.Source.CACHED) {
                progress.accept("Gradle " + dist.version() + " "
                        + result.source().name().toLowerCase(Locale.ROOT)
                        + (result.verification().isEmpty() ? "" : " · " + result.verification()));
            }
            Path runningHome = JavaHomes.runningJavaHome();
            GradleJvmCompatibility.Pick jdk = GradleJvmCompatibility.pick(
                    dist.version(),
                    runningHome,
                    Runtime.version().feature(),
                    () -> JdkEnsure.sharedRegistry(null, null).listHits(),
                    major -> installJdk(major, dist.version(), progress));
            List<String> command =
                    new ArrayList<>(List.of(result.tool().binary().toString()));
            if (gradleUserHome != null) {
                command.addAll(List.of(
                        "--gradle-user-home",
                        gradleUserHome.toString(),
                        // mavenLocal() reads the settings.xml of the build's own user.home.
                        "-Duser.home=" + System.getProperty("user.home")));
            }
            return new Launch(
                    List.copyOf(command), jdk.javaHome(), "Gradle " + dist.version() + " on JDK " + jdk.major());
        };
    }

    /**
     * Provision JDK {@code major} for Gradle {@code gradleVersion} into the managed JDK root, as a
     * manifest's {@code jdk} pin is provisioned; the download and extract are progress lines.
     */
    private static Path installJdk(int major, String gradleVersion, Consumer<String> progress)
            throws IOException, InterruptedException {
        progress.accept("Gradle " + gradleVersion + " runs on no installed JDK · provisioning JDK " + major);
        InstalledJdk installed = JdkEnsure.install(String.valueOf(major), progress, new JdkInstallListener() {
            @Override
            public void onDownloadStart(String label, long totalBytes) {
                progress.accept("downloading " + label + (totalBytes > 0 ? " (" + (totalBytes >> 20) + " MiB)" : ""));
            }

            @Override
            public void onExtractStart(String label) {
                progress.accept("installing " + label);
            }

            @Override
            public void onInstalled(InstalledJdk jdk) {
                progress.accept("JDK " + major + " installed at " + jdk.home());
            }
        });
        return installed.home();
    }

    @Override
    public String read(Path buildRoot, List<String> pluginIds, ImportProgress progress) throws IOException {
        Launch launch;
        try {
            launch = launcher.launch(buildRoot, progress::milestone);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IOException("interrupted while provisioning Gradle", e);
        }
        Files.createDirectories(tmpDir);
        Path work = Files.createTempDirectory(tmpDir, "jk-gradle-import-");
        try {
            Path init = work.resolve("jk-import-model.init.gradle");
            try (InputStream in = GradleModelQuery.class.getResourceAsStream(INIT_SCRIPT)) {
                if (in == null) throw new IOException("init script " + INIT_SCRIPT + " is not on the classpath");
                Files.copy(in, init, StandardCopyOption.REPLACE_EXISTING);
            }
            Path out = work.resolve("model.json");
            Path rules = work.resolve("rules.json");
            Files.writeString(rules, PluginRules.readsJson(PluginRules.forBuild(buildRoot)), StandardCharsets.UTF_8);
            List<String> command = new ArrayList<>(launch.command());
            command.addAll(List.of(
                    "--init-script",
                    init.toString(),
                    "--no-daemon",
                    "--console=plain",
                    // An import evaluates someone's build: a Develocity build scan it configures
                    // (mockito's publishes every run) would send this machine's build to a server.
                    "--no-scan",
                    "-Dorg.gradle.configuration-cache=false",
                    // Isolated Projects needs the configuration cache, and refuses an init script
                    // that reads every project.
                    "-Dorg.gradle.unsafe.isolated-projects=false",
                    "-Dorg.gradle.configureondemand=false",
                    "-Dorg.gradle.welcome=never",
                    // A build whose logic is Kotlin (buildSrc, a kotlin-dsl included build) compiles
                    // it while configuring: in Gradle's own single-use daemon, which ends with this
                    // command, not in a Kotlin daemon that outlives it (mockito's held 1.2 GiB into
                    // the build after the import).
                    "-Pkotlin.compiler.execution.strategy=in-process",
                    "-Dkotlin.compiler.execution.strategy=in-process",
                    "-Pjk.import.out=" + out,
                    "-Pjk.import.plugins=" + String.join(",", pluginIds),
                    "-Pjk.import.rules=" + rules,
                    MODEL_TASK));
            progress.milestone(launch.label() + " · evaluating " + buildRoot.getFileName());
            progress.detail("configuring " + buildRoot.getFileName());
            ProcessBuilder pb =
                    new ProcessBuilder(command).directory(buildRoot.toFile()).redirectErrorStream(true);
            // A minimal part of the shell that ran `jk import` (ImportEnv): the build is the
            // project's own code, run only to read its model. Its tools' own files (Gradle's user
            // home, settings.xml) still hold a repository's login; a variable only when the user
            // names it in their own configuration.
            ChildEnv.replace(pb, ImportEnv.of(BuildEnv.callerEnv()));
            PassthroughEnv.apply(pb.environment(), launch.javaHome());
            Run run = run(pb, buildRoot, launch.label(), new ProjectCounter(progress));
            if (run.exit() != 0) {
                throw new IOException("Gradle exited " + run.exit() + " evaluating " + buildRoot + " (" + launch.label()
                        + "): " + run.failure());
            }
            if (!Files.isRegularFile(out)) {
                throw new IOException(
                        "Gradle finished without writing the project model of " + buildRoot + ": " + run.failure());
            }
            return Files.readString(out, StandardCharsets.UTF_8);
        } finally {
            PathUtil.deleteRecursively(work);
        }
    }

    /** The fork's exit status and the tail of what it printed. */
    private record Run(int exit, List<String> tail) {
        /** Gradle's {@code * What went wrong:} section when it printed one, else the last lines. */
        String failure() {
            int from = -1;
            int to = tail.size();
            for (int i = 0; i < tail.size(); i++) {
                if (tail.get(i).startsWith("* What went wrong")) from = i + 1;
                else if (from >= 0 && tail.get(i).startsWith("* Try:")) {
                    to = i;
                    break;
                }
            }
            List<String> lines = from >= 0
                    ? tail.subList(from, to)
                    : PickedUpOptions.drop(tail.subList(Math.max(0, tail.size() - 8), tail.size()));
            return String.join(
                    " ",
                    lines.stream().map(String::trim).filter(l -> !l.isEmpty()).toList());
        }
    }

    /**
     * The init script's {@code jk-import:} lines as stage progress: two units per project, one
     * when Gradle has configured it and one when its classpaths are resolved and described.
     */
    static final class ProjectCounter {
        private static final String PREFIX = "jk-import: ";
        private final ImportProgress progress;
        private int total;
        private int configured;
        private int described;

        ProjectCounter(ImportProgress progress) {
            this.progress = progress;
        }

        void line(String line) {
            if (!line.startsWith(PREFIX)) return;
            String rest = line.substring(PREFIX.length()).trim();
            int space = rest.indexOf(' ');
            if (space <= 0) return;
            String kind = rest.substring(0, space);
            String arg = rest.substring(space + 1).trim();
            switch (kind) {
                case "projects" -> {
                    try {
                        total = Integer.parseInt(arg);
                        progress.grow(2 * total);
                    } catch (NumberFormatException ignored) {
                        // a line the script did not write
                    }
                }
                case "evaluated" -> {
                    configured++;
                    progress.advance(1);
                    progress.detail("configured " + arg + count(configured));
                }
                case "described" -> {
                    described++;
                    progress.advance(1);
                    progress.detail("resolved " + arg + count(described));
                }
                default -> {}
            }
        }

        private String count(int done) {
            return total > 0 ? " (" + done + "/" + total + ")" : "";
        }
    }

    /** Output pump state: the fork's line count and the moment it last advanced, read by the wait loop. */
    private static final class Output {
        private final Deque<String> tail = new ArrayDeque<>();
        private volatile long lastAdvanceNanos;
        private volatile String lastLine = "";

        synchronized void line(String line, long nowNanos) {
            if (tail.size() == TAIL_LINES) tail.removeFirst();
            tail.addLast(line);
            lastLine = line;
            lastAdvanceNanos = nowNanos;
        }

        synchronized List<String> lines() {
            return new ArrayList<>(tail);
        }
    }

    /**
     * Run the fork to its end, or destroy it when the request is cancelled or its output has stood
     * still for the stall window — that refusal opens with {@link PomImporter#BUDGET_EXCEEDED} and
     * names the build and the last line the fork printed.
     */
    private Run run(ProcessBuilder pb, Path buildRoot, String label, ProjectCounter counter) throws IOException {
        Process process = Forks.start(pb);
        Output output = new Output();
        output.lastAdvanceNanos = clock.nanos();
        Thread pump = SessionContext.startPlatform("jk-gradle-import-pump", () -> pump(process, output, counter));
        long windowNanos = stallWindowMs <= 0 ? 0L : TimeUnit.MILLISECONDS.toNanos(stallWindowMs);
        try {
            while (!process.waitFor(200, TimeUnit.MILLISECONDS)) {
                if (SessionContext.current().cancelled()) {
                    Processes.killTree(process);
                    throw new IOException("import cancelled while Gradle was evaluating " + buildRoot);
                }
                long still = clock.nanos() - output.lastAdvanceNanos;
                if (windowNanos > 0 && still > windowNanos) {
                    Processes.killTree(process);
                    String last = output.lastLine;
                    throw new IOException(PomImporter.BUDGET_EXCEEDED + "no Gradle output for "
                            + TimeUnit.NANOSECONDS.toSeconds(still) + " s while evaluating " + buildRoot + " (" + label
                            + ")" + (last.isEmpty() ? "" : "; last line: " + last.trim())
                            + "; JK_RESOLVE_TIMEOUT_MS sets this limit");
                }
            }
            pump.join(TimeUnit.SECONDS.toMillis(5));
            return new Run(process.exitValue(), output.lines());
        } catch (InterruptedException e) {
            Processes.killTree(process);
            Thread.currentThread().interrupt();
            throw new IOException("interrupted while Gradle was evaluating " + buildRoot, e);
        } finally {
            if (process.isAlive()) Processes.killTree(process);
            try {
                process.getInputStream().close();
            } catch (IOException ignored) {
            }
        }
    }

    private void pump(Process process, Output output, ProjectCounter counter) {
        try (BufferedReader reader =
                new BufferedReader(new InputStreamReader(process.getInputStream(), StandardCharsets.UTF_8))) {
            String line;
            while ((line = reader.readLine()) != null) {
                output.line(line, clock.nanos());
                counter.line(line);
            }
        } catch (IOException ignored) {
            // The fork closed its end; the wait loop has the exit status.
        }
    }
}
