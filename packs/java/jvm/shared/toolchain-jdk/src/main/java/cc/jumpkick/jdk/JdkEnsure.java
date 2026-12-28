// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.WorkspaceScan;
import cc.jumpkick.discovery.MiseProbe;
import cc.jumpkick.discovery.Probes;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Os;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ConcurrentMap;
import java.util.function.Consumer;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * Resolve-or-install a project JDK for {@code jk sync} via {@link JdkResolution}. Missing pins
 * install from the JetBrains feed; bootstrap install becomes the default. Not subject to
 * {@code --force} — re-resolve by uninstalling explicitly.
 */
public final class JdkEnsure {

    private JdkEnsure() {}

    /** Installs the JDK {@code spec} names, with a progress sink for the download and extract. */
    public static InstalledJdk install(String spec, Consumer<String> warn, JdkInstallListener progress)
            throws IOException, InterruptedException {
        // The shared instance, so the install refreshes the memo every later ensure resolves against.
        return install(
                spec,
                sharedRegistry(null, null),
                new JdkCatalogClient().onWarning(warn).fetch(),
                progress);
    }

    /**
     * Where jk keeps the JDKs below {@link SupportedJdk#MIN_MAJOR} it fetched to run a tool on: among
     * its tools, a root no probe of a project's JDK reads.
     */
    private static JdkRegistry toolJdks() {
        return new JdkRegistry(JkDirs.tools().resolve("jdks"));
    }

    /** Every JDK on this machine a tool may run on, of any release: the ones jk keeps for tools last. */
    public static List<JdkHit> toolHits() {
        List<JdkHit> hits = new ArrayList<>(sharedRegistry(null, null).listEveryHit());
        hits.addAll(toolJdks().listEveryHit());
        return hits;
    }

    /**
     * Installs JDK {@code major} for a tool that runs on nothing else here. One jk builds on is
     * installed as any is ({@link #install}); an older one is kept with jk's tools, where no
     * project is offered it.
     */
    public static InstalledJdk installForTool(int major, Consumer<String> warn, JdkInstallListener progress)
            throws IOException, InterruptedException {
        String spec = String.valueOf(major);
        if (SupportedJdk.isSupported(major)) return install(spec, warn, progress);
        return install(spec, toolJdks(), new JdkCatalogClient().onWarning(warn).fetchEvery(), progress);
    }

    /**
     * One {@link JdkRegistry} per JDK root, {@linkplain #gradlePropertiesRoot build root} and request
     * probe environment ({@link #REQUEST_PROBE_ENV}), for the life of the process.
     *
     * <p>The registry's hit-list memo is a per-instance field. {@code ensure} is called
     * <em>per module</em>; a fresh registry each time would cold-scan eleven probes (jk dir, SDKMAN,
     * mise, IntelliJ, {@code $JAVA_HOME}, {@code PATH}, plus a {@code release} file parse per
     * candidate) — about 65 metadata operations — on facts that cannot change mid-build.
     *
     * <p>Sharing is safe because the registry already has the invalidation hook this needs:
     * {@link JdkRegistry#refresh()} drops the memo after an install or uninstall, and every later
     * caller sees that drop; the memo also lapses when the root changes and after 30 s. The request's
     * {@code JAVA_HOME} and mise directory are part of the key: a memo filled under one request's
     * environment, a shell naming no JAVA_HOME say, once answered the next request's, so whether a
     * build found a JDK depended on who listed first.
     *
     * <p>Without an override the root is the request's managed JDK root: the {@code JK_JDKS_DIR}
     * of the shell running {@code jk} when it set one (it rides the request's client env), else
     * this process's own — never only the daemon's, whose shell may keep its runtimes elsewhere
     * than the client that just pre-flighted the download. The host probes stay in the chain
     * either way; only an explicit override walks its one directory alone.
     */
    public static JdkRegistry sharedRegistry(@Nullable Path jdksDirOverride, @Nullable Path projectDir) {
        Path root = (jdksDirOverride != null ? jdksDirOverride : requestJdksRoot())
                .toAbsolutePath()
                .normalize();
        if (jdksDirOverride != null) return shared(new Key(root, null, List.of()), k -> new JdkRegistry(root));
        Path buildRoot = gradlePropertiesRoot(projectDir);
        return shared(
                new Key(root, buildRoot, requestProbeEnv()),
                k -> new JdkRegistry(root, Probes.defaultChain(root, buildRoot)));
    }

    /**
     * The names the probe chain reads from the request's environment rather than this process's:
     * {@code JAVA_HOME} ({@link cc.jumpkick.discovery.EnvVarProbe}, at listing time) and mise's data
     * directory ({@link cc.jumpkick.discovery.MiseProbe}, when the chain is made). The JDK root is
     * the request's already, and the other probes read this process's environment.
     */
    static final List<String> REQUEST_PROBE_ENV = List.of("JAVA_HOME", "MISE_DATA_DIR", MiseProbe.DATA_HOME_ENV);

