// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.nio.file.Path;
import java.util.Objects;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * Resolves JumpKick's on-disk layout. Everything jk owns lives under one home directory,
 * {@code $HOME/.jk}, on every platform.
 *
 * <pre>
 * $HOME/.jk/
 *   config.toml   global user config
 *   bin/          PATH launchers: jk, jkx, tool shims
 *   cache/        action cache, CAS, hash memos, per-project scratch
 *   config/       per-app config, &lt;bin&gt;/config.toml
 *   creds/        forge tokens (creds/forge) and per-repo credentials (creds/repo)
 *   lib/          live engine jar, installed fat/minified app jars
 *   state/        engine sockets, builds, JDK inventory, tmp
 *   store/        repos, tools, templates, completions, jdks.json, libs.global.toml
 * </pre>
 *
 * <p>All root overrides must be absolute; relative values are rejected rather than resolved
 * against the caller's working directory. {@code JK_HOME} moves the whole tree. Three roots also take an individual override —
 * {@code JK_STORE_DIR}, {@code JK_CACHE_DIR}, {@code JK_STATE_DIR} — because they are the large
 * ones and putting them on another filesystem is a legitimate ask; each wins over {@code JK_HOME}.
 * Managed JDKs are the one thing deliberately outside the home tree: they share IntelliJ's root so
 * the IDE and jk see the same runtimes ({@link #jdksDir()}, {@code JK_JDKS_DIR}).
 *
 * <p>The settings come in two layers: the {@code jk.env.<NAME>} system properties — the
 * <em>overlay</em>, the in-process seam a test sets and the engine spawner forwards — over the
 * real environment. A root override binds to the home it was set beside. A home named by the
 * overlay therefore takes its store, cache and state from the overlay alone: an environment
 * {@code JK_STORE_DIR} describes the shell's home, and letting it reach into an overlay home would
 * point a test's {@code jk self nuke -S} at the developer's store. A home named by the
 * environment keeps the environment's overrides, so {@code JK_HOME=/scratch JK_STORE_DIR=~/.jk/store}
 * still shares one store.
 *
 * <p>The home and {@code state} are owner-only ({@link #secureRoots()}): the engine socket under
 * {@code state/engine} is trusted on directory permissions alone, so any process running as the
 * user can drive the engine and nobody else can reach it. {@code store} and {@code cache} hold
 * nothing secret and are left to the umask.
 *
 * <p>The roots are also the <strong>deletion units</strong>. {@code jk self nuke -S} cannot
 * remove a credential because {@code creds} is a sibling of {@code store} rather than a child, and
 * {@code jk clean} cannot remove build history because {@code builds} lives under {@code state}.
 * Where a directory sits is the guard; nothing has to remember to exclude it.
 */
public final class JkDirs {

    /** Invalid ambient root override supplied before command dispatch. */
    public static final class InvalidOverrideException extends IllegalArgumentException {
        public InvalidOverrideException(String message) {
            super(message);
        }
    }

    /** The home directory name under {@code $HOME}. */
    public static final String HOME_DIR = ".jk";

    /** Downloaded library registry basename under {@link #storeDir()}. */
    public static final String LIBRARY_REGISTRY_FILE = "libs.global.toml";

    /** Cloned Giter8 catalog directory under {@link #storeDir()}. */
    public static final String TEMPLATES_DIR = "templates";

    /** Provisioned build-tool distribution directory under {@link #storeDir()}. */
    public static final String TOOLS_DIR = "tools";

    /** The {@code jk.env.<NAME>} property that overrides one variable. */
    private static final String OVERLAY = "jk.env.";

    private static final Function<String, @Nullable String> NO_OVERLAY = name -> null;

    private final Function<String, @Nullable String> overlay;
    private final Function<String, @Nullable String> env;
    private final String userHome;
    private final String osName;

    private JkDirs(
            Function<String, @Nullable String> overlay,
            Function<String, @Nullable String> env,
            String userHome,
            String osName) {
        this.overlay = Objects.requireNonNull(overlay, "overlay");
        this.env = Objects.requireNonNull(env, "env");
        this.userHome = Objects.requireNonNull(userHome, "userHome");
        this.osName = osName != null ? osName : "";
    }

    /**
     * Live resolver bound to {@link System#getenv} and system properties. A {@code jk.env.<NAME>}
     * system property wins over the real environment variable — the in-process test seam for
     * per-test layout isolation (env vars are fixed at JVM start; properties are not). The engine
     * spawner forwards {@code jk.env.*} properties to child engines so a spawned engine sees the
     * same layout as the client that asked for it.
     */
    public static JkDirs current() {
        return new JkDirs(JkDirs::overlay, ProcessEnv::get, userHome(), Os.name());
    }

    /** {@code user.home} as this JVM started with it, before any code could change it. */
    private static final @Nullable String STARTUP_USER_HOME = System.getProperty("user.home");

    /**
     * The user home {@code ~/.jk} hangs off: {@code $HOME}, as the documentation and every shell
     * say, {@code %USERPROFILE%} on Windows. A JVM does not take {@code user.home} from them but
     * from the password database (the account's profile on Windows), so {@code HOME=/x jk …} once
     * resolved the client to one home and the engine and workers it spawned to the real one;
     * reading the variable itself makes the client, the engine and every worker, native or JVM,
     * agree with each other and with the shell. A {@code user.home} this process set on purpose
     * after it started wins, as does a {@code jk.env.HOME} override. With none of them it throws:
     * {@code user.home} as the JVM found it is the account's real home, which nobody named.
     */
    public static String userHome() {
        return userHome(
                JkDirs::overlay, ProcessEnv::get, System.getProperty("user.home"), STARTUP_USER_HOME, Os.name());
    }

    /** {@link #userHome()} over the given sources: testable without touching the process. */
    static String userHome(
            Function<String, @Nullable String> overlay,
            Function<String, @Nullable String> env,
            @Nullable String property,
            @Nullable String startupProperty,
            String osName) {
        String fromOverlay = nonBlank(overlay.apply("HOME"));
        if (fromOverlay != null) return fromOverlay;
        if (property != null && !property.equals(startupProperty)) return property;
        boolean windows = Os.isWindows(osName);
        String name = windows ? "USERPROFILE" : "HOME";
        String fromEnv = nonBlank(env.apply(name));
        // Absolute as osName reads a path, not as this JVM's file system does.
        if (fromEnv != null && (windows || fromEnv.startsWith("/"))) return fromEnv;
        throw new IllegalStateException("no home directory: " + name + " is not set to an absolute path");
    }

    private static @Nullable String overlay(String name) {
        return System.getProperty(OVERLAY + name);
    }

    /**
     * One environment variable, with that override applied. Anything resolving ambient jk settings
     * — not just the layout — should read through here, so a test can vary one setting for one
     * test without the JVM-wide value every other test depends on.
     */
    public static @Nullable String env(String name) {
        String prop = overlay(name);
        return prop != null ? prop : ProcessEnv.get(name);
    }

    /** Test seam: fully synthetic environment (host OS name), with no overlay over it. */
    public static JkDirs of(Function<String, @Nullable String> env, String userHome) {
        return new JkDirs(NO_OVERLAY, env, userHome, Os.name());
    }

    /**
     * Test seam: synthetic environment + OS name. The layout is identical on every OS; the name
     * only reaches {@link #jdksDir()}.
     */
    public static JkDirs of(Function<String, @Nullable String> env, String userHome, String osName) {
        return new JkDirs(NO_OVERLAY, env, userHome, osName);
    }

    /**
     * Test seam: both layers synthetic — {@code overlay} stands for the {@code jk.env.*} properties,
     * {@code env} for the environment beneath them.
     */
    public static JkDirs of(
            Function<String, @Nullable String> overlay, Function<String, @Nullable String> env, String userHome) {
        return new JkDirs(overlay, env, userHome, Os.name());
    }

    public static Path home() {
        return current().homeDir();
    }

    public static Path userConfigFile() {
        return current().userConfigFilePath();
    }

    public static Path cache() {
        return current().cacheDir();
    }

    /** The fetched-artifact store; see {@link #storeDir()}. */
    public static Path store() {
        return current().storeDir();
    }

    /** Downloaded library registry: {@link #libraryRegistryFile()}. */
    public static Path libraryRegistry() {
        return current().libraryRegistryFile();
    }

    /** Cloned Giter8 catalogs: {@link #templatesDir()}. */
    public static Path templates() {
        return current().templatesDir();
    }

    /** Provisioned build-tool distributions: {@link #toolsDir()}. */
    public static Path tools() {
        return current().toolsDir();
    }

    public static Path state() {
        return current().stateDir();
    }

    /** The record of what JumpKick changed outside projects: {@link #changesDir()}. */
    public static Path changes() {
        return current().changesDir();
    }

    public static Path tmp() {
        return current().tmpDir();
    }

    public static Path jdks() {
        return current().jdksDir();
    }

    /**
     * The one root: {@code $JK_HOME} when set, else {@code $HOME/.jk}. Every other directory here
     * hangs off it, so relocating this relocates the product.
     */
    public Path homeDir() {
        String override = nonBlank(overlay.apply("JK_HOME"));
        if (override == null) override = nonBlank(env.apply("JK_HOME"));
        if (override != null) return absoluteOverride("JK_HOME", override);
        return Path.of(userHome).resolve(HOME_DIR);
    }

    /** True when the home comes from the overlay, so the environment's root overrides describe another home. */
    private boolean overlayHome() {
        return nonBlank(overlay.apply("JK_HOME")) != null;
    }

    /** User config file: {@code <home>/config.toml}. */
    public Path userConfigFilePath() {
        return homeDir().resolve(ManifestNames.CONFIG);
    }

    /**
     * The change journal: one line per change JumpKick made to state outside a project ({@code
     * config.toml}, credentials, installs, cleans and nukes, machine setup). A root of its own for
     * the reason {@link #credsDir()} is: no nuke target deletes it, so the entry {@code jk self nuke}
     * writes before it deletes is still there afterwards.
     */
    public Path changesDir() {
        return homeDir().resolve("changes");
    }

    /** Rebuildable action-cache tier. Override with {@code JK_CACHE_DIR}. */
    public Path cacheDir() {
        return root("JK_CACHE_DIR", "cache");
    }

    /**
     * Downloaded artifacts: Maven-layout jars under {@code repos/} with {@code .jk} memos, plugin
     * short classpaths under {@code lib/&lt;id&gt;/}, {@code maven-metadata.xml} copies, git clones,
     * the JDK catalog ({@code jdks.json}), the library registry ({@link #libraryRegistryFile()}),
     * shell completions, and cloned Giter8 catalogs ({@link #templatesDir()}). Override with
     * {@code JK_STORE_DIR}.
     *
     * <h4>Why this is not under {@code cache/}</h4>
     *
     * Both are caches in the sense that both can be re-created, but they differ in what re-creating
     * them costs and who it affects. Rebuilding action cache costs local CPU. Rebuilding store means
     * re-downloading from Maven Central — and Sonatype enforces a sticky per-IP quota.
     *
     * <p>{@code JK_CACHE_DIR} isolates the action cache for tests without forcing a cold CAS.
     */
    public Path storeDir() {
        return root("JK_STORE_DIR", "store");
    }

    /**
     * Downloaded short-name library registry. Always {@code <store>}/{@value
     * #LIBRARY_REGISTRY_FILE} — the only on-disk copy.
     */
    public Path libraryRegistryFile() {
        return storeDir().resolve(LIBRARY_REGISTRY_FILE);
    }

    /**
     * Cloned Giter8 template catalogs (official + {@code [templates.sources]}). Always {@code
     * <store>}/{@value #TEMPLATES_DIR} — the only on-disk copy. One subdirectory per source cache
     * key; user drop-ins may use the {@code <lang>/<framework>/*.g8} layout at this root.
     */
    public Path templatesDir() {
        return storeDir().resolve(TEMPLATES_DIR);
    }

    /**
     * Provisioned build-tool distributions — Kotlin, Maven, Gradle, and the jars the Groovy
     * build-logic host forks against. Always {@code <store>}/{@value #TOOLS_DIR}.
     *
     * <p>The <strong>store</strong>, not the cache, and the difference is not cosmetic. The cache
     * holds rebuildable bytes and {@code CacheRetention} enforces that by deleting every top-level
     * entry {@code CacheTree} does not name — a total table this directory was never in. An
     * 83 MB Kotlin distribution therefore became residue an hour after it landed, and could be
     * deleted while a build was using it. A fetched distribution is an artifact, and artifacts live
     * beside {@code repos}, {@code templates} and the managed JDKs.
     */
    public Path toolsDir() {
        return storeDir().resolve(TOOLS_DIR);
    }

    /** Engine sockets, build history, JDK inventory, scratch. Override with
     * {@code JK_STATE_DIR}. */
    public Path stateDir() {
        return root("JK_STATE_DIR", "state");
    }

    /**
     * Scratch space for transient, regenerable artifacts (e.g. {@code jk import} reports). Always
     * {@code <state>/tmp}.
     */
    public Path tmpDir() {
        return stateDir().resolve("tmp");
    }

    /**
     * Where {@code jk jdk install} extracts JDK tarballs. Default is the <strong>IntelliJ shared
     * root</strong> (Linux/Windows {@code ~/.jdks}, macOS {@code ~/Library/Java/JavaVirtualMachines}),
     * not under the jk home — so IDE and JumpKick share managed runtimes. This is the only path here
     * that differs by platform, and the only one {@code JK_HOME} does not move; hermetic tests must
     * set {@code JK_JDKS_DIR}.
     */
    public Path jdksDir() {
        String override = nonBlank(overlay.apply("JK_JDKS_DIR"));
        if (override == null) override = nonBlank(env.apply("JK_JDKS_DIR"));
        if (override != null) return absoluteOverride("JK_JDKS_DIR", override);
        Path home = Path.of(userHome);
        if (Os.isDarwin(osName)) {
            return home.resolve("Library").resolve("Java").resolve("JavaVirtualMachines");
        }
        return home.resolve(".jdks");
    }

    /**
     * A root with its own override: the {@code JK_*_DIR} when set, else {@code <home>/<name>}. The
     * override is read from the layer the home came from — the overlay's alone under an overlay
     * home, else the overlay's over the environment's.
     */
    private Path root(String jkEnv, String name) {
        String override = nonBlank(overlay.apply(jkEnv));
        if (override == null && !overlayHome()) override = nonBlank(env.apply(jkEnv));
        if (override != null) return absoluteOverride(jkEnv, override);
        return homeDir().resolve(name);
    }

    private static Path absoluteOverride(String name, String value) {
        Path path = Path.of(value);
        if (!path.isAbsolute()) {
            throw new InvalidOverrideException(name + " must be an absolute path: " + value);
        }
        return path.normalize();
    }

    private static @Nullable String nonBlank(@Nullable String value) {
        return (value == null || value.isBlank()) ? null : value;
    }
}
