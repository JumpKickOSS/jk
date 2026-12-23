// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.engine.plugin.PluginJar;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkVersion;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.model.Scope;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * The SDK floor a pinned third-party plugin forks with: {@code jk-plugin-sdk} and {@code jk-host}
 * at the plugin's SDK version, riding in the consumer's lock as ordinary {@link Scope#PLUGIN} rows
 * resolved from the consumer's declared repositories. The fork classpath is the plugin's jar plus
 * these rows; nothing of the module's own compiles or runs with them.
 *
 * <p>The version is the one the plugin's manifest names ({@code [plugin] sdk}); a manifest
 * without it is pinned at the running jk's version, and the lock says so in its notes.
 */
public final class PluginSdkFloor {

    private PluginSdkFloor() {}

    /** The SDK floor's artifacts, in classpath order. */
    public static final List<String> ARTIFACTS = List.of("jk-plugin-sdk", "jk-host");

    /** True for a {@code [java.plugins]} declaration that forks third-party code: any pin that is not first-party. */
    public static boolean needsFloor(PluginDeclaration decl) {
        return !PluginJar.GROUP.equals(decl.group());
    }

    /**
     * The jars a plugin pinned by coordinate at {@code root} runs on besides its own, from its POMs
     * (resolved as a tool's runtime closure), in classpath order. Its SDK is among them when its POM
     * names it at run time.
     */
    public static List<Coordinate> closure(RepoGroup repos, Coordinate root) throws IOException, InterruptedException {
        List<Coordinate> out = new ArrayList<>();
        for (Coordinate jar : ToolClosures.runtimeJars(root, repos)) {
            if (!jar.module().equals(root.module())) out.add(jar);
        }
        return List.copyOf(out);
    }

    /** The SDK floor's jars at {@code version}, in classpath order. */
    public static List<Coordinate> floor(String version) {
        List<Coordinate> out = new ArrayList<>();
        for (String artifact : ARTIFACTS) out.add(Coordinate.of(PluginJar.GROUP, artifact, version));
        return List.copyOf(out);
    }

    /** The SDK version a plugin's floor pins: the manifest's {@code sdk}, else the running jk's. */
    public static String version(@Nullable PluginDescriptor manifest) {
        return manifest == null || manifest.sdk() == null ? JkVersion.VERSION : manifest.sdk();
    }

    /**
     * The lock rows for {@code decl}'s SDK floor, fetched from {@code repos} at
     * {@link #version(PluginDescriptor) the manifest's SDK version}. Each row names the repository
     * it came from and is pinned by the plugin's coordinate. A floor no declared repository serves
     * yields no rows and a note: a plugin without a code layer never forks, and one that does is
     * refused at the fork with the remedy ({@link #missing}).
     */
    public static List<Lockfile.Artifact> rows(
            RepoGroup repos, PluginDeclaration decl, @Nullable PluginDescriptor manifest, Consumer<String> note)
            throws IOException, InterruptedException {
        String version = version(manifest);
        if (manifest == null || manifest.sdk() == null) {
            note.accept("note: " + decl.coordinate() + " declares no SDK version; using this JumpKick's, " + version);
        }
        List<Lockfile.Artifact> out = new ArrayList<>();
        for (String artifact : ARTIFACTS) {
            Coordinate coord = Coordinate.of(PluginJar.GROUP, artifact, version);
            RepoGroup.RepoFetched hit = repos.tryFetchArtifact(coord).orElse(null);
            if (hit == null) {
                note.accept("note: " + missing(decl.coordinate(), version));
                return List.of();
            }
            repos.tryFetchArtifact(new Coordinate(coord.group(), coord.artifact(), coord.version(), null, "pom"));
            out.add(new Lockfile.Artifact(
                    PluginJar.GROUP + ":" + artifact + ":jar:",
                    version,
                    hit.repo().name() + "+" + hit.repo().baseUrl(),
                    "sha256:" + hit.fetched().sha256(),
                    null,
                    List.of(Scope.PLUGIN),
                    List.of(),
                    "plugin:" + decl.coordinate(),
                    null));
        }
        return List.copyOf(out);
    }

    /** The one sentence for a plugin whose SDK floor no declared repository serves. */
    public static String missing(String coordinate, String version) {
        return coordinate + " needs " + PluginJar.GROUP + ":jk-plugin-sdk:" + version
                + ", which no repository serves; add one to [java.repositories] and run jk lock";
    }

    /** {@code rows} merged over {@code lock}'s artifacts: a row with the same name and version is replaced. */
    public static Lockfile withRows(Lockfile lock, List<Lockfile.Artifact> rows) {
        if (rows.isEmpty()) return lock;
        List<Lockfile.Artifact> merged = new ArrayList<>();
        for (Lockfile.Artifact existing : lock.artifacts()) {
            boolean replaced = rows.stream()
                    .anyMatch(
                            r -> r.name().equals(existing.name()) && r.version().equals(existing.version()));
            if (!replaced) merged.add(existing);
        }
        merged.addAll(rows);
        return lock.withArtifacts(merged);
    }

    /** The jars the lock's {@link Scope#PLUGIN} rows resolve to on this machine, in row order. */
    public static List<Path> classpath(Lockfile lock, Cas cas) {
        return new ClasspathResolver(cas).classpathFor(lock, Set.of(Scope.PLUGIN));
    }
}