    /**
     * This request's values of {@link #REQUEST_PROBE_ENV}, in order, unset as null: part of a shared
     * registry's identity, so a listing made under one request's environment never answers a request
     * whose environment names other JDKs.
     */
    private static List<@Nullable String> requestProbeEnv() {
        List<@Nullable String> values = new ArrayList<>(REQUEST_PROBE_ENV.size());
        for (String name : REQUEST_PROBE_ENV) values.add(BuildEnv.get(name));
        return values;
    }

    /**
     * {@code key}'s registry, made by {@code make} on a miss. Past {@link #MAX_REGISTRIES} the table
     * is dropped whole: every request's JDK root and every Gradle build with properties keys one, and
     * a registry dropped while a build holds it serves that build to the end.
     */
    private static JdkRegistry shared(Key key, Function<Key, JdkRegistry> make) {
        if (REGISTRIES.size() >= MAX_REGISTRIES && !REGISTRIES.containsKey(key)) REGISTRIES.clear();
        return REGISTRIES.computeIfAbsent(key, make);
    }

    /**
     * The root of the build {@code projectDir} belongs to when a {@code gradle.properties} sits
     * there, whose installation lists discovery then reads; null otherwise, so every build without
     * one shares a registry.
     */
    static @Nullable Path gradlePropertiesRoot(@Nullable Path projectDir) {
        if (projectDir == null) return null;
        Path buildRoot = WorkspaceScan.owningRoot(projectDir)
                .orElse(projectDir.toAbsolutePath().normalize());
        return Files.isRegularFile(buildRoot.resolve("gradle.properties")) ? buildRoot : null;
    }

    /**
     * A shared registry's identity: its JDK root, the build root whose properties it reads, and the
     * request's values of the environment the probes read ({@link #requestProbeEnv}).
     */
    private record Key(Path root, @Nullable Path buildRoot, List<@Nullable String> probeEnv) {}

    /** The managed JDK root for this request: the caller's shell first, then this process's. */
    private static Path requestJdksRoot() {
        Map<String, String> clientEnv =
                Objects.requireNonNullElse(SessionContext.current().clientEnv(), Map.of());
        Function<String, @Nullable String> env = name -> {
            String fromClient = clientEnv.get(name);
            return fromClient != null ? fromClient : JkDirs.env(name);
        };
        return JkDirs.of(env, System.getProperty("user.home")).jdksDir();
    }

    private static final ConcurrentMap<Key, JdkRegistry> REGISTRIES = new ConcurrentHashMap<>();

    /** Registries kept before the table is dropped whole; see {@link #shared}. */
    static final int MAX_REGISTRIES = 64;

    /** How many shared registries this process holds. Test seam. */
    static int sharedRegistryCount() {
        return REGISTRIES.size();
    }

    /** Test seam: forget every shared registry, so the next ensure re-probes the host. */
    public static void resetSharedRegistries() {
        REGISTRIES.clear();
    }

    private static InstalledJdk install(
            String spec, JdkRegistry registry, JdkCatalog catalog, JdkInstallListener progress)
            throws IOException, InterruptedException {
        if (!HostPlatform.supported()) {
            throw new IOException("host "
                    + Os.name()
                    + "/"
                    + System.getProperty("os.arch")
                    + " is not covered by the JetBrains JDK feed (set JAVA_HOME explicitly)");
        }
        // selectPreferred biases a vendor-unqualified spec to jk's vendor order
        // and resolves range specs (">=26") to the lowest available major.
        Optional<JdkCatalog.Entry> entry =
                JdkSelector.selectPreferred(catalog, spec, HostPlatform.currentOs(), HostPlatform.currentArch());
        if (entry.isEmpty()) {
            throw new IOException("the JetBrains JDK feed has no JDK " + spec + " for " + HostPlatform.currentOs() + "/"
                    + HostPlatform.currentArch());
        }
        JdkCatalog.Entry chosen = entry.get();
        String name = JdkProgressLabel.compactName(chosen);
        JdkInstallListener sink = progress == null ? JdkInstallListener.NO_OP : progress;
        JdkInstallListener named = new JdkInstallListener() {
            @Override
            public void onDownloadStart(String ignored, long totalBytes) {
                sink.onDownloadStart(name, totalBytes);
            }

            @Override
            public void onDownloadProgress(long readBytes, long totalBytes) {
                sink.onDownloadProgress(readBytes, totalBytes);
            }

            @Override
            public void onExtractStart(String ignored) {
                sink.onExtractStart(name);
            }

            @Override
            public void onInstalled(InstalledJdk jdk) {
                sink.onInstalled(jdk);
            }

            @Override
            public void onAlreadyInstalled(InstalledJdk jdk) {
                sink.onAlreadyInstalled(jdk);
            }
        };
        return new JdkService().install(chosen, registry, false, named);
    }
}
