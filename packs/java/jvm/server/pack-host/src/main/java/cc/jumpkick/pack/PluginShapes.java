// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.credential.RepoCredential;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.ActivePlugins;
import cc.jumpkick.runtime.LockClosures;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.function.BiFunction;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * What a carried plugin's manifest asks of the pack beyond its steps ({@link Plugins}): the
 * closures it resolves for the lock ({@code [[contribute.lock-closure]]}, pinned by {@link
 * Resolutions}), a native image it computes itself ({@code [packaging] native-image-sources},
 * which {@link Shipping} refuses), and the runnable tree its packager lays beside the jar ({@code
 * app-dir}, {@code app-jar}, which {@link Images} ships). Quarkus asks all three.
 */
final class PluginShapes {

    private PluginShapes() {}

    /**
     * Whether a plugin this bridge carries, active on {@code b} at {@code dir}, resolves closures
     * for the lock ({@code [[contribute.lock-closure]]}: Quarkus's extensions' deployment closure).
     */
    static boolean anyLockClosure(JkBuild b, Path dir) {
        if (!Plugins.anyActive(b, dir)) return false;
        for (var closure : PluginContributions.lockClosures(b, dir)) {
            if (Plugins.carries(closure.manifest().id())) return true;
        }
        return false;
    }

    /**
     * Ask a carried plugin for a closure it resolves for the lock ({@link LockClosures.Asker}): its
     * worker forked on the spec, its {@code pin} replies returned.
     */
    static List<String> askClosure(
            ActivePlugin active, Path spec, Consumer<String> onLabel, Consumer<String> onDiagnostic)
            throws IOException, InterruptedException {
        return askClosure(active, spec, onLabel, onDiagnostic, Map.of());
    }

    /**
     * {@link #askClosure} handing the plugin its routed repositories' logins, each looked up by
     * {@code login} as the closure's spec names it ({@link RepositoryLogins#ofSpec}).
     */
    static LockClosures.Asker asker(BiFunction<String, URI, RepoCredential> login) {
        return (active, spec, onLabel, onDiagnostic) ->
                askClosure(active, spec, onLabel, onDiagnostic, RepositoryLogins.ofSpec(spec, login));
    }

    /**
     * As above, the plugin handed {@code logins}, its routed repositories' logins by {@code id +
     * "\n" + url} ({@link RepositoryLogins#ofSpec}), in memory or on its standard input.
     */
    static List<String> askClosure(
            ActivePlugin active,
            Path spec,
            Consumer<String> onLabel,
            Consumer<String> onDiagnostic,
            Map<String, String[]> logins)
            throws IOException, InterruptedException {
        String id = active.manifest().id();
        // jk's own plugins only: a declared one never stands in for them (Members refused it already).
        if (!ThirdPartyPlugins.jksOwn(active)) throw new IOException("plugin " + id + " resolves no lock closure here");
        PluginFork.Result r = PluginFork.run(
                id,
                Plugins.prefixOf(active),
                spec,
                System.getProperty("java.home"),
                onLabel,
                onDiagnostic,
                () -> false,
                null,
                logins);
        if (r.error() != null || r.exit() != 0) {
            throw new IOException("plugin " + id + " lock closure: " + r.failure());
        }
        return r.replies();
    }

    /**
     * The table of the carried plugin whose packager computes its own native image ({@code
     * [packaging] native-image-sources}: Quarkus), active on {@code b} at {@code dir}; null when
     * none does and jk's own native image of the main class serves.
     */
    static @Nullable String ownNativeImage(JkBuild b, Path dir) {
        Plugins.bundled();
        var found = ActivePlugins.packager(b, dir);
        if (found.isEmpty() || !ThirdPartyPlugins.jksOwn(found.get())) return null;
        var shape = found.get().manifest().packaging();
        if (shape == null
                || shape.nativeImageSources() == null
                || shape.nativeImageSources().isBlank()) return null;
        return found.get().manifest().table();
    }

    /**
     * The step a native image of the member cannot start without ({@code [packaging]
     * native-image-step}: Spring's {@code spring-aot}), or null when its framework names none.
     */
    static @Nullable String nativeImageStep(JkBuild b, Path dir) {
        Plugins.bundled();
        return ActivePlugins.packager(b, dir)
                .map(a -> a.manifest().packaging())
                .map(PluginDescriptor.Packaging::nativeImageStep)
                .filter(step -> !step.isBlank())
                .orElse(null);
    }

    /**
     * A carried packager's runnable tree beside the jar ({@code [packaging] app-dir} and {@code
     * app-jar}: Quarkus's {@code quarkus-app/quarkus-run.jar}): the jar action's output that holds
     * it, the jar inside it, and that jar's main class (Quarkus's entry point).
     */
    record AppTree(String output, String jar, String main) {}

    /** The runnable tree the member's carried packager lays out, or null when it lays out none. */
    static @Nullable AppTree appTree(JkBuild b, Path dir) {
        Plugins.bundled();
        var found = ActivePlugins.packager(b, dir);
        if (found.isEmpty() || !ThirdPartyPlugins.jksOwn(found.get())) return null;
        var shape = found.get().manifest().packaging();
        if (shape == null || shape.appJar() == null || shape.appJar().isBlank()) return null;
        if (!Plugins.besideJar(found.get()).contains(shape.appDir())) return null;
        return new AppTree(Plugins.outputName(shape.appDir()), shape.appJar(), QUARKUS_ENTRY);
    }

    /** Whether the member's carried packager makes a program whose main class it finds itself (Spring Boot). */
    static boolean scansMain(JkBuild b, Path dir) {
        Plugins.bundled();
        var found = ActivePlugins.packager(b, dir);
        if (found.isEmpty() || !ThirdPartyPlugins.jksOwn(found.get())) return false;
        var shape = found.get().manifest().packaging();
        return shape != null && shape.mainScan();
    }

    /**
     * Whether the member's carried packager writes a jar that is a program and not a class path
     * entry ({@code [packaging] layered-image}: Spring Boot nests the classes under {@code
     * BOOT-INF/}), so what starts its main class from a class path takes the compiled classes in its place.
     */
    static boolean nestsClasses(JkBuild b, Path dir) {
        Plugins.bundled();
        return ActivePlugins.packager(b, dir)
                .map(a -> a.manifest().packaging())
                .filter(PluginDescriptor.Packaging::layeredImage)
                .isPresent();
    }

    /** The Main-Class of Quarkus's run jar. */
    static final String QUARKUS_ENTRY = "io.quarkus.bootstrap.runner.QuarkusEntryPoint";

    /** The extension of the artifact a packager of this shape writes ({@code [packaging] artifact-extension}: IntelliJ's zip), jar by default. */
    static String extension(PluginDescriptor.@Nullable Packaging shape) {
        String ext = shape == null ? null : shape.artifactExtension();
        return ext == null || ext.isBlank() ? "jar" : ext;
    }

    /**
     * What the plugin's own tooling passes a run of the program ({@code [packaging]
     * run-system-properties}: Grails's {@code grails.project.target.dir}), as {@code -D} flags in name order.
     */
    static List<String> runArgs(PluginDescriptor.@Nullable Packaging shape) {
        if (shape == null || shape.runSystemProperties() == null) return List.of();
        List<String> out = new ArrayList<>();
        new TreeMap<>(shape.runSystemProperties()).forEach((k, v) -> out.add("-D" + k + "=" + v));
        return List.copyOf(out);
    }
}
