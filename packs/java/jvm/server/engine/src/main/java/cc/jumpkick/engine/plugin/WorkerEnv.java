// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.TestEnvValues;
import cc.jumpkick.model.EnvConfig;
import java.nio.file.Path;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import org.jspecify.annotations.Nullable;

/**
 * The environment a forked worker starts with — the one owner behind every compiler, test JVM and
 * plugin-step fork.
 *
 * <p>A worker does not inherit the engine's environment. The engine is a daemon started by some
 * shell, and whatever that shell exported — a repository token, a cloud key — would otherwise reach
 * every compiler worker and, through the test JVM, the project's own test code. Instead a worker
 * gets the {@link #allowed allow-list} of the engine's variables, then the module's {@code [env]}
 * table (the names it declares, from the caller's shell, and its literal {@code vars}), then
 * whatever the fork site adds (a sandboxed {@code JK_HOME}, a spec path). A module that needs more
 * says {@code [env] inherit = true}, which hands it the whole shell that ran {@code jk};
 * docs/user/build.md spells out the list.
 */
public final class WorkerEnv {

    /**
     * Names inherited from the engine's environment without a manifest asking: where the machine is
     * and how it talks — the shell's search path and home, the temp roots, locale and terminal,
     * and on Windows the system roots a process needs to run anything at all.
     *
     * <p>{@code JAVA_HOME} is deliberately NOT here. It named a JDK, and the engine's copy of it
     * belongs to whichever shell started the daemon — so a worker's {@code JAVA_HOME} could
     * disagree with the JVM it was actually running in, and did. A worker is given the home it is
     * launched under instead. Both
     * platforms' spellings, so the rule reads the same everywhere; {@link BuildEnv#MACHINE} is the
     * per-platform subset the client forwards on a request. {@code LC_*} is a prefix, matched in
     * {@link #allowed}. The proxy the machine talks through is part of how it talks:
     * {@link BuildEnv#SHELL} (proxy, display, container runtime) passes too, and
     * {@link #environment()} lays the request's values of those and of {@code PATH} over the
     * engine's ({@link BuildEnv#fromRequest}), so a worker goes through the proxy, draws on the
     * display, reaches the container runtime and finds the tools of the shell running {@code jk}.
     */
    static final Set<String> MACHINE = Set.of(
            "PATH",
            "HOME",
            "USERPROFILE",
            "TMPDIR",
            "TMP",
            "TEMP",
            "LANG",
            "LANGUAGE",
            "SystemRoot",
            "SystemDrive",
            "windir",
            "PATHEXT",
            "COMSPEC",
            "NUMBER_OF_PROCESSORS",
            "ProgramFiles",
            "ProgramFiles(x86)");

    /**
     * The {@code JK_*} variables a worker reads. Everything else in the {@code JK_} namespace stays
     * with the engine — including {@code JK_REPO_*_TOKEN}, which is a credential ({@link
     * BuildEnv#withheld}), and {@code JK_JDK}, which describes how the daemon was started rather
     * than this build.
     */
    static final Set<String> JK = Set.of(
            // product roots — nested engines and suites resolve their layout from these
            "JK_HOME",
            "JK_STATE_DIR",
            "JK_STORE_DIR",
            "JK_CACHE_DIR",
            "JK_JDKS_DIR",
            "JK_M2_LOCAL",
            // terminal and output switches
            "JK_COLOR",
            "JK_NO_ANSI",
            "JK_FORCE_ANSI",
            "JK_NO_OSC",
            "JK_NO_PROGRESS",
            "JK_PROGRESS_MODE",
            "JK_QUIET",
            "JK_VERBOSE",
            "JK_NERD_FONT",
            "JK_NONINTERACTIVE",
            // worker tuning
            "JK_COMPILE_PHASES",
            "JK_FILE_OPS",
            "JK_WORKER_AOT",
            "JK_ANDROID_FEED_URL");

    private final boolean inherit;
    private final Map<String, String> extras;

    private WorkerEnv(boolean inherit, Map<String, String> extras) {
        this.inherit = inherit;
        this.extras = extras;
    }

    /** A module's inheritance policy alone — {@code [env] inherit} — with nothing laid on top yet. */
    public static WorkerEnv policy(EnvConfig config) {
        return new WorkerEnv(config.inherit(), Map.of());
    }

    /**
     * The {@code [env]} table resolved for a launch: each declared name the caller has, then the
     * literal {@code vars} — the one expansion shared by every worker kind, so the test JVM's seed
     * and the compiler's cannot disagree about an unset {@code ${VAR}}.
     */
    public static Map<String, String> declared(EnvConfig config, Path moduleDir, @Nullable Path target) {
        if (config.decls().isEmpty()) return Map.of();
        Map<String, String> resolved =
                TestEnvValues.resolve("[env]", config.decls(), moduleDir, target, BuildEnv.forModule(moduleDir));
        return resolved;
    }

    /** This policy with {@code more} laid on top of what the fork already adds; later wins. */
    public WorkerEnv with(Map<String, String> more) {
        if (more.isEmpty()) return this;
        Map<String, String> merged = new LinkedHashMap<>(extras);
        merged.putAll(more);
        return new WorkerEnv(inherit, Collections.unmodifiableMap(merged));
    }

    /** True when the module opted into the engine's whole environment. */
    public boolean inherit() {
        return inherit;
    }

    /** What the fork adds beyond the inherited names, in layering order. */
    public Map<String, String> extras() {
        return extras;
    }

    /** The variable every worker's environment carries whatever the policy: the JDK it runs on. */
    private static final String JAVA_HOME = "JAVA_HOME";

    /** Whether every worker's environment carries {@code name}, whatever the policy and the module declare. */
    public static boolean alwaysComposed(String name) {
        return JAVA_HOME.equals(name);
    }

    /**
     * Whether a variable of the engine's may reach a worker that has not asked for it. Public for
     * the guard that checks every name a test reads reaches its test JVM.
     */
    public static boolean allowed(String name, boolean caseInsensitive) {
        String key = caseInsensitive ? name.toUpperCase(Locale.ROOT) : name;
        if (key.startsWith("LC_")) return true;
        if (JK.contains(key)) return true;
        if (caseInsensitive ? SHELL_UPPER.contains(key) : SHELL.contains(key)) return true;
        return caseInsensitive ? MACHINE_UPPER.contains(key) : MACHINE.contains(key);
    }

    private static final Set<String> MACHINE_UPPER =
            Set.copyOf(MACHINE.stream().map(n -> n.toUpperCase(Locale.ROOT)).collect(Collectors.toUnmodifiableSet()));

    /** The names that ride each request by exact spelling: the proxy, the display, the container runtime. */
    private static final Set<String> SHELL = Set.copyOf(BuildEnv.SHELL);

    private static final Set<String> SHELL_UPPER =
            Set.copyOf(SHELL.stream().map(n -> n.toUpperCase(Locale.ROOT)).collect(Collectors.toUnmodifiableSet()));

    @Override
    public String toString() {
        return (inherit ? "inherit" : "strict") + extras.keySet();
    }
}
