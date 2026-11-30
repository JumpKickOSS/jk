// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.host.Hashing;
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
import java.nio.file.StandardCopyOption;
import java.time.LocalDateTime;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Comparator;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.TreeMap;
import java.util.stream.Stream;
import java.util.zip.CRC32;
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

    /** Every zip entry's time, in no time zone: the jar is a function of its files. */
    private static final LocalDateTime ENTRY_TIME = LocalDateTime.of(1980, 2, 1, 0, 0);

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
        if (Files.isDirectory(dir)) {
            try (Stream<Path> packs = Files.list(dir)) {
                for (Path p : packs.sorted().toList()) {
                    if (!Files.isRegularFile(p.resolve(GuardPacks.FRAGMENT))) continue;
                    String artifact = String.valueOf(p.getFileName());
                    byte[] jar = jar(p);
                    out.put(artifact, new Shipped(artifact, jar, Hashing.sha256Hex(jar)));
                }
            }
        }
        return Map.copyOf(out);
    }

    /** {@code dir}'s files as a jar: entries by relative path, stored, every one at {@link #ENTRY_TIME}. */
    static byte[] jar(Path dir) throws IOException {
        List<Path> files;
        try (Stream<Path> walk = Files.walk(dir)) {
            files = walk.filter(Files::isRegularFile)
                    .sorted(Comparator.comparing(f -> dir.relativize(f).toString().replace('\\', '/')))
                    .toList();
        }
        ByteArrayOutputStream bytes = new ByteArrayOutputStream();
        try (ZipOutputStream zip = new ZipOutputStream(bytes)) {
            zip.setMethod(ZipOutputStream.STORED);
            for (Path f : files) {
                byte[] data = Files.readAllBytes(f);
                ZipEntry e = new ZipEntry(dir.relativize(f).toString().replace('\\', '/'));
                CRC32 crc = new CRC32();
                crc.update(data);
                e.setMethod(ZipEntry.STORED);
                e.setSize(data.length);
                e.setCompressedSize(data.length);
                e.setCrc(crc.getValue());
                e.setTimeLocal(ENTRY_TIME);
                zip.putNextEntry(e);
                zip.write(data);
                zip.closeEntry();
            }
        }
        return bytes.toByteArray();
    }

    /** The shipped jar for {@code c}, when {@code c} is a starter pack at this pack's version. */
    static @Nullable Shipped shippedFor(GuardPacks.Coordinate c) throws IOException {
        if (!c.isFirstParty() || !c.version().equals(PackHostMain.VERSION)) return null;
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
            Path tmp = cas.resolveSibling(cas.getFileName() + ".tmp" + ProcessHandle.current().pid());
            Files.write(tmp, s.jar());
            Files.move(tmp, cas, StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE);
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
        Optional<RepoGroup.RepoFetched> hit = repos.get().tryFetchArtifact(Coordinate.of(c.group(), c.artifact(), c.version()));
        if (hit.isEmpty()) return null;
        RepoGroup.RepoFetched f = hit.get();
        return new Pin(rel, c.ga(), c.version(), f.fetched().sha256(), f.repo().name() + "+" + f.repo().baseUrl());
    }
}
