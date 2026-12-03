// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.DeterministicZip;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.RepoArtifactStore;
import cc.jumpkick.repo.RepoGroup;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.net.URISyntaxException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.jspecify.annotations.Nullable;

/**
 * The rule packs a guard root's {@code jk-guards.toml} extends ({@code [guards] extends}), pinned in
 * jkd's lock: the Java pack's section holds one {@code guards} row per pack and root ({@code
 * [[pack.java.guards]]}: {@code root}, {@code pack}, {@code version}, {@code sha256}, {@code source}),
 * which the guard is handed as jk's {@code [[plugin]]} rows ({@link Quality#guard}).
 *
 * <p>The starter packs ({@code cc.jumpkick.guards:<name>}, the ones {@code jk new}'s templates extend)
 * ship inside the pack ({@code guards/<name>/} beside {@code lib/}) at the pack's own version: each
 * is made a jar here, byte for byte the same from the same files (entries sorted, stored, one
 * timestamp), so its digest is a function of its rules alone. Any other pack, or a starter pack at
 * another version, is fetched as jk's lock fetches one: a first-party shelf, else the project's
 * repositories. The jar the guard's loader reads is staged in the store's content-addressed tree,
 * where {@link GuardPacks#locateJar} finds it by the pin's digest.
 */
final class GuardPins {

    /** Where the starter packs lie: {@code $JK_PACK_JAVA_GUARDS}, else {@code guards/} beside the pack's lib. */
    static final String ENV = "JK_PACK_JAVA_GUARDS";

    /** The lock {@code source} of a starter pack shipped in this pack. */
    static final String SHIPPED_SOURCE = "pack:java";

    private GuardPins() {}

    /** One pin: the pack {@code group:artifact} at {@code version} for the guard root {@code root}. */
    record Pin(String root, String pack, String version, String sha256, String source) {
        Map<String, Object> row() {
            return J.obj("root", root, "pack", pack, "version", version, "sha256", sha256, "source", source);
        }

        static @Nullable Pin of(Map<String, Object> row) {
            String root = J.str(row, "root");
            String pack = J.str(row, "pack");
            String version = J.str(row, "version");
            String sha = J.str(row, "sha256");
            String source = J.str(row, "source", "");
            if (root == null || pack == null || version == null || sha == null) return null;
            return new Pin(root, pack, version, sha, source);
        }

        Lockfile.PluginEntry plugin() {
            return Lockfile.PluginEntry.fetched(pack, version, "sha256:" + sha256, source);
        }
    }

    /** jkd's workspace root: the member's directory less one level per segment of its id. */
    static Path workspaceRoot(Members.Member m) {
        Path root = m.dir().toAbsolutePath().normalize();
        if (m.id().isEmpty() || m.id().equals(".")) return root;
        for (String seg : m.id().split("/")) {
            if (!seg.isEmpty() && root.getParent() != null) root = root.getParent();
        }
        return root;
    }

    /** The root whose rules file guards {@code m}, as {@link Quality#guard} groups members: a jk workspace's, else jkd's. */
    static Path guardRoot(Members.Member m) {
        Path java = m.javaWorkspace() ? m.javaRoot() : null;
        return java != null ? java.toAbsolutePath().normalize() : workspaceRoot(m);
    }

    /**
     * True when {@code m}'s rows come from its jk workspace's own jk-format lock (jk's tree), which
     * holds that workspace's pins and is read as it is; a lone project with the Java jk's lock still
     * on disk is not one (its next lock is jkd's, written over that file).
     */
    static boolean ownLock(Members.Member m) {
        Path java = m.javaRoot();
        return java != null && JavaWorkspace.lockFile(java) != null;
    }

    /** A starter pack made a jar. */
    record Shipped(String artifact, byte[] jar, String sha256) {}

    private static volatile @Nullable Map<String, Shipped> shipped;

    /** Where the starter packs lie, or {@code null} when this host was started from no pack. */
    static @Nullable Path root() {
        String env = ProcessEnv.get(ENV);
        if (env != null && !env.isBlank()) return Path.of(env);
        try {
            var src = GuardPins.class.getProtectionDomain().getCodeSource();
            if (src == null) return null;
            Path lib = Path.of(src.getLocation().toURI()).getParent();
            Path pack = lib == null ? null : lib.getParent();
            return pack == null ? null : pack.resolve("guards");
        } catch (URISyntaxException | RuntimeException e) {
            return null;
        }
    }

    /** The starter packs this pack ships, by artifact (made once per process). */
    static Map<String, Shipped> shipped() throws IOException {
        Map<String, Shipped> s = shipped;
        if (s != null) return s;
        Path dir = root();
        Map<String, Shipped> made = dir == null ? Map.of() : shippedIn(dir);
        shipped = made;
        return made;
    }

    /** The packs under {@code dir}, each a directory holding a rules file, by artifact. */
    static Map<String, Shipped> shippedIn(Path dir) throws IOException {
        Map<String, Shipped> out = new TreeMap<>();
        for (Path p : PathUtil.childDirectories(dir)) {
            if (!Files.isRegularFile(p.resolve(GuardPacks.FRAGMENT))) continue;
            String artifact = String.valueOf(p.getFileName());
            byte[] jar = jar(p);
            out.put(artifact, new Shipped(artifact, jar, Hashing.sha256Hex(jar)));
        }
        return Map.copyOf(out);
    }

