// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.DeterministicZip;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.lock.LockSection;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.repo.RepoArtifactStore;
import cc.jumpkick.repo.RepoGroup;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.net.URI;
import java.net.URISyntaxException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.TreeMap;
import java.util.zip.ZipEntry;
import java.util.zip.ZipOutputStream;
import org.jspecify.annotations.Nullable;

/**
 * The rule packs a guard root's {@code jk-guards.toml} extends ({@code [guards] extends}), pinned in
 * jkd's lock: the Java pack's section holds one {@code guards} row per pack and root ({@code
 * [[pack.java.guards]]}: {@code root}, {@code pack}, {@code version}, {@code sha256}, {@code source}),
 * which the guard is handed as jk's {@code plugin} rows ({@link Quality#guard}).
 *
 * <p>The starter packs ({@code cc.jumpkick.guards:<name>}, the ones {@code jk new}'s templates extend)
 * ship inside the pack ({@code guards/<name>/} beside {@code lib/}) at the pack's own version: each
 * is made a jar here, byte for byte the same from the same files (entries sorted, stored, one
 * timestamp), so its digest is a function of its rules alone. A starter pack pinned at another
 * version is refused, naming the pin that takes this jk's. Any other pack is fetched as jk's lock
 * fetches one: a first-party shelf, else the project's repositories. The jar the guard's loader reads is staged in the store's content-addressed tree,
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

        /** The pins of a section's {@code guards} rows, which {@link LockSection} read and found whole. */
        static List<Pin> of(Map<String, Object> section) {
            return J.maps(section, "guards").stream()
                    .map(row -> new Pin(
                            J.str(row, "root", ""),
                            J.str(row, "pack", ""),
                            J.str(row, "version", ""),
                            J.str(row, "sha256", ""),
                            J.str(row, "source", "")))
                    .toList();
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

    /** The shipped jar for {@code c}: a starter pack at this pack's version; null for any other. */
    static @Nullable Shipped shippedFor(GuardPacks.Coordinate c) throws IOException {
        return shippedFor(c, shipped());
    }

    static @Nullable Shipped shippedFor(GuardPacks.Coordinate c, Map<String, Shipped> shipped) {
        if (!c.isFirstParty() || !c.version().equals(PackHostMain.VERSION)) return null;
        return shipped.get(c.artifact());
    }

    /**
     * The refusal of a starter pack this jk ships pinned at another version, or null: the starter
     * packs ship inside the Java pack at its version alone, so the pin names rules no release of this
     * jk carries.
     */
    static @Nullable String otherVersion(GuardPacks.Coordinate c, Map<String, Shipped> shipped) {
        if (!c.isFirstParty() || c.version().equals(PackHostMain.VERSION) || !shipped.containsKey(c.artifact()))
            return null;
        return "rule pack " + c.gav() + ": this jk (" + PackHostMain.VERSION + ") ships its starter packs at "
                + PackHostMain.VERSION + " only: pin " + c.ga() + ":" + PackHostMain.VERSION
                + " in [guards] extends, then run `jk lock`";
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
     * jkd's workspace root) names the root. A starter pack this pack ships is pinned to its jar at
     * this jk's version and refused at any other ({@link #otherVersion}). Any other pack
     * keeps its {@code prior} row (the lock's, same pack and version) while the store holds that
     * jar, as a lock-mode resolve keeps what the lock holds; else it is fetched, a first-party
     * shelf first, then the project's repositories. With {@code refresh} (a resolve that moves pins)
     * it is fetched whatever the prior row, and a fetch that finds it takes its bytes.
     *
     * <p>A pack that cannot be pinned is an error in {@code problems} naming the pack, where it was
     * looked for and what to do, and its prior row is kept: a pin that disappeared from a repository
     * is never dropped from the lock (the next guard would only say "run jk lock" again), and a
     * prior row whose bytes a repository no longer serves is never replaced by other bytes. A row kept
     * from a repository that may not serve the pack's group, since another claims it, is one of {@code
     * warnings}.
     */
    static List<Pin> pin(
            Path root,
            String rel,
            Repos repos,
            Path store,
            List<Pin> prior,
            boolean refresh,
            List<String> problems,
            List<String> warnings)
            throws IOException {
        List<Pin> out = new ArrayList<>();
        if (!Files.isRegularFile(GuardsPresence.rulesFile(root))) return out;
        for (String declared : GuardPacks.declared(root)) {
            GuardPacks.Coordinate c = GuardPacks.Coordinate.parse(declared);
            if (c == null) {
                problems.add("[guards] extends: `" + declared + "` must be an exact group:artifact:version");
                continue;
            }
            String refused = otherVersion(c, shipped());
            if (refused != null) {
                problems.add(refused);
                continue;
            }
            Shipped s = shippedFor(c);
            if (s != null) {
                out.add(new Pin(rel, c.ga(), c.version(), s.sha256(), SHIPPED_SOURCE));
                continue;
            }
            Pin kept = null;
            for (Pin p : prior) {
                if (p.pack().equals(c.ga())
                        && p.version().equals(c.version())
                        && !p.sha256().isBlank()) kept = p;
            }
            if (kept != null && !refresh && inStore(c, kept, store)) {
                String elsewhere = elsewhere(c, kept, repos);
                if (elsewhere != null) warnings.add(elsewhere);
                out.add(
                        kept.root().equals(rel)
                                ? kept
                                : new Pin(rel, kept.pack(), kept.version(), kept.sha256(), kept.source()));
                continue;
            }
            String failure;
            try {
                Pin fetched = fetched(c, rel, repos, store);
                if (fetched != null
                        && (kept == null || refresh || fetched.sha256().equals(kept.sha256()))) {
                    out.add(fetched);
                    continue;
                }
                failure = fetched == null
                        ? unresolvable(c, where(c, repos, store))
                        : "rule pack " + c.gav() + ": " + fetched.source() + " serves sha256 "
                                + fetched.sha256().substring(0, 12) + "…, not the bytes jk-lock.toml pins";
            } catch (IOException e) {
                failure = "rule pack " + c.gav() + ": " + e.getMessage();
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                failure = "rule pack " + c.gav() + ": interrupted";
            }
            if (kept != null) {
                out.add(kept);
                failure += "; jk-lock.toml keeps its pin (sha256 "
                        + kept.sha256().substring(0, Math.min(12, kept.sha256().length()))
                        + "…, from " + kept.source()
                        + "), whose jar this machine's store does not hold. Restore that jar"
                        + " (a store that guarded the project before holds it), or move the pin in [guards] extends";
            }
            problems.add(failure);
        }
        return out;
    }

    /** What to say of {@code kept}, a row from a repository that may not serve its group; null for any other. */
    private static @Nullable String elsewhere(GuardPacks.Coordinate c, Pin kept, Repos repos) throws IOException {
        // A first-party pack may come from this machine's shelf, which no claim keeps from it.
        if (c.isFirstParty()) return null;
        Coordinate coord = Coordinate.of(c.group(), c.artifact(), c.version());
        if (repos.get().answersFrom(kept.source(), coord)) return null;
        return "rule pack " + c.gav() + ": jk-lock.toml pins it from " + kept.source() + ", and another repository"
                + " claims its group; run `jk update` to pin the claimant's";
    }

    /** A resolve diagnostic about the rule packs of the guard root {@code root}. */
    static Map<String, Object> diag(String severity, Path root, String message) {
        return J.obj(
                "severity",
                severity,
                "code",
                "java:guards",
                "message",
                message,
                "location",
                J.obj("file", root.resolve(GuardPacks.FRAGMENT).toString()));
    }

    /** Whether {@code store} holds the jar {@code pin} names, at its digest. */
    static boolean inStore(GuardPacks.Coordinate c, Pin pin, Path store) {
        try {
            Path jar = GuardPacks.locateJar(c, pin.plugin(), store);
            return jar != null && Hashing.sha256Hex(jar).equals(pin.sha256());
        } catch (IOException | RuntimeException unreadable) {
            return false;
        }
    }

    /** Where {@link #pin} looked for {@code c}, for its refusal. */
    private static String where(GuardPacks.Coordinate c, Repos repos, Path store) {
        List<String> places = new ArrayList<>();
        if (c.isFirstParty()) {
            places.add("the starter packs this jk (" + PackHostMain.VERSION + ") ships");
            if (!RepoArtifactStore.firstParty(store).isEmpty()) places.add("this machine's first-party shelf");
        }
        try {
            for (var r : repos.get().repositoriesFor(Coordinate.of(c.group(), c.artifact(), c.version()))) {
                places.add(r.name() + " (" + withoutUserInfo(r.baseUrl()) + ")");
            }
        } catch (IOException | RuntimeException e) {
            places.add("the project's repositories (not read: " + e.getMessage() + ")");
        }
        return String.join(", ", places);
    }

    /** {@code u} without its user information, which may carry a credential. */
    static String withoutUserInfo(URI u) {
        if (u.getRawUserInfo() == null) return u.toString();
        String authority = u.getRawAuthority();
        String path = u.getRawPath() == null ? "" : u.getRawPath();
        return u.getScheme() + "://" + authority.substring(authority.indexOf('@') + 1) + path;
    }

    /**
     * The refusal for a pack nothing serves, naming where it was looked for; a first-party pack this
     * jk does not ship names the starter packs it does.
     */
    static String unresolvable(GuardPacks.Coordinate c, String where) throws IOException {
        String base = "rule pack " + c.gav() + " is not in any repository the project reads (looked in: " + where + ")";
        if (!c.isFirstParty()) return base + "; check the version, or add the repository that publishes it";
        return base + "; this jk (" + PackHostMain.VERSION + ") ships the starter packs "
                + String.join(", ", shipped().keySet());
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
