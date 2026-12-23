// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.repo.ArtifactMemo;
import cc.jumpkick.repo.PomRuntimeClasspath;
import cc.jumpkick.repo.RepoArtifactResolver;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * Classpath used to fork a thin plugin worker: the worker jar plus the Maven runtime closure from
 * its POM ({@code repos/jk-local} / {@code jumpkick} / {@code central} / {@code google}). A worker
 * built in jk's own workspace also gets plugin-sdk and host from {@code shared/plugin-sdk/target/}
 * and {@code shared/host/target/} (the codec a shipped worker jar vendors).
 *
 * <p>{@code repos/jk-local} jars reach a fork as artifact-CAS blobs, never as shelf paths: a
 * {@code cache-install} from another checkout replaces the shelf path in place, and on Windows
 * that rename is refused while a worker still has the shelf file mapped.
 */
public final class WorkerLaunchClasspath {

    private WorkerLaunchClasspath() {}

    public static List<Path> paths(Path workerJar) {
        // A CAS blob can only reach a fork as a path-pinned plugin jar — coordinate pins and
        // first-party workers resolve to Maven-layout paths. A path pin carries no POM, so the
        // sha-verified jar is its whole classpath here; the SDK floor it compiled against joins at
        // the launch from the consumer's lock (PluginSdkFloor).
        if (Cas.isBlobPath(workerJar)) return List.of(workerJar);
        Path worker = workerJar.toAbsolutePath().normalize();
        List<Path> resolved = pinJkLocal(PomRuntimeClasspath.resolve(worker));
        List<Path> codec = workspaceCodec(worker);
        if (codec.isEmpty()) return resolved;
        // Codec dirs FIRST so a just-compiled target/classes wins over the copy the worker jar vendors
        // — first-match-wins otherwise let a stale vendored codec shadow the fresh SDK, the exact
        // codec skew this path exists to avoid.
        LinkedHashSet<Path> out = new LinkedHashSet<>();
        out.addAll(codec);
        out.addAll(resolved);
        return List.copyOf(out);
    }

    public static String resolve(Path workerJar) {
        return Classpaths.join(paths(workerJar));
    }

    /**
     * Copy each {@code repos/jk-local} jar into the artifact CAS (idempotent by sha). POM resolution
     * still reads the shelf; only the paths handed to the forked JVM change.
     */
    static List<Path> pinJkLocal(List<Path> resolved) {
        Cas cas = JkStores.storeCas();
        List<Path> out = new ArrayList<>(resolved.size());
        for (Path p : resolved) {
            out.add(isJkLocalJar(p) ? blobOf(cas, p) : p);
        }
        return List.copyOf(out);
    }

    /** The live store's {@code repos/jk-local}, absolute and normalized. */
    private static Path shelfRoot() {
        return JkStores.store()
                .resolve("repos")
                .resolve(RepoArtifactResolver.JK_LOCAL)
                .toAbsolutePath()
                .normalize();
    }

    /**
     * True when {@code path} sits under the live artifact store's {@code repos/jk-local} — the
     * shelf {@code cache-install} overwrites. Test fixtures and alternate store roots are left
     * alone.
     */
    static boolean isJkLocalJar(Path path) {
        if (path == null) return false;
        return path.toAbsolutePath().normalize().startsWith(shelfRoot());
    }

    /**
     * The blob of the bytes {@code jar} holds now. Launch with the shelf path when they cannot be
     * read or stored: a full disk must not refuse every worker.
     */
    private static Path blobOf(Cas cas, Path jar) {
        try {
            Optional<Path> held = cas.reuse(shaOf(jar));
            // Another process may replace the shelf jar since it was hashed: the copy is stored
            // under the hash of what it took.
            return held.isPresent() ? held.get() : cas.putFile(jar).path();
        } catch (IOException unreadable) {
            return jar;
        }
    }

    /**
     * The shelf memo's sha when the memo still describes this file — its recorded size and mtime
     * are the jar's, the pair the memo is keyed on — otherwise the bytes are hashed. A memo that
     * outlived a same-length replacement must not pin the previous jar's blob under a worker.
     */
    static String shaOf(Path jar) throws IOException {
        long size = Files.size(jar);
        long mtime = Files.getLastModifiedTime(jar).toMillis();
        Path memo = jar.resolveSibling(ArtifactMemo.jkFileName(jar.getFileName().toString()));
        var pinned = ArtifactMemo.read(memo)
                .filter(m -> m.size() == size && m.mtimeMillis() == mtime)
                .map(ArtifactMemo::sha256);
        if (pinned.isPresent()) return pinned.get();
        return Hashing.sha256Hex(jar);
    }

    /**
     * plugin-sdk + host next to a workspace-built worker. Prefer the module's {@code classes/} when
     * present so a just-compiled SDK is used even if the sibling jar is stale.
     */
    static List<Path> workspaceCodec(Path workerJar) {
        Path root = codecWorkspace(workerJar);
        if (root == null) return List.of();
        List<Path> out = new ArrayList<>();
        addCodecModule(
                out, BuildLayout.moduleTargetDir(root.resolve("shared").resolve("plugin-sdk")), "jk-plugin-sdk-");
        addCodecModule(out, BuildLayout.moduleTargetDir(root.resolve("shared").resolve("host")), "jk-host-");
        return List.copyOf(out);
    }

    /** The workspace that built {@code workerJar} and holds {@code shared/plugin-sdk}, or {@code null}. */
    static @Nullable Path codecWorkspace(Path workerJar) {
        // The jar has to be something jk built, not merely something sitting under a build tree:
        // a CAS blob or a @TempDir jar inside the workspace must not pick up its codec modules.
        if (!BuildLayout.isBuildOutput(workerJar)) return null;
        Path cur = workerJar.toAbsolutePath().normalize().getParent();
        while (cur != null) {
            if (Files.isDirectory(cur.resolve("shared").resolve("plugin-sdk"))) return cur;
            cur = cur.getParent();
        }
        return null;
    }

    private static void addCodecModule(List<Path> out, Path moduleTarget, String jarPrefix) {
        Path classes = moduleTarget.resolve("classes");
        if (Files.isDirectory(classes)) {
            out.add(classes);
            return;
        }
        try {
            PathUtil.forEachChild(moduleTarget, (jar, attrs) -> {
                String n = jar.getFileName().toString();
                if (n.startsWith(jarPrefix) && n.endsWith(".jar"))
                    out.add(jar.toAbsolutePath().normalize());
                return true;
            });
        } catch (IOException ignored) {
            // Launch still fails clearly if PluginMain is missing.
        }
    }
}