    /** {@code dir}'s files as a jar: entries by relative path, stored, at jk's one archive instant. */
    static byte[] jar(Path dir) throws IOException {
        Map<String, Path> files = new TreeMap<>();
        PathUtil.forEachRegularFile(
                dir, (f, attrs) -> files.put(dir.relativize(f).toString().replace('\\', '/'), f));
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ZipOutputStream zip = new ZipOutputStream(DeterministicZip.archiveStream(bytes))) {
            for (Map.Entry<String, Path> f : files.entrySet()) {
                DeterministicZip.PINNED.writeEntry(zip, f.getKey(), Files.readAllBytes(f.getValue()), ZipEntry.STORED);
            }
        }
        return bytes.toByteArray();
    }

    /**
     * Earlier releases whose starter packs are this pack's byte for byte (their rules unchanged
     * since, so the same jar and the same digest): a project that release's {@code jk new} or {@code
     * jk migrate} pinned keeps its pins, with nothing to edit, after {@code jk self update}. Those
     * packs were never published anywhere but in their pack. When a starter pack's rules change,
     * the release that changes them drops this list (and publishes the older packs, or says what to
     * edit): {@code packs/java/version_test.go} holds the rules to the digest these versions shipped.
     */
    static final Set<String> SAME_STARTER_PACKS_AS = Set.of("0.70.0", "0.70.1");

    /** The shipped jar for {@code c}, when {@code c} is a starter pack at this pack's version (or one {@link #SAME_STARTER_PACKS_AS}). */
    static @Nullable Shipped shippedFor(GuardPacks.Coordinate c) throws IOException {
        if (!c.isFirstParty()) return null;
        if (!c.version().equals(PackHostMain.VERSION) && !SAME_STARTER_PACKS_AS.contains(c.version())) return null;
        return shipped().get(c.artifact());
    }

    /**
     * Put every starter pack's jar in {@code store}'s content-addressed tree ({@code
     * sha256/ab/cd/<rest>}) where it is not yet, so the guard's loader finds a pinned one by digest.
     */
    static void stage(Path store) throws IOException {
        stage(store, shipped().values());
    }

    static void stage(Path store, Collection<Shipped> packs) throws IOException {
        for (Shipped s : packs) {
            String hex = s.sha256();
            Path cas = store.resolve("sha256")
                    .resolve(hex.substring(0, 2))
                    .resolve(hex.substring(2, 4))
                    .resolve(hex.substring(4));
            if (Files.isRegularFile(cas)) continue;
            Files.createDirectories(cas.getParent());
            AtomicWrites.replace(cas, s.jar());
        }
    }

    /** The repositories a pack that is not shipped is fetched through, built on first use. */
    @FunctionalInterface
    interface Repos {
        RepoGroup get() throws IOException;
    }

    /**
     * The pins for every pack {@code root}'s rules file extends, as {@code rel} (the root relative to
     * jkd's workspace root) names the root; a pack that cannot be pinned is an error in {@code
     * problems}, and has no row, so the guard refuses it by name.
     */
    static List<Pin> pin(Path root, String rel, Repos repos, Path store, List<String> problems) throws IOException {
        List<Pin> out = new ArrayList<>();
        if (!Files.isRegularFile(GuardsPresence.rulesFile(root))) return out;
        for (String declared : GuardPacks.declared(root)) {
            GuardPacks.Coordinate c = GuardPacks.Coordinate.parse(declared);
            if (c == null) {
                problems.add("[guards] extends: `" + declared + "` must be an exact group:artifact:version");
                continue;
            }
            Shipped s = shippedFor(c);
            if (s != null) {
                out.add(new Pin(rel, c.ga(), c.version(), s.sha256(), SHIPPED_SOURCE));
                continue;
            }
            try {
                Pin fetched = fetched(c, rel, repos, store);
                if (fetched != null) out.add(fetched);
                else problems.add(GuardPacks.unresolvable(c, PackHostMain.VERSION));
            } catch (IOException e) {
                problems.add("rule pack " + c.gav() + ": " + e.getMessage());
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                problems.add("rule pack " + c.gav() + ": interrupted");
            }
        }
        return out;
    }

    /** A pack from a first-party shelf, else from the repositories, as jk's lock fetches one. */
    private static @Nullable Pin fetched(GuardPacks.Coordinate c, String rel, Repos repos, Path store)
            throws IOException, InterruptedException {
        String jar = c.group().replace('.', '/') + "/" + c.artifact() + "/" + c.version() + "/" + c.artifact() + "-"
                + c.version() + ".jar";
        if (c.isFirstParty()) {
            for (RepoArtifactStore shelf : RepoArtifactStore.firstParty(store)) {
                Optional<Path> hit = shelf.locate(jar);
                String source = shelf.lockSource();
                if (hit.isPresent() && source != null) {
                    return new Pin(rel, c.ga(), c.version(), Hashing.sha256Hex(hit.get()), source);
                }
            }
        }
        Optional<RepoGroup.RepoFetched> hit =
                repos.get().tryFetchArtifact(Coordinate.of(c.group(), c.artifact(), c.version()));
        if (hit.isEmpty()) return null;
        RepoGroup.RepoFetched f = hit.get();
        return new Pin(
                rel,
                c.ga(),
                c.version(),
                f.fetched().sha256(),
                f.repo().name() + "+" + f.repo().baseUrl());
    }
}
