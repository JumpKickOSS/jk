// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.JavaTable;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.TomlScan;
import cc.jumpkick.config.WorkspaceScan;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.lock.JdkPin;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JdkTable;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Optional;
import java.util.Properties;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * Resolves the JDK home for a Java launch: project pin via {@link JdkResolution#resolveForHook},
 * else {@link #runningJavaHome()}. Shared by CLI exec paths and engine compile so they agree.
 */
public final class JavaHomes {

    private JavaHomes() {}

    /**
     * Tell a child JVM which JDK it is running under, by setting {@code JAVA_HOME} on {@code pb}.
     *
     * <p>A child that inherits this process's environment inherits its {@code JAVA_HOME}, and
     * inside a resident engine that names whichever JDK the shell that started the daemon had —
     * not the one the child is executing. The two disagreeing is a fault line: anything the child
     * runs that reads the variable (a compiler plugin, a script, a nested launcher) is told about
     * a different JDK than the one it is in.
     *
     * <p>{@code WorkerEnv.withJavaHome} is the same rule for a worker composed through
     * {@code WorkerEnv}. This one is for a fork that builds its own {@link ProcessBuilder}.
     */
    public static ProcessBuilder underJdk(ProcessBuilder pb, Path javaHome) {
        ChildEnv.put(pb, "JAVA_HOME", javaHome.toAbsolutePath().toString());
        return pb;
    }

    public static Path resolveJavaHome(Path projectDir) {
        return resolveJavaHome(projectDir, JdkEnsure.sharedRegistry(null, projectDir));
    }

    /**
     * As {@link #resolveJavaHome(Path)} with a caller-owned registry, so one probe scan serves
     * both this walk and whatever the caller does next with the same registry.
     */
    public static Path resolveJavaHome(Path projectDir, JdkRegistry registry) {
        JdkPin required = null;
        try {
            Lockfile lock = readLockSoft(projectDir);
            required =
                    LockPinMatch.withRequirement(lock == null ? null : lock.jdk(), JdkRequirementScan.of(projectDir));
            JkBuild build = readBuildSoft(projectDir);
            // The request's environment, not the daemon's.
            Function<String, @Nullable String> env = BuildEnv.forModule(projectDir);
            JdkResolution.Request req = new JdkResolution.Request(
                    projectDir,
                    SessionContext.current().jdkSpec(),
                    null,
                    required,
                    (build != null && build.project() != null) ? build.project().jdk() : null,
                    (build != null && build.project() != null) ? build.project().javaRelease() : 0,
                    SessionContext.current().javaHome(),
                    env::apply);
            // Non-installing walk of the canonical order — JdkEnsure already
            // installed any pin during sync, so this just locates it. Falls back
            // to the running JVM when nothing resolves.
            JdkResolution.Resolved r = JdkResolution.resolveForHook(req, registry, JdkInventory.current());
            if (r.jdkOpt().isPresent()) return r.jdkOpt().get().home();
        } catch (RuntimeException e) {
            // fall through to the running JVM
            Log.debug("resolveJavaHome: fall through to the running JVM", e);
        }
        Path running = runningJavaHome();
        if (required != null && required.hasRequirement()) {
            // A requirement nothing installed meets is never settled by jk's own runtime.
            Optional<JdkHit> own = LockPinMatch.hitFor(running, registry.listHits());
            if (own.isEmpty() || !LockPinMatch.satisfies(own.get(), required)) {
                throw new IllegalStateException("the project requires JDK " + LockPinMatch.requirementText(required)
                        + " (jdk required = true) and no installed JDK meets it: jk jdk install "
                        + LockPinMatch.installSpec(required));
            }
        }
        return running;
    }

    private static @Nullable Lockfile readLockSoft(Path projectDir) {
        try {
            Path lock = LockPaths.lockFile(projectDir);
            return Files.isRegularFile(lock) ? LockfileReader.read(lock) : null;
        } catch (Exception e) {
            return null;
        }
    }

    private static final String LEVEL = JavaTable.key(JavaTable.VERSION);

    /** Bootstrap jdk/java pins for {@code projectDir}, workspace-inherited. Test-visible. */
    static @Nullable JkBuild readBuildSoft(Path projectDir) {
        try {
            Path toml = ManifestPaths.manifestIn(projectDir);
            if (!Files.isRegularFile(toml)) return null;
            var scan = TomlScan.scan(toml, JdkRequirementScan.VENDOR, JdkRequirementScan.VERSION, LEVEL);
            String jdk =
                    JdkTable.resolverSpec(scan.get(JdkRequirementScan.VENDOR), scan.get(JdkRequirementScan.VERSION));
            String java = scan.get(LEVEL);
            if (isBlank(jdk) || isBlank(java)) {
                // A workspace member auto-inherits jdk/java from its root. Mirror it per key —
                // same bootstrap pattern as ProjectIdentity.coordOf's group inheritance.
                var root = WorkspaceScan.findRoot(projectDir);
                if (root.isPresent()) {
                    var rootScan = TomlScan.scan(
                            ManifestPaths.manifestIn(root.get()),
                            JdkRequirementScan.VENDOR,
                            JdkRequirementScan.VERSION,
                            LEVEL);
                    if (isBlank(jdk))
                        jdk = JdkTable.resolverSpec(
                                rootScan.get(JdkRequirementScan.VENDOR), rootScan.get(JdkRequirementScan.VERSION));
                    if (isBlank(java)) java = rootScan.get(LEVEL);
                }
            }
            int release = 0;
            if (java != null && !java.isBlank()) {
                try {
                    release = Integer.parseInt(java.strip());
                } catch (NumberFormatException ignored) {
                    // leave 0 — resolver falls back
                }
            }
            return JkBuild.of(Project.builder("local", "local", "0")
                    .jdk(jdk)
                    .java(release)
                    .build());
        } catch (Exception e) {
            return null;
        }
    }

    private static boolean isBlank(@Nullable String s) {
        return s == null || s.isBlank();
    }

    /**
     * The feature (major) version of the JDK at {@code javaHome}, read from its {@code release}
     * file; {@code 0} when the file is missing or unreadable.
     */
    public static int featureVersion(Path javaHome) {
        Path release = javaHome.resolve("release");
        if (!Files.isRegularFile(release)) return 0;
        Properties props = new Properties();
        try (var in = Files.newInputStream(release)) {
            props.load(in);
        } catch (IOException e) {
            return 0;
        }
        return Project.majorOf(props.getProperty("JAVA_VERSION", "").replace("\"", ""));
    }

    /**
     * The JDK that's hosting the current jk process, or {@code $JAVA_HOME} when running under GraalVM
     * native-image (which doesn't expose {@code java.home}). Used as the last-resort fallback when no
     * project JDK is pinned; throws an explanatory error if neither is available.
     */
    public static Path runningJavaHome() {
        String home = System.getProperty("java.home");
        // Ambient on purpose, and not the defect: the question is which JVM *this process*
        // runs on, not which JDK the request asked for. Inside the engine `java.home` is always set,
        // so the fallback only fires in the native CLI — where the process is the caller's shell and
        // its own environment is the right answer.
        if (home == null || home.isBlank()) home = ProcessEnv.get("JAVA_HOME");
        if (home == null || home.isBlank()) {
            throw new IllegalStateException("no JDK found; add a .jdk-version file or set JAVA_HOME");
        }
        return Path.of(home);
    }
}
